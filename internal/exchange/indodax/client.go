// Package indodax adalah klien REST Indodax.
package indodax

import (
	"context"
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
	"safe-mode/internal/webclient"
)

const (
	maxBody = 8 << 20
	// defaultBlock dipakai bila penolakan tidak menyebutkan lamanya.
	defaultBlock = 5 * time.Minute
	tickerTTL    = 2 * time.Second
	rulesTTL     = 10 * time.Minute
	rulesRetry   = 30 * time.Second
	rulesMaxAge  = 24 * time.Hour
)

// Client membaca data pasar publik. Tidak memegang API key dan tidak bisa mengirim order.
type Client struct {
	publicURL string
	http      *http.Client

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

var _ exchange.MarketData = (*Client)(nil)

func New(publicURL string) *Client {
	return &Client{
		publicURL: strings.TrimRight(publicURL, "/"),
		http:      webclient.New(10*time.Second, true),
		rules:     map[string]cachedRules{},
		Gate:      ratelimit.New(""),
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
		c.http.CloseIdleConnections() // sambungan lain ke jaringan lama juga mati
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

// Markets mengembalikan semua pasar rupiah dari jawaban yang sama, dari yang paling ramai.
func (c *Client) Markets(ctx context.Context) ([]exchange.Quote, error) {
	all, err := c.allTickers(ctx)
	if err != nil {
		return nil, err
	}
	var out []exchange.Quote
	for pair, raw := range all {
		var r struct {
			Last, Buy, Sell number
			Volume          number `json:"vol_idr"`
		}
		if exchange.ValidPair(pair) && json.Unmarshal(raw, &r) == nil && r.Last > 0 {
			out = append(out, exchange.Quote{Pair: pair, Last: float64(r.Last), Bid: float64(r.Buy), Ask: float64(r.Sell), Volume: float64(r.Volume)})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Volume != out[j].Volume {
			return out[i].Volume > out[j].Volume
		}
		return out[i].Pair < out[j].Pair
	})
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
