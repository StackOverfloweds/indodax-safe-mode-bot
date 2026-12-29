package indodax

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"safe-mode/internal/exchange"
)

// Contoh dari dokumentasi resmi Trade API v2.
func TestSignMatchesDocs(t *testing.T) {
	got := sign("f60617a68fcce028f0a90bc9eb765d17379eb548cc935c01a7ee3186eecf870e9b68f27a31bcfe8d",
		"symbol=btcidr&limit=100&timestamp=1578304294000&recvWindow=5000")
	if got != "58b503019a8f2754af7097b4d981913a8dca9e5cb2b408061cbd48736a940558" {
		t.Error(got)
	}
}

type answer struct {
	code int
	body string
}

type call struct {
	route string
	form  url.Values
}

// v2 menjalankan Trade API palsu. Setiap rute menjawab berurutan; jawaban terakhir diulang.
func v2(t *testing.T, routes map[string][]answer) (*Trader, *[]call) {
	t.Helper()
	calls := &[]call{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/pairs":
			io.WriteString(w, pairsJSON)
			return
		case "/api/price_increments":
			io.WriteString(w, incJSON)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		payload := r.URL.RawQuery + string(raw)
		if (r.Method == "POST") != (r.URL.RawQuery == "") || r.Header.Get("X-APIKEY") != "kunci" ||
			r.Header.Get("Sign") != sign("rahasia", payload) {
			t.Errorf("permintaan salah: %s %s", r.Method, r.URL)
		}
		f, _ := url.ParseQuery(payload)
		if f.Get("timestamp") == "" {
			t.Error("tanpa timestamp")
		}
		route := r.Method + " " + strings.TrimPrefix(r.URL.Path, "/api/v2/")
		*calls = append(*calls, call{route, f})
		as := routes[route]
		if len(as) == 0 {
			t.Errorf("rute tak terduga: %s", route)
			w.WriteHeader(500)
			return
		}
		if len(as) > 1 {
			routes[route] = as[1:]
		}
		w.WriteHeader(as[0].code)
		io.WriteString(w, as[0].body)
	}))
	t.Cleanup(srv.Close)
	return NewTrader(New(srv.URL), srv.URL+"/", "kunci", "rahasia"), calls
}

func one(route string, code int, body string) map[string][]answer {
	return map[string][]answer{route: {{code, body}}}
}

const (
	notFound = `{"code":-2013,"msg":"Order not found or not yet available."}`
	placed   = `{"symbol":"BTCIDR","orderId":6423,"clientOrderId":"sm-1","side":"BUY","type":"LIMIT","price":"894108000","origQty":"0.00019098","executedQty":"0.0"}`
)

var buyOrder = exchange.OrderRequest{ClientID: "sm-1", Pair: "btc_idr", Side: exchange.Buy, Type: exchange.Limit, Price: 894108000, Qty: 0.00019098}

func TestAccount(t *testing.T) {
	tr, _ := v2(t, one("GET account", 200, `{"canTrade":true,"canWithdraw":false,"canWithdrawFiat":true,"balances":[{"asset":"IDR","free":"1500","locked":"20"},{"asset":"BTC","free":"0.5","locked":"0.00000000"}],"uid":1}`))
	b, err := tr.Balances(ctx)
	if err != nil || len(b) != 2 || b["idr"] != (exchange.Balance{Free: 1500, Held: 20}) || b["btc"].Free != 0.5 {
		t.Errorf("%v %v", b, err)
	}
	if p, err := tr.Permissions(ctx); err != nil || p != (Permissions{Trade: true, WithdrawFiat: true}) {
		t.Errorf("%+v %v", p, err)
	}
	for name, body := range map[string]string{"tanpa daftar": `{"uid":1}`, "tanpa idr": `{"balances":[]}`,
		"tanpa locked": `{"balances":[{"asset":"IDR","free":"1"}]}`, "rusak": `oops`} {
		tr, _ := v2(t, one("GET account", 200, body))
		if _, err := tr.Balances(ctx); err == nil {
			t.Errorf("%s: harus error, bukan saldo nol", name)
		}
	}
	// Untuk tampilan, akun kosong bukan kesalahan.
	tr, _ = v2(t, one("GET account", 200, `{"balances":[]}`))
	if b, err := tr.Account.Balances(ctx); err != nil || len(b) != 0 {
		t.Errorf("%v %v", b, err)
	}
}

