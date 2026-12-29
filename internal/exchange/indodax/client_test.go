package indodax

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"safe-mode/internal/exchange"
)

const (
	pairsJSON = `[{"ticker_id":"btc_idr","trade_min_base_currency":10000,"trade_min_traded_currency":1.117e-05,"trade_fee_percent_taker":0.2,"trade_fee_percent_maker":0.1,"quantity_increment":1e-08,"is_market_suspended":0,"is_maintenance":0}]`
	incJSON   = `{"increments":{"btc_idr":"1000"}}`
)

// fake menjalankan server data publik palsu.
func fake(t *testing.T, public map[string]string) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := public[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return New(srv.URL)
}

var ctx = context.Background()

func TestTicker(t *testing.T) {
	for name, tc := range map[string]struct {
		body string
		ok   bool
	}{
		"valid":         {`{"tickers":{"btc_idr":{"buy":"895004000","high":"928978000","last":"895004000","low":"882578000","sell":"895005000","server_time":1798458201}}}`, true},
		"kosong":        {`{}`, false},
		"harga nol":     {`{"tickers":{"btc_idr":{"buy":"0","high":"1","last":"1","low":"1","sell":"1"}}}`, false},
		"NaN":           {`{"tickers":{"btc_idr":{"buy":"NaN","high":"1","last":"1","low":"1","sell":"1"}}}`, false},
		"bid > ask":     {`{"tickers":{"btc_idr":{"buy":"3","high":"3","last":"2","low":"1","sell":"2"}}}`, false},
		"error di 200":  {`{"error":"invalid_pair","error_description":"Invalid Pair"}`, false},
		"halaman HTML":  {`<html>maintenance</html>`, false},
		"last berhuruf": {`{"tickers":{"btc_idr":{"buy":"1","high":"1","last":"abc","low":"1","sell":"1"}}}`, false},
	} {
		c := fake(t, map[string]string{"/api/ticker_all": tc.body})
		tk, err := c.Ticker(ctx, "btc_idr")
		if (err == nil) != tc.ok {
			t.Errorf("%s: err=%v", name, err)
		}
		if tc.ok && (tk.Bid != 895004000 || tk.Ask != 895005000) {
			t.Errorf("%s: %+v", name, tk)
		}
	}
	if _, err := fake(t, nil).Ticker(ctx, "btc_idr"); err == nil {
		t.Error("HTTP 404 harus menjadi error")
	}
}

func TestCandlesSortedAndValidated(t *testing.T) {
	const p = "/tradingview/history_v2"
	c := fake(t, map[string]string{p: `[{"Time":200,"Open":2,"High":3,"Low":1,"Close":2,"Volume":"1.5"},{"Time":100,"Open":2,"High":3,"Low":1,"Close":2,"Volume":"1"}]`})
	cs, err := c.Candles(ctx, "btc_idr", 15, 10)
	if err != nil || len(cs) != 2 || cs[0].Time.Unix() != 100 || cs[1].Volume != 1.5 {
		t.Fatalf("%+v %v", cs, err)
	}
	c = fake(t, map[string]string{p: `[{"Time":100,"Open":5,"High":3,"Low":1,"Close":2,"Volume":"1"}]`})
	if _, err := c.Candles(ctx, "btc_idr", 15, 10); err == nil {
		t.Error("high di bawah open harus ditolak")
	}
}

