package indodax

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"safe-mode/internal/exchange"
	"safe-mode/internal/webclient"
)

const (
	privateGap   = 100 * time.Millisecond
	privateBlock = 6 * time.Second
	// lateTries: pengiriman bila jaringan lambat membuat cap waktu kedaluwarsa.
	lateTries = 3
)

// private mengirim permintaan bertanda tangan ke Trade API v2.
type private struct {
	url, key, secret string
	http             *http.Client

	mu   sync.Mutex // permintaan berurutan dan berjarak
	next time.Time
}

func newPrivate(baseURL, key, secret string) *private {
	c := webclient.New(10*time.Second, false) // order tidak boleh lewat sambungan yang mungkin sudah mati
	// Key tidak boleh ikut terkirim ke alamat lain.
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &private{url: strings.TrimRight(baseURL, "/"), key: key, secret: secret, http: c}
}

func sign(secret, payload string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(payload))
	return hex.EncodeToString(mac.Sum(nil))
}

// do mengirim permintaan, dan mengulangnya dengan cap waktu baru bila terlambat sampai.
// Order aman diulang: yang terlambat tidak diproses, dan ID-nya tetap sama.
func (p *private) do(ctx context.Context, method, path string, params url.Values, out any) (err error) {
	for range lateTries {
		if err = p.send(ctx, method, path, params, out); !exchange.Late(err) || ctx.Err() != nil {
			break
		}
	}
	return err
}

// send mengembalikan *exchange.APIError hanya bila bursa pasti menolak. Semua kegagalan
// lain berarti permintaan mungkin sudah diproses. Isi respons tidak pernah dimasukkan
// ke error karena bisa memuat data akun.
func (p *private) send(ctx context.Context, method, path string, params url.Values, out any) error {
	name := method + " " + path
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := sleep(ctx, time.Until(p.next)); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	p.next = time.Now().Add(privateGap)

	form := url.Values{}
	for k, v := range params {
		form[k] = v
	}
	form.Set("timestamp", strconv.FormatInt(time.Now().UnixMilli(), 10))
	form.Set("recvWindow", "5000")
	payload := form.Encode()
	target, body := p.url+path+"?"+payload, io.Reader(nil)
	if method == http.MethodPost {
		target, body = p.url+path, strings.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return err
	}
	// Tanpa GetBody, transport tidak bisa mengirim ulang order secara diam-diam.
	req.GetBody = nil
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-APIKEY", p.key)
	req.Header.Set("Sign", sign(p.secret, payload))

	resp, err := p.http.Do(req)
	if err != nil {
		var u *url.Error
		if errors.As(err, &u) {
			err = u.Err // tanpa alamat lengkap
		}
		return fmt.Errorf("%s: %w", name, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		p.next = time.Now().Add(min(retryAfter(resp, privateBlock), time.Minute))
	}
	if resp.StatusCode == http.StatusOK {
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("%s: jawaban tidak dikenali", name)
		}
		return nil
	}
	var r struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
	}
	bad := json.Unmarshal(raw, &r) != nil || r.Code == 0
	switch {
	case bad || resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests:
		return fmt.Errorf("%s: HTTP %d", name, resp.StatusCode)
	case r.Code == -1000 || r.Code == -1001 || r.Code == -1003:
		// Kode umum ini juga dipakai untuk permintaan ganda dan gangguan server.
		return fmt.Errorf("%s: bursa menjawab %d: %s", name, r.Code, r.Msg)
	}
	return &exchange.APIError{Code: strconv.Itoa(r.Code), Message: strings.Join(strings.Fields(r.Msg), " ")}
}

func sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// Account membaca saldo. Tipe ini sengaja tidak punya fungsi order.
type Account struct{ p *private }

func NewAccount(baseURL, key, secret string) *Account {
	return &Account{newPrivate(baseURL, key, secret)}
}

// Permissions adalah izin yang melekat pada API key.
type Permissions struct {
	Trade        bool `json:"canTrade"`
	Withdraw     bool `json:"canWithdraw"`
	WithdrawFiat bool `json:"canWithdrawFiat"`
}

func (a *Account) read(ctx context.Context) (map[string]exchange.Balance, Permissions, error) {
	var r struct {
		Permissions
		Balances []struct {
			Asset  string  `json:"asset"`
			Free   *number `json:"free"`
			Locked *number `json:"locked"`
		} `json:"balances"`
	}
	if err := a.p.do(ctx, http.MethodGet, "/api/v2/account", nil, &r); err != nil {
		return nil, r.Permissions, err
	}
	// Data yang hilang tidak boleh terbaca sebagai saldo nol.
	if r.Balances == nil {
		return nil, r.Permissions, errors.New("akun: daftar saldo tidak ada")
	}
	out := make(map[string]exchange.Balance, len(r.Balances))
	for _, b := range r.Balances {
		if b.Asset == "" || b.Free == nil || b.Locked == nil {
			return nil, r.Permissions, errors.New("akun: data saldo tidak lengkap")
		}
		out[strings.ToLower(b.Asset)] = exchange.Balance{Free: float64(*b.Free), Held: float64(*b.Locked)}
	}
	return out, r.Permissions, nil
}

func (a *Account) Balances(ctx context.Context) (map[string]exchange.Balance, error) {
	b, _, err := a.read(ctx)
	return b, err
}