func TestPlace(t *testing.T) {
	tr, calls := v2(t, one("POST order", 200, placed))
	id, err := tr.Place(ctx, buyOrder)
	if err != nil || id != "6423" {
		t.Fatalf("id=%q err=%v", id, err)
	}
	for k, want := range map[string]string{"symbol": "BTCIDR", "side": "BUY", "type": "LIMIT", "price": "894108000", "quantity": "0.00019098",
		"newClientOrderId": "sm-1", "timeInForce": "GTC", "quoteOrderQty": ""} {
		if got := (*calls)[0].form.Get(k); got != want {
			t.Errorf("%s = %q, mau %q", k, got, want)
		}
	}
	if _, err := tr.Place(ctx, exchange.OrderRequest{ClientID: "sm-1", Pair: "btc_idr", Side: exchange.Sell, Type: exchange.Market, Qty: 0.0001}); err != nil {
		t.Fatal(err)
	}
	if f := (*calls)[1].form; f.Has("price") || f.Has("timeInForce") || f.Get("type") != "MARKET" || f.Get("side") != "SELL" || f.Get("quantity") != "0.00010000" {
		t.Errorf("market sell salah: %v", f)
	}
	bad := buyOrder
	bad.Price++
	if _, err := tr.Place(ctx, bad); !exchange.Rejected(err) || len(*calls) != 2 {
		t.Errorf("harga tidak valid harus ditolak sebelum dikirim: %v", err)
	}
}

func TestPlaceFailures(t *testing.T) {
	for name, tc := range map[string]struct {
		answer
		rejected, duplicate bool
	}{
		"saldo kurang":       {answer{400, `{"code":-2010,"msg":"Insufficient balance."}`}, true, false},
		"parameter":          {answer{400, `{"code":-1130,"msg":"Invalid parameter value.\n\nx"}`}, true, false},
		"izin":               {answer{403, `{"code":-2015,"msg":"Access denied."}`}, true, false},
		"id ganda":           {answer{400, `{"code":-2010,"msg":"Duplicate client order ID"}`}, false, true},
		"permintaan ganda":   {answer{400, `{"code":-1000,"msg":"Unknown error."}`}, false, false},
		"gangguan server":    {answer{500, `{"code":-1001,"msg":"Internal error"}`}, false, false},
		"server mati":        {answer{502, `<html>`}, false, false},
		"terlalu sering":     {answer{429, `{"code":-1003,"msg":"Too many requests."}`}, false, false},
		"firewall":           {answer{403, `<html>`}, false, false},
		"dialihkan":          {answer{302, ``}, false, false},
		"jawaban rusak":      {answer{200, `<html>`}, false, false},
		"jawaban order lain": {answer{200, `{"orderId":1,"clientOrderId":"lain"}`}, false, false},
	} {
		tr, calls := v2(t, map[string][]answer{"POST order": {tc.answer}})
		_, err := tr.Place(ctx, buyOrder)
		if err == nil || exchange.Rejected(err) != tc.rejected || errors.Is(err, exchange.ErrDuplicateID) != tc.duplicate {
			t.Errorf("%s: %v", name, err)
		}
		if len(*calls) != 1 {
			t.Errorf("%s: order dikirim %d kali", name, len(*calls))
		}
	}
}

