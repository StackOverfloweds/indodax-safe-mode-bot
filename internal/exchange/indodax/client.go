// Package indodax adalah klien REST Indodax.
package indodax

import (
	"context"
	"crypto/hmac"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"safe-mode/internal/exchange"
	"safe-mode/internal/ratelimit"
)

const (
	maxBody = 8 << 20
	// defaultBlock dipakai bila penolakan tidak menyebutkan lamanya.
	defaultBlock = 5 * time.Minute
	tickerTTL    = 2 * time.Second
	rulesTTL     = 10 * time.Minute
	rulesRetry   = 30 * time.Second
	rulesMaxAge  = 24 * time.Hour
	// API privat dibatasi 20 order per detik; pelanggaran memblokir 5 detik.
	privateGap   = 100 * time.Millisecond
	privateBlock = 6 * time.Second
)

// Client memenuhi exchange.Exchange. Tanpa API key, hanya data publik yang bisa dipakai.
type Client struct {
	publicURL, tapiURL string
	key, secret        string
	http               *http.Client

	// mu membuat request privat berurutan: nonce harus tiba dalam urutan naik.
	mu       sync.Mutex
	nonce    int64
	nextPost time.Time

	// SellTax ditambahkan ke Rules karena API tidak melaporkan pajak (pecahan nilai jual).
	SellTax float64

	// Gate membatasi permintaan publik. Bawaannya hanya berlaku untuk Client ini.
	Gate *ratelimit.Gate

	tickMu  sync.Mutex
	ticks   map[string]json.RawMessage
	tickErr error
	tickAt  time.Time

	rulesMu  sync.Mutex
	rules    map[string]cachedRules
	rulesTry time.Time
	rulesErr error
}

type cachedRules struct {
	rules exchange.Rules
	at    time.Time
}

var _ exchange.Exchange = (*Client)(nil)

func New(publicURL, tapiURL, key, secret string) *Client {
	return &Client{
		publicURL: strings.TrimRight(publicURL, "/"), tapiURL: tapiURL,
		key: key, secret: secret,
		http:  &http.Client{Timeout: 10 * time.Second},
		rules: map[string]cachedRules{},
		Gate:  ratelimit.New(""),
	}
}

// number menerima angka JSON maupun angka dalam string; Indodax memakai keduanya.
type number float64

func (n *number) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(b), `"`)
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || f != f || f-f != 0 {
		return fmt.Errorf("angka tidak valid: %q", s)
	}
	*n = number(f)
	return nil
}

func retryAfter(resp *http.Response, def time.Duration) time.Duration {
	v := resp.Header.Get("Retry-After")
	if secs, err := strconv.Atoi(v); err == nil && secs > 0 && secs <= 24*3600 {
		return time.Duration(secs) * time.Second
	}
	if at, err := http.ParseTime(v); err == nil && time.Until(at) > 0 {
		return time.Until(at)
	}
	return def
}

func (c *Client) get(ctx context.Context, path string, out any) error {
	if err := c.Gate.Wait(ctx); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.publicURL+path, nil)
	if err != nil {
		return err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	// 403 dan 418 adalah cara lain server menolak IP yang dianggap terlalu sering meminta.
	switch resp.StatusCode {
	case http.StatusTooManyRequests, http.StatusForbidden, http.StatusTeapot:
		return c.Gate.Block(retryAfter(resp, defaultBlock))
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GET %s: HTTP %d", path, resp.StatusCode)
	}
	// Pair yang salah dijawab HTTP 200 berisi objek error.
	var apiErr struct {
		Error string `json:"error"`
		Desc  string `json:"error_description"`
	}
	if json.Unmarshal(body, &apiErr) == nil && apiErr.Error != "" {
		return &exchange.APIError{Code: apiErr.Error, Message: apiErr.Desc}
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("GET %s: %w", path, err)
	}
	return nil
}

