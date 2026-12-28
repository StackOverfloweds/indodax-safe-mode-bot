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
	"time"

	"safe-mode/internal/exchange"
)

// AccountV2 membaca saldo lewat Trade API v2. Key v2 tidak berlaku di /tapi yang dipakai
// Client, dan sebaliknya. Tipe ini sengaja tidak punya fungsi order.
type AccountV2 struct {
	url, key, secret string
	http             *http.Client
}

func NewAccountV2(baseURL, key, secret string) *AccountV2 {
	return &AccountV2{strings.TrimRight(baseURL, "/"), key, secret, &http.Client{Timeout: 10 * time.Second}}
}

func signV2(secret, query string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(query))
	return hex.EncodeToString(mac.Sum(nil))
}

// Balances mengembalikan aset yang saldonya tidak nol. Isi respons tidak pernah
// dimasukkan ke error karena bisa memuat data akun.
func (a *AccountV2) Balances(ctx context.Context) (map[string]exchange.Balance, error) {
	const path = "/api/v2/account"
	query := url.Values{"omitZeroBalances": {"true"}, "recvWindow": {"10000"},
		"timestamp": {strconv.FormatInt(time.Now().UnixMilli(), 10)}}.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.url+path+"?"+query, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-APIKEY", a.key)
	req.Header.Set("Sign", signV2(a.secret, query))
	resp, err := a.http.Do(req)
	if err != nil {
		var u *url.Error
		if errors.As(err, &u) {
			err = u.Err // tanpa alamat lengkap
		}
		return nil, fmt.Errorf("akun: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return nil, fmt.Errorf("akun: %w", err)
	}
	var r struct {
		Code     int    `json:"code"`
		Msg      string `json:"msg"`
		Balances []struct {
			Asset  string
			Free   number
			Locked number
		} `json:"balances"`
	}
	err = json.Unmarshal(body, &r)
	switch {
	case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500:
		return nil, fmt.Errorf("akun: HTTP %d", resp.StatusCode)
	case err == nil && r.Code != 0 && r.Msg != "":
		return nil, &exchange.APIError{Code: strconv.Itoa(r.Code), Message: r.Msg}
	case resp.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("akun: HTTP %d", resp.StatusCode)
	case err != nil || r.Balances == nil:
		// Data yang hilang tidak boleh terbaca sebagai saldo nol.
		return nil, errors.New("akun: data saldo tidak dikenali")
	}
	out := make(map[string]exchange.Balance, len(r.Balances))
	for _, b := range r.Balances {
		out[strings.ToLower(b.Asset)] = exchange.Balance{Free: float64(b.Free), Held: float64(b.Locked)}
	}
	return out, nil
}