func TestOrderByClientID(t *testing.T) {
	body := func(s string) string { return `{"symbol":"BTCIDR","orderId":6423,"clientOrderId":"sm-1",` + s + `}` }
	for name, tc := range map[string]struct {
		body   string
		status exchange.Status
		filled float64
		price  float64
	}{
		"baru":           {`"side":"BUY","type":"LIMIT","price":"100","origQty":"2","executedQty":"0","status":"NEW"`, exchange.Open, 0, 100},
		"sebagian":       {`"side":"BUY","type":"LIMIT","price":"100","origQty":"2","executedQty":"1.5","status":"PARTIALLY_FILLED"`, exchange.Open, 1.5, 100},
		"penuh":          {`"side":"BUY","type":"LIMIT","price":100,"origQty":2,"executedQty":2,"status":"FILLED"`, exchange.Filled, 2, 100},
		"batal sebagian": {`"side":"BUY","type":"LIMIT","price":"100","origQty":"2","executedQty":"1","status":"CANCELLED"`, exchange.Cancelled, 1, 100},
		"ditolak":        {`"side":"BUY","type":"LIMIT","price":"100","origQty":"2","executedQty":"0","status":"REJECTED"`, exchange.Cancelled, 0, 100},
	} {
		tr, _ := v2(t, one("GET order", 200, body(tc.body)))
		o, err := tr.OrderByClientID(ctx, "btc_idr", "sm-1")
		if err != nil || o.Status != tc.status || o.FilledQty != tc.filled || o.Price != tc.price {
			t.Errorf("%s: %+v %v", name, o, err)
		}
	}
	for name, b := range map[string]string{
		"status baru":  `"side":"BUY","type":"LIMIT","price":"1","origQty":"2","executedQty":"0","status":"ANEH"`,
		"tanpa jumlah": `"side":"BUY","type":"LIMIT","price":"1","status":"FILLED"`,
		"tidak wajar":  `"side":"BUY","type":"LIMIT","price":"1","origQty":"2","executedQty":"3","status":"FILLED"`,
	} {
		tr, _ := v2(t, one("GET order", 200, body(b)))
		if o, err := tr.OrderByClientID(ctx, "btc_idr", "sm-1"); err == nil || exchange.Rejected(err) {
			t.Errorf("%s: %+v %v", name, o, err)
		}
	}
	tr, _ := v2(t, one("GET order", 200, strings.Replace(placed, `"sm-1"`, `"lain"`, 1)))
	if _, err := tr.OrderByClientID(ctx, "btc_idr", "sm-1"); err == nil {
		t.Error("order lain diterima")
	}
}

func TestMarketSellUsesTradePrices(t *testing.T) {
	sold := `{"symbol":"BTCIDR","orderId":1,"clientOrderId":"sm-1","side":"SELL","type":"MARKET","price":"5","origQty":"3","executedQty":"3","status":"FILLED"}`
	for name, tc := range map[string]struct {
		answer
		want float64
	}{
		"rata-rata":     {answer{200, `{"data":[{"clientOrderId":"sm-1","price":"100","qty":"1"},{"clientOrderId":"sm-1","price":"130","qty":"2"},{"clientOrderId":"x","price":"9","qty":"9"}]}`}, 120},
		"belum lengkap": {answer{200, `{"data":[{"clientOrderId":"sm-1","price":"100","qty":"1"}]}`}, 0},
		"gagal":         {answer{500, ``}, 0},
	} {
		tr, _ := v2(t, map[string][]answer{"GET order": {{200, sold}}, "GET myTrades": {tc.answer}})
		if o, err := tr.OrderByClientID(ctx, "btc_idr", "sm-1"); err != nil || o.Price != tc.want || o.FilledQty != 3 {
			t.Errorf("%s: %+v %v", name, o, err)
		}
	}
}

func TestOrderNotVisibleYet(t *testing.T) {
	// Baru dipasang: ditunggu sebentar, bukan dianggap hilang.
	tr, calls := v2(t, map[string][]answer{"POST order": {{200, placed}},
		"GET order": {{404, notFound}, {200, strings.TrimSuffix(placed, "}") + `,"status":"NEW"}`}}})
	if _, err := tr.Place(ctx, buyOrder); err != nil {
		t.Fatal(err)
	}
	if o, err := tr.OrderByClientID(ctx, "btc_idr", "sm-1"); err != nil || o.Status != exchange.Open || len(*calls) != 3 {
		t.Errorf("%+v %v", o, err)
	}

	history := func(a answer) (exchange.Order, error) {
		tr, _ := v2(t, map[string][]answer{"GET order": {{404, notFound}}, "GET order/histories": {a}})
		return tr.OrderByClientID(ctx, "btc_idr", "sm-1")
	}
	o, err := history(answer{200, `{"data":[{"orderId":"btcidr-limit-1","clientOrderId":"sm-1","symbol":"btcidr","side":"BUY","type":"LIMIT","status":"FILLED","price":"100","oriQty":"2","executedQty":"2"}]}`})
	if err != nil || o.Status != exchange.Filled || o.FilledQty != 2 {
		t.Errorf("riwayat: %+v %v", o, err)
	}
	if _, err := history(answer{200, `{"data":[]}`}); !exchange.NotFound(err) {
		t.Errorf("benar-benar tidak ada: %v", err)
	}
	for name, a := range map[string]answer{"gagal": {500, ``}, "ditolak": {400, notFound}, "tanpa daftar": {200, `{}`},
		"penuh": {200, `{"data":[` + strings.Repeat(`{"clientOrderId":"x"},`, historyLimit-1) + `{"clientOrderId":"x"}]}`}} {
		if _, err := history(a); err == nil || exchange.NotFound(err) || exchange.Rejected(err) {
			t.Errorf("%s: tidak boleh dianggap hilang: %v", name, err)
		}
	}
}