// Server meniru pemotongan 9 hari milik Indodax; hasil tetap harus lengkap dan tanpa duplikat.
func TestCandlesLongRange(t *testing.T) {
	const step = 900
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		from, _ := strconv.ParseInt(r.URL.Query().Get("from"), 10, 64)
		to, _ := strconv.ParseInt(r.URL.Query().Get("to"), 10, 64)
		from = max(from, to-9*86400)
		var parts []string
		for ts := from / step * step; ts <= to; ts += step {
			parts = append(parts, fmt.Sprintf(`{"Time":%d,"Open":2,"High":3,"Low":1,"Close":2,"Volume":"1"}`, ts))
		}
		io.WriteString(w, "["+strings.Join(parts, ",")+"]")
	}))
	defer srv.Close()
	const want = 30 * 96
	cs, err := New(srv.URL).Candles(ctx, "btc_idr", 15, want)
	if err != nil || len(cs) != want {
		t.Fatalf("%d candle, mau %d, err=%v", len(cs), want, err)
	}
	for i := 1; i < len(cs); i++ {
		if d := cs[i].Time.Unix() - cs[i-1].Time.Unix(); d != step {
			t.Fatalf("jarak candle ke-%d = %d detik", i, d)
		}
	}
}

func TestBlockedIP(t *testing.T) {
	for name, tc := range map[string]struct {
		code   int
		header string
		want   time.Duration
	}{
		"429 dengan waktu":  {429, "1500", 1500 * time.Second},
		"429 lama":          {429, "7200", 2 * time.Hour},
		"429 tanpa waktu":   {429, "", defaultBlock},
		"403 dari firewall": {403, "", defaultBlock},
	} {
		hits := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			hits++
			w.Header().Set("Retry-After", tc.header)
			w.WriteHeader(tc.code)
		}))
		c := New(srv.URL)
		_, err := c.Ticker(ctx, "btc_idr")
		var b *exchange.BlockedError
		if !errors.As(err, &b) || time.Until(b.Until) > tc.want || time.Until(b.Until) < tc.want-5*time.Second {
			t.Errorf("%s: %v", name, err)
		}
		c.Candles(ctx, "btc_idr", 240, 10)
		c.Rules(ctx, "btc_idr")
		if hits != 1 {
			t.Errorf("%s: tetap mengirim %d permintaan saat diblokir", name, hits)
		}
		srv.Close()
	}
}

// Sepuluh pair, sukses maupun gagal, hanya menghasilkan satu permintaan harga.
func TestTickersShareOneRequest(t *testing.T) {
	for _, code := range []int{200, 500} {
		hits := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			hits++
			w.WriteHeader(code)
			io.WriteString(w, `{"tickers":{"btc_idr":{"buy":"2","high":"3","last":"2","low":"1","sell":"2"},"rusak_idr":[]}}`)
		}))
		c := New(srv.URL)
		for range 10 {
			if _, err := c.Ticker(ctx, "btc_idr"); (err == nil) != (code == 200) {
				t.Errorf("HTTP %d: %v", code, err)
			}
		}
		if _, err := c.Ticker(ctx, "rusak_idr"); err == nil {
			t.Error("ticker rusak diterima")
		}
		if hits != 1 {
			t.Errorf("HTTP %d: %d permintaan", code, hits)
		}
		srv.Close()
	}
}

func TestRulesSurviveOutage(t *testing.T) {
	c := fake(t, map[string]string{"/api/pairs": pairsJSON, "/api/price_increments": `{"increments":{"btc_idr":"1000"}}`})
	if _, err := c.Rules(ctx, "btc_idr"); err != nil {
		t.Fatal(err)
	}
	old := c.rules["btc_idr"]
	old.at = time.Now().Add(-time.Hour)
	c.rules["btc_idr"], c.rulesTry = old, time.Time{}
	c.Gate.Block(time.Hour)
	if r, err := c.Rules(ctx, "btc_idr"); err != nil || r.PriceTick != 1000 {
		t.Errorf("aturan lama tidak dipakai saat diblokir: %+v %v", r, err)
	}
}

func TestPrices(t *testing.T) {
	c := fake(t, map[string]string{"/api/ticker_all": `{"tickers":{"btc_idr":{"buy":"900"},"ada_idr":{"buy":"rusak"},"nol_idr":{"buy":"0"},"eth_btc":{"buy":"1"}}}`})
	p, err := c.Prices(ctx)
	if err != nil || len(p) != 1 || p["btc"] != 900 {
		t.Errorf("%v %v", p, err)
	}
}