// allTickers mengambil harga semua pair dalam satu permintaan. Jawaban, termasuk
// kegagalannya, dipakai bersama selama tickerTTL agar jumlah permintaan tidak ikut
// bertambah dengan jumlah pair.
func (c *Client) allTickers(ctx context.Context) (map[string]json.RawMessage, error) {
	c.tickMu.Lock()
	defer c.tickMu.Unlock()
	if time.Since(c.tickAt) < tickerTTL {
		return c.ticks, c.tickErr
	}
	var r struct {
		Tickers map[string]json.RawMessage `json:"tickers"`
	}
	err := c.get(ctx, "/api/ticker_all", &r)
	if ctx.Err() != nil {
		return nil, err // pemanggil yang berhenti, bukan kegagalan bursa
	}
	c.ticks, c.tickErr, c.tickAt = r.Tickers, err, time.Now()
	return c.ticks, c.tickErr
}

// Prices mengembalikan harga jual setiap koin dalam IDR, dari jawaban yang sama dengan Ticker.
func (c *Client) Prices(ctx context.Context) (map[string]float64, error) {
	all, err := c.allTickers(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]float64{}
	for pair, raw := range all {
		var r struct{ Buy number }
		if name, ok := strings.CutSuffix(pair, "_idr"); ok && json.Unmarshal(raw, &r) == nil && r.Buy > 0 {
			out[name] = float64(r.Buy)
		}
	}
	return out, nil
}

func (c *Client) Ticker(ctx context.Context, pair string) (exchange.Ticker, error) {
	all, err := c.allTickers(ctx)
	if err != nil {
		return exchange.Ticker{}, err
	}
	raw, ok := all[pair]
	if !ok {
		return exchange.Ticker{}, fmt.Errorf("harga %s tidak ada di Indodax", pair)
	}
	var r struct {
		Last, High, Low, Buy, Sell number
		ServerTime                 int64 `json:"server_time"`
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return exchange.Ticker{}, fmt.Errorf("ticker %s: %w", pair, err)
	}
	t := exchange.Ticker{
		Last: float64(r.Last), Bid: float64(r.Buy), Ask: float64(r.Sell),
		High: float64(r.High), Low: float64(r.Low), Time: time.Unix(r.ServerTime, 0),
	}
	for _, v := range []float64{t.Last, t.Bid, t.Ask, t.High, t.Low} {
		if !exchange.Positive(v) {
			return exchange.Ticker{}, fmt.Errorf("ticker %s tidak lengkap", pair)
		}
	}
	if t.Bid > t.Ask || t.Low > t.High {
		return exchange.Ticker{}, fmt.Errorf("ticker %s tidak masuk akal: bid %v, ask %v", pair, t.Bid, t.Ask)
	}
	return t, nil
}

// chunk adalah rentang aman per permintaan candle. Indodax memotong diam-diam ke
// 9 hari terakhir (27 hari untuk 30 menit dan 1 jam, lebih dari 200 hari untuk 4 jam).
func chunk(minutes int) time.Duration {
	switch {
	case minutes < 30:
		return 8 * 24 * time.Hour
	case minutes < 240:
		return 25 * 24 * time.Hour
	}
	return 190 * 24 * time.Hour
}

// Candles mengembalikan paling banyak limit candle terbaru, urut waktu, termasuk
// candle yang masih berjalan. Hasil bisa kurang dari limit bila datanya tidak ada.
func (c *Client) Candles(ctx context.Context, pair string, minutes, limit int) ([]exchange.Candle, error) {
	if minutes < 1 || limit < 1 {
		return nil, errors.New("minutes dan limit harus positif")
	}
	now := time.Now()
	var out []exchange.Candle
	from := now.Add(-time.Duration(minutes) * time.Minute * time.Duration(limit+1))
	for !from.After(now) {
		to := from.Add(chunk(minutes))
		if to.After(now) {
			to = now
		}
		cs, err := c.candleRange(ctx, pair, minutes, from, to)
		if err != nil {
			return nil, err
		}
		for _, k := range cs {
			// Batas antar potongan bisa tumpang tindih satu candle.
			if len(out) == 0 || k.Time.After(out[len(out)-1].Time) {
				out = append(out, k)
			}
		}
		from = to.Add(time.Second)
	}
	if len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out, nil
}

