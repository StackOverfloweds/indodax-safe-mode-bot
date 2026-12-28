package indodax

import (
	"context"
	"crypto/hmac"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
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

// fake menjalankan server palsu; tapi menangani method privat setelah tanda tangan diperiksa.
func fake(t *testing.T, public map[string]string, tapi func(w http.ResponseWriter, f url.Values)) *Client {
	t.Helper()
	var last int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/tapi" {
			body, ok := public[r.URL.Path]
			if !ok {
				http.NotFound(w, r)
				return
			}
			io.WriteString(w, body)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		mac := hmac.New(sha512.New, []byte("rahasia"))
		mac.Write(raw)
		if r.Header.Get("Key") != "kunci" || r.Header.Get("Sign") != hex.EncodeToString(mac.Sum(nil)) {
			t.Error("tanda tangan salah")
		}
		f, _ := url.ParseQuery(string(raw))
		n, _ := strconv.ParseInt(f.Get("nonce"), 10, 64)
		if n <= last {
			t.Errorf("nonce tidak naik: %d setelah %d", n, last)
		}
		last = n
		tapi(w, f)
	}))
	t.Cleanup(srv.Close)
	return New(srv.URL, srv.URL+"/tapi", "kunci", "rahasia")
}

func reply(body string) func(http.ResponseWriter, url.Values) {
	return func(w http.ResponseWriter, _ url.Values) { io.WriteString(w, body) }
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
		c := fake(t, map[string]string{"/api/ticker_all": tc.body}, nil)
		tk, err := c.Ticker(ctx, "btc_idr")
		if (err == nil) != tc.ok {
			t.Errorf("%s: err=%v", name, err)
		}
		if tc.ok && (tk.Bid != 895004000 || tk.Ask != 895005000) {
			t.Errorf("%s: %+v", name, tk)
		}
	}
	if _, err := fake(t, nil, nil).Ticker(ctx, "btc_idr"); err == nil {
		t.Error("HTTP 404 harus menjadi error")
	}
}

func TestCandlesSortedAndValidated(t *testing.T) {
	const p = "/tradingview/history_v2"
	c := fake(t, map[string]string{p: `[{"Time":200,"Open":2,"High":3,"Low":1,"Close":2,"Volume":"1.5"},{"Time":100,"Open":2,"High":3,"Low":1,"Close":2,"Volume":"1"}]`}, nil)
	cs, err := c.Candles(ctx, "btc_idr", 15, 10)
	if err != nil || len(cs) != 2 || cs[0].Time.Unix() != 100 || cs[1].Volume != 1.5 {
		t.Fatalf("%+v %v", cs, err)
	}
	c = fake(t, map[string]string{p: `[{"Time":100,"Open":5,"High":3,"Low":1,"Close":2,"Volume":"1"}]`}, nil)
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
	cs, err := New(srv.URL, "", "", "").Candles(ctx, "btc_idr", 15, want)
	if err != nil || len(cs) != want {
		t.Fatalf("%d candle, mau %d, err=%v", len(cs), want, err)
	}
	for i := 1; i < len(cs); i++ {
		if d := cs[i].Time.Unix() - cs[i-1].Time.Unix(); d != step {
			t.Fatalf("jarak candle ke-%d = %d detik", i, d)
		}
	}
}

func TestBalances(t *testing.T) {
	c := fake(t, nil, reply(`{"success":1,"return":{"balance":{"idr":50000,"btc":"0.10000000"},"balance_hold":{"idr":0,"btc":"0.20000000"}}}`))
	b, err := c.Balances(ctx)
	if err != nil || b["idr"].Free != 50000 || b["btc"] != (exchange.Balance{Free: 0.1, Held: 0.2}) {
		t.Fatalf("%+v %v", b, err)
	}
	for name, body := range map[string]string{
		"tanpa saldo": `{"success":1,"return":{}}`,
		"tanpa hold":  `{"success":1,"return":{"balance":{"idr":1}}}`,
		"gagal":       `{"success":0,"error":"Invalid credentials","error_code":"invalid_credentials"}`,
		"rusak":       `oops`,
	} {
		if _, err := fake(t, nil, reply(body)).Balances(ctx); err == nil {
			t.Errorf("%s: harus error, bukan saldo nol", name)
		}
	}
}