func TestOpenOrdersAndCancel(t *testing.T) {
	tr, calls := v2(t, map[string][]answer{"DELETE order": {{200, `{"orderId":1}`}, {404, `{"code":-2013,"msg":"order sm-1 is not exists"}`}},
		"GET openOrders": {{200, `[` + strings.TrimSuffix(placed, "}") + `,"status":"NEW"}]`}, {200, `[]`}, {200, `null`}}})
	if os, err := tr.OpenOrders(ctx, "btc_idr"); err != nil || len(os) != 1 || os[0].ClientID != "sm-1" {
		t.Errorf("%+v %v", os, err)
	}
	if os, err := tr.OpenOrders(ctx, "btc_idr"); err != nil || len(os) != 0 {
		t.Errorf("%+v %v", os, err)
	}
	if _, err := tr.OpenOrders(ctx, "btc_idr"); err == nil {
		t.Error("daftar yang hilang tidak boleh dianggap kosong")
	}
	if err := tr.Cancel(ctx, "btc_idr", "sm-1"); err != nil || (*calls)[3].form.Get("origClientOrderId") != "sm-1" {
		t.Error(err)
	}
	if err := tr.Cancel(ctx, "btc_idr", "sm-1"); !exchange.NotFound(err) {
		t.Error(err)
	}
}

func TestPrivateErrorsAndLimits(t *testing.T) {
	tr, _ := v2(t, one("GET account", 200, `{"email":"orang@contoh.id"}`))
	if _, err := tr.Balances(ctx); err == nil || strings.Contains(err.Error(), "orang") {
		t.Error(err)
	}
	tr, _ = v2(t, one("GET account", 429, `{"code":-1003,"msg":"Too many requests."}`))
	tr.Balances(ctx)
	if d := time.Until(tr.p.next); d < privateBlock-time.Second {
		t.Errorf("jeda setelah 429 hanya %s", d)
	}
	a := NewAccount("http://127.0.0.1:1", "kunci", "rahasia")
	if _, err := a.Balances(ctx); err == nil || strings.Contains(err.Error(), "timestamp") {
		t.Error(err)
	}
}

// Permintaan yang terlambat sampai diulang dengan cap waktu baru dan ID order yang sama.
func TestLateRequestIsResent(t *testing.T) {
	late := answer{400, `{"code":-1021,"msg":"Invalid timestamp. Timestamp for this request is outside of the recvWindow."}`}
	tr, calls := v2(t, map[string][]answer{"POST order": {late, late, {200, placed}}})
	if _, err := tr.Place(ctx, buyOrder); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, c := range *calls {
		seen[c.form.Get("timestamp")] = true
		if c.form.Get("newClientOrderId") != buyOrder.ClientID {
			t.Errorf("ID order berubah: %v", c.form)
		}
	}
	if len(*calls) != 3 || len(seen) != 3 {
		t.Errorf("%d kiriman, %d cap waktu", len(*calls), len(seen))
	}
	tr, calls = v2(t, map[string][]answer{"GET account": {late}})
	if _, err := tr.Balances(ctx); !exchange.Late(err) || !exchange.Rejected(err) || len(*calls) != lateTries {
		t.Errorf("%v setelah %d kiriman", err, len(*calls))
	}
	// Penolakan lain tidak pernah diulang.
	tr, calls = v2(t, one("POST order", 400, `{"code":-2010,"msg":"Insufficient balance"}`))
	if _, err := tr.Place(ctx, buyOrder); err == nil || exchange.Late(err) || len(*calls) != 1 {
		t.Errorf("%v setelah %d kiriman", err, len(*calls))
	}
}