func (c *Client) candleRange(ctx context.Context, pair string, minutes int, from, to time.Time) ([]exchange.Candle, error) {
	q := url.Values{
		"symbol": {strings.ToUpper(strings.ReplaceAll(pair, "_", ""))},
		"tf":     {strconv.Itoa(minutes)},
		"from":   {strconv.FormatInt(from.Unix(), 10)},
		"to":     {strconv.FormatInt(to.Unix(), 10)},
	}
	var raw []struct {
		Time                           int64
		Open, High, Low, Close, Volume number
	}
	if err := c.get(ctx, "/tradingview/history_v2?"+q.Encode(), &raw); err != nil {
		return nil, err
	}
	out := make([]exchange.Candle, 0, len(raw))
	for _, r := range raw {
		k := exchange.Candle{Time: time.Unix(r.Time, 0), Open: float64(r.Open), High: float64(r.High),
			Low: float64(r.Low), Close: float64(r.Close), Volume: float64(r.Volume)}
		if r.Time <= 0 || !exchange.Positive(k.Low) || k.Volume < 0 ||
			k.High < max(k.Open, k.Close) || k.Low > min(k.Open, k.Close) {
			return nil, fmt.Errorf("candle %s pada %d tidak valid", pair, r.Time)
		}
		out = append(out, k)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Time.Before(out[j].Time) })
	return out, nil
}

// Rules memakai aturan lama bila pembaruan gagal, agar gangguan API publik tidak
// menghalangi penjualan.
func (c *Client) Rules(ctx context.Context, pair string) (exchange.Rules, error) {
	c.rulesMu.Lock()
	defer c.rulesMu.Unlock()
	r, ok := c.rules[pair]
	if ok && time.Since(r.at) < rulesTTL {
		return r.rules, nil
	}
	if time.Since(c.rulesTry) >= rulesRetry {
		err := c.fetchRules(ctx)
		if ctx.Err() != nil && err != nil {
			return exchange.Rules{}, err
		}
		c.rulesErr, c.rulesTry = err, time.Now()
		r, ok = c.rules[pair]
	}
	if ok && time.Since(r.at) < rulesMaxAge {
		return r.rules, nil
	}
	if c.rulesErr != nil {
		return exchange.Rules{}, c.rulesErr
	}
	return exchange.Rules{}, fmt.Errorf("aturan pair %s tidak tersedia di Indodax", pair)
}

// fetchRules memperbarui aturan semua pair; dipanggil dengan rulesMu terkunci.
func (c *Client) fetchRules(ctx context.Context) error {
	var pairs []struct {
		TickerID    string `json:"ticker_id"`
		MinNotional number `json:"trade_min_base_currency"`
		MinQty      number `json:"trade_min_traded_currency"`
		QtyStep     number `json:"quantity_increment"`
		Maker       number `json:"trade_fee_percent_maker"`
		Taker       number `json:"trade_fee_percent_taker"`
		Maintenance int    `json:"is_maintenance"`
		Suspended   int    `json:"is_market_suspended"`
	}
	if err := c.get(ctx, "/api/pairs", &pairs); err != nil {
		return err
	}
	var inc struct {
		Increments map[string]number `json:"increments"`
	}
	if err := c.get(ctx, "/api/price_increments", &inc); err != nil {
		return err
	}
	// Satu jawaban memuat semua pair, jadi pair lain tidak perlu meminta lagi.
	for _, p := range pairs {
		r := exchange.Rules{Pair: p.TickerID, PriceTick: float64(inc.Increments[p.TickerID]), QtyStep: float64(p.QtyStep),
			MinNotional: float64(p.MinNotional), MinQty: float64(p.MinQty),
			MakerFee: float64(p.Maker) / 100, TakerFee: float64(p.Taker) / 100, SellTax: c.SellTax,
			Tradable: p.Maintenance == 0 && p.Suspended == 0}
		if exchange.Positive(r.PriceTick) && exchange.Positive(r.QtyStep) {
			c.rules[p.TickerID] = cachedRules{r, time.Now()}
		} else {
			delete(c.rules, p.TickerID)
		}
	}
	return nil
}