func TestPlace(t *testing.T) {
	public := map[string]string{"/api/pairs": pairsJSON, "/api/price_increments": incJSON}
	req := exchange.OrderRequest{ClientID: "sm-1", Pair: "btc_idr", Side: exchange.Buy, Type: exchange.Limit, Price: 894108000, Qty: 0.00019098}

	var got url.Values
	c := fake(t, public, func(w http.ResponseWriter, f url.Values) {
		got = f
		io.WriteString(w, `{"success":1,"return":{"order_id":59632813}}`)
	})
	id, err := c.Place(ctx, req)
	if err != nil || id != "59632813" {
		t.Fatalf("id=%q err=%v", id, err)
	}
	for k, want := range map[string]string{"method": "trade", "type": "buy", "price": "894108000", "btc": "0.00019098", "order_type": "limit", "client_order_id": "sm-1", "idr": ""} {
		if got.Get(k) != want {
			t.Errorf("%s = %q, mau %q", k, got.Get(k), want)
		}
	}
	if _, err := c.Place(ctx, exchange.OrderRequest{ClientID: "sm-2", Pair: "btc_idr", Side: exchange.Sell, Type: exchange.Market, Qty: 0.0001}); err != nil {
		t.Fatal(err)
	}
	if got.Has("price") || got.Get("order_type") != "market" {
		t.Errorf("market sell salah: %v", got)
	}

	got = nil
	bad := req
	bad.Price++
	if _, err := c.Place(ctx, bad); !exchange.Rejected(err) || got != nil {
		t.Errorf("harga tidak valid harus ditolak sebelum dikirim: %v", err)
	}
	c = fake(t, public, reply(`{"success":0,"error":"client order id sm-1 already exists"}`))
	if _, err := c.Place(ctx, req); !errors.Is(err, exchange.ErrDuplicateID) {
		t.Errorf("duplikat tidak dikenali: %v", err)
	}
	c = fake(t, public, reply(`{"success":0,"error":"Insufficient balance."}`))
	if _, err := c.Place(ctx, req); !exchange.Rejected(err) {
		t.Errorf("penolakan harus pasti: %v", err)
	}
	// Gangguan server: order mungkin sudah masuk, jadi tidak boleh dianggap ditolak.
	c = fake(t, public, func(w http.ResponseWriter, _ url.Values) {
		w.WriteHeader(502)
		io.WriteString(w, `{"success":0,"error":"x"}`)
	})
	if _, err := c.Place(ctx, req); err == nil || exchange.Rejected(err) {
		t.Errorf("502 harus berstatus tidak pasti: %v", err)
	}
}

func TestOrderParsing(t *testing.T) {
	near := func(a, b float64) bool { return a-b < 1e-12 && b-a < 1e-12 }
	for name, tc := range map[string]struct {
		body   string
		filled float64
		ok     bool
	}{
		"koin sebagian":    {`"type":"sell","price":"100","order_btc":"2","remain_btc":"0.5","status":"open"`, 1.5, true},
		"rupiah batal":     {`"type":"buy","price":"100207000","order_rp":"336058","remain_rp":"336058","refund_idr":"3866","status":"cancelled"`, 0, true},
		"rupiah terisi":    {`"type":"buy","price":"100","order_rp":"1000","remain_rp":"0","refund_idr":"100","status":"filled"`, 9, true},
		"tanpa jumlah":     {`"type":"buy","price":"100","status":"filled"`, 0, false},
		"status baru":      {`"type":"buy","price":"100","order_btc":"1","remain_btc":"0","status":"aneh"`, 0, false},
		"sisa tidak wajar": {`"type":"buy","price":"100","order_btc":"1","remain_btc":"2","status":"open"`, 0, false},
	} {
		c := fake(t, nil, reply(`{"success":1,"return":{"order":{"order_id":"1","client_order_id":"sm-1",`+tc.body+`}}}`))
		o, err := c.OrderByClientID(ctx, "btc_idr", "sm-1")
		if (err == nil) != tc.ok || (tc.ok && !near(o.FilledQty, tc.filled)) {
			t.Errorf("%s: %+v err=%v", name, o, err)
		}
	}
}

func TestOpenOrders(t *testing.T) {
	c := fake(t, nil, reply(`{"success":1,"return":{"orders":[{"order_id":"172","client_order_id":"a","price":"421004000","type":"sell","order_btc":"0.02","remain_btc":"0.01"}]}}`))
	if os, err := c.OpenOrders(ctx, "btc_idr"); err != nil || len(os) != 1 || os[0].Status != exchange.Open {
		t.Fatalf("%+v %v", os, err)
	}
	if _, err := fake(t, nil, reply(`{"success":1,"return":{}}`)).OpenOrders(ctx, "btc_idr"); err == nil {
		t.Error("daftar yang hilang tidak boleh dianggap kosong")
	}
}

func TestErrorsDoNotLeakAccountData(t *testing.T) {
	c := fake(t, nil, reply(`{"email":"orang@contoh.id"}`))
	if _, err := c.Balances(ctx); err == nil || strings.Contains(err.Error(), "orang@contoh.id") {
		t.Errorf("err=%v", err)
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
		c := New(srv.URL, "", "", "")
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
		c := New(srv.URL, "", "", "")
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
	c := fake(t, map[string]string{"/api/pairs": pairsJSON, "/api/price_increments": `{"increments":{"btc_idr":"1000"}}`}, nil)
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
	c := fake(t, map[string]string{"/api/ticker_all": `{"tickers":{"btc_idr":{"buy":"900"},"ada_idr":{"buy":"rusak"},"nol_idr":{"buy":"0"},"eth_btc":{"buy":"1"}}}`}, nil)
	p, err := c.Prices(ctx)
	if err != nil || len(p) != 1 || p["btc"] != 900 {
		t.Errorf("%v %v", p, err)
	}
}