// post mengirim request privat. Body respons tidak pernah dimasukkan ke error
// karena bisa memuat data akun.
func (c *Client) post(ctx context.Context, method string, params url.Values, out any) error {
	if c.key == "" || c.secret == "" {
		return errors.New("API key/secret belum diisi")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if d := time.Until(c.nextPost); d > 0 {
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return fmt.Errorf("%s: %w", method, ctx.Err())
		case <-t.C:
		}
	}
	c.nextPost = time.Now().Add(privateGap)
	c.nonce = max(c.nonce+1, time.Now().UnixMilli())

	form := url.Values{}
	for k, v := range params {
		form[k] = v
	}
	form.Set("method", method)
	form.Set("nonce", strconv.FormatInt(c.nonce, 10))
	payload := form.Encode()
	mac := hmac.New(sha512.New, []byte(c.secret))
	mac.Write([]byte(payload))

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.tapiURL, strings.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Key", c.key)
	req.Header.Set("Sign", hex.EncodeToString(mac.Sum(nil)))
	// Tanpa GetBody, transport tidak bisa mengirim ulang order secara diam-diam.
	req.GetBody = nil

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("%s: %w", method, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return fmt.Errorf("%s: %w", method, err)
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		c.nextPost = time.Now().Add(min(retryAfter(resp, privateBlock), time.Minute))
	}
	if resp.StatusCode >= 500 {
		return fmt.Errorf("%s: HTTP %d", method, resp.StatusCode)
	}
	var r struct {
		Success *int            `json:"success"`
		Return  json.RawMessage `json:"return"`
		Error   string          `json:"error"`
		Code    string          `json:"error_code"`
	}
	if err := json.Unmarshal(body, &r); err != nil || r.Success == nil {
		return fmt.Errorf("%s: respons tidak dikenali (HTTP %d)", method, resp.StatusCode)
	}
	if *r.Success != 1 {
		return &exchange.APIError{Code: r.Code, Message: r.Error}
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(r.Return, out); err != nil {
		return fmt.Errorf("%s: %w", method, err)
	}
	return nil
}

func (c *Client) Balances(ctx context.Context) (map[string]exchange.Balance, error) {
	var r struct {
		Balance map[string]number `json:"balance"`
		Hold    map[string]number `json:"balance_hold"`
	}
	if err := c.post(ctx, "getInfo", nil, &r); err != nil {
		return nil, err
	}
	// Data yang hilang tidak boleh terbaca sebagai saldo nol.
	if _, ok := r.Balance["idr"]; !ok || r.Hold == nil {
		return nil, errors.New("getInfo: data saldo tidak lengkap")
	}
	out := make(map[string]exchange.Balance, len(r.Balance))
	for cur, free := range r.Balance {
		out[cur] = exchange.Balance{Free: float64(free), Held: float64(r.Hold[cur])}
	}
	return out, nil
}

func (c *Client) Place(ctx context.Context, q exchange.OrderRequest) (string, error) {
	rules, err := c.Rules(ctx, q.Pair)
	if err != nil {
		return "", fmt.Errorf("%w: aturan pair: %v", exchange.ErrInvalidOrder, err)
	}
	if err := rules.Validate(q); err != nil {
		return "", err
	}
	p := url.Values{
		"pair": {q.Pair}, "type": {string(q.Side)}, "order_type": {string(q.Type)},
		"client_order_id":     {q.ClientID},
		exchange.Coin(q.Pair): {exchange.FormatStep(q.Qty, rules.QtyStep)},
	}
	if q.Type == exchange.Limit {
		p.Set("price", exchange.FormatStep(q.Price, rules.PriceTick))
	}
	var r struct {
		OrderID json.Number `json:"order_id"`
	}
	if err := c.post(ctx, "trade", p, &r); err != nil {
		var api *exchange.APIError
		if errors.As(err, &api) && strings.Contains(strings.ToLower(api.Message), "already exists") {
			return "", fmt.Errorf("%w: %s", exchange.ErrDuplicateID, q.ClientID)
		}
		return "", err
	}
	return r.OrderID.String(), nil
}

func (c *Client) OrderByClientID(ctx context.Context, pair, clientID string) (exchange.Order, error) {
	var r struct {
		Order map[string]any `json:"order"`
	}
	if err := c.post(ctx, "getOrderByClientOrderId", url.Values{"client_order_id": {clientID}}, &r); err != nil {
		return exchange.Order{}, err
	}
	o, err := parseOrder(pair, r.Order)
	if err == nil && o.ClientID != clientID {
		err = fmt.Errorf("bursa mengembalikan order lain untuk %s", clientID)
	}
	return o, err
}

func (c *Client) OpenOrders(ctx context.Context, pair string) ([]exchange.Order, error) {
	var r struct {
		Orders *[]map[string]any `json:"orders"`
	}
	if err := c.post(ctx, "openOrders", url.Values{"pair": {pair}}, &r); err != nil {
		return nil, err
	}
	if r.Orders == nil {
		return nil, errors.New("openOrders: daftar order tidak ada")
	}
	out := make([]exchange.Order, 0, len(*r.Orders))
	for _, m := range *r.Orders {
		m["status"] = string(exchange.Open)
		o, err := parseOrder(pair, m)
		if err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, nil
}

func (c *Client) Cancel(ctx context.Context, _, clientID string) error {
	return c.post(ctx, "cancelByClientOrderId", url.Values{"client_order_id": {clientID}}, nil)
}

// parseOrder menerima jumlah order dalam koin (order_btc) maupun rupiah (order_rp/order_idr).
func parseOrder(pair string, m map[string]any) (exchange.Order, error) {
	str := func(k string) string {
		switch v := m[k].(type) {
		case string:
			return v
		case float64:
			return strconv.FormatFloat(v, 'f', -1, 64)
		}
		return ""
	}
	num := func(keys ...string) (float64, bool) {
		for _, k := range keys {
			if f, err := strconv.ParseFloat(str(k), 64); err == nil && f >= 0 && f-f == 0 {
				return f, true
			}
		}
		return 0, false
	}
	o := exchange.Order{ID: str("order_id"), ClientID: str("client_order_id"), Pair: pair,
		Side: exchange.Side(str("type")), Status: exchange.Status(str("status"))}
	o.Price, _ = num("price")
	fail := func(what string) (exchange.Order, error) {
		return exchange.Order{}, fmt.Errorf("order %s: %s tidak dikenali", o.ID, what)
	}
	if o.Side != exchange.Buy && o.Side != exchange.Sell {
		return fail("side")
	}
	switch o.Status {
	case exchange.Open, exchange.Filled, exchange.Cancelled:
	default:
		return fail("status")
	}
	coin := exchange.Coin(pair)
	if total, ok := num("order_" + coin); ok {
		remain, ok := num("remain_" + coin)
		if !ok || remain > total {
			return fail("sisa order")
		}
		o.Qty, o.FilledQty = total, total-remain
		return o, nil
	}
	total, ok1 := num("order_rp", "order_idr")
	remain, ok2 := num("remain_rp", "remain_idr")
	if !ok1 || !ok2 || remain > total || o.Price <= 0 {
		return fail("jumlah order")
	}
	spent := total - remain
	// refund_idr pada order yang batal adalah pengembalian sisa, bukan bagian yang terisi.
	if refund, ok := num("refund_idr"); ok && o.Status == exchange.Filled {
		spent = max(0, spent-refund)
	}
	o.Qty, o.FilledQty = total/o.Price, spent/o.Price
	return o, nil
}
