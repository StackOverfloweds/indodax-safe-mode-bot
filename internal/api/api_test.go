package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"safe-mode/internal/account"
	"safe-mode/internal/advisor"
	"safe-mode/internal/engine"
	"safe-mode/internal/exchange"
	"safe-mode/internal/mode"
	"safe-mode/internal/outlook"
	"safe-mode/internal/scan"
	"safe-mode/internal/store"
)

var noScan = scan.New(scan.Config{Mode: "off"}, nil).Result
var noRank = outlook.New(nil, nil, "", nil, nil).Board
var noAgent = advisor.NewMonitor("off", true, false, nil).Status

const token = "token-uji-yang-cukup-panjang"

type fakeBot struct {
	paused bool
	trades []store.Trade
}

func (b *fakeBot) Status() engine.Status {
	return engine.Status{Mode: "paper", Paused: b.paused, Pairs: []engine.PairStatus{}}
}
func (b *fakeBot) Candles(p string) ([]exchange.Candle, bool) {
	return []exchange.Candle{{Time: time.Unix(900, 0), Open: 1, High: 3, Low: 1, Close: 2, Volume: 5}}, p == "btc_idr"
}
func (b *fakeBot) Trades() []store.Trade  { return b.trades }
func (b *fakeBot) SetPaused(v bool) error { b.paused = v; return nil }

func (b *fakeBot) Ticks(p string) ([]engine.Tick, bool) { return nil, p == "btc_idr" }
func (b *fakeBot) Events() []engine.Event {
	return []engine.Event{{Message: "lama"}, {Message: "baru"}}
}
func (b *fakeBot) Trace(after int64) engine.Trace { return engine.Trace{Last: after} }
func (b *fakeBot) Recommend(a account.Snapshot) engine.Recommendation {
	r := engine.Recommendation{State: a.State}
	for _, x := range a.Assets {
		r.Capital += x.Free
	}
	return r
}
func (b *fakeBot) Equity() []store.EquityPoint { return nil }

func TestDashboardData(t *testing.T) {
	h := Handler(&fakeBot{}, account.Fixed(account.Off).Snapshot, noScan, noAgent, noRank, &fakeModes{}, token, nil)
	for path, want := range map[string]string{"/api/v1/ticks?pair=btc_idr": "[]", "/api/v1/equity": "[]", "/api/v1/account": `{"state":"off","error":"","updated_at":"0001-01-01T00:00:00Z","assets":[]}`, "/api/v1/scan": `{"mode":"off","total":0,"scanned":0,"updated_at":"0001-01-01T00:00:00Z","coins":[]}`, "/api/v1/outlook": `{"enabled":false,"updated_at":"0001-01-01T00:00:00Z","error":"","cost":0,"lessons":0,"horizons":[],"coins":[]}`, "/api/v1/trace?after=7": `{"last":7,"steps":[]}`} {
		if w := call(t, h, "GET", path, auth); w.Code != 200 || w.Body.String() != want {
			t.Errorf("%s: %d %s", path, w.Code, w.Body)
		}
	}
	if w := call(t, h, "GET", "/api/v1/trace?after=-1", auth); w.Code != 400 {
		t.Errorf("after negatif: %d", w.Code)
	}
	if w := call(t, h, "GET", "/api/v1/ticks?pair=x", auth); w.Code != 404 {
		t.Errorf("pair asing: %d", w.Code)
	}
	if b := call(t, h, "GET", "/api/v1/events", auth).Body.String(); strings.Index(b, "baru") > strings.Index(b, "lama") {
		t.Errorf("kejadian terbaru harus di depan: %s", b)
	}
	for _, n := range []int{0, 1, 999, 1000, 1001, 25000} {
		ps := make([]store.EquityPoint, n)
		for i := range ps {
			ps[i].Time = int64(i)
		}
		got := thin(ps, 1000)
		if len(got) > 1000 || (n > 0 && got[len(got)-1].Time != int64(n-1)) {
			t.Errorf("%d titik menjadi %d", n, len(got))
		}
	}
}

func call(t *testing.T, h http.Handler, method, path string, header map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, path, nil)
	for k, v := range header {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

var auth = map[string]string{"Authorization": "Bearer " + token}

func TestAuth(t *testing.T) {
	bot := &fakeBot{}
	h := Handler(bot, account.Fixed(account.Off).Snapshot, noScan, noAgent, noRank, &fakeModes{}, token, nil)
	if w := call(t, h, "GET", "/api/v1/health", nil); w.Code != 200 {
		t.Errorf("health: %d", w.Code)
	}
	for _, p := range []string{"GET /api/v1/status", "GET /api/v1/candles?pair=btc_idr", "GET /api/v1/trades", "GET /api/v1/ticks?pair=btc_idr", "GET /api/v1/events", "GET /api/v1/equity", "GET /api/v1/trace", "GET /api/v1/account", "GET /api/v1/recommendation", "GET /api/v1/scan", "GET /api/v1/agent", "GET /api/v1/outlook", "GET /api/v1/mode", "POST /api/v1/entries/pause", "POST /api/v1/entries/resume"} {
		method, path, _ := strings.Cut(p, " ")
		for _, a := range []string{"", token, "Bearer ", "Bearer salah", "Basic " + token} {
			if w := call(t, h, method, path, map[string]string{"Authorization": a}); w.Code != 401 {
				t.Errorf("%s dengan %q: %d", p, a, w.Code)
			}
		}
		if w := call(t, h, method, path, auth); w.Code != 200 {
			t.Errorf("%s: %d %s", p, w.Code, w.Body)
		}
	}
	if w := call(t, Handler(bot, account.Fixed(account.Off).Snapshot, noScan, noAgent, noRank, &fakeModes{}, "", nil), "GET", "/api/v1/status", map[string]string{"Authorization": "Bearer "}); w.Code != 401 {
		t.Error("token kosong tidak boleh membuka API")
	}
}

func TestPauseResume(t *testing.T) {
	bot := &fakeBot{}
	h := Handler(bot, account.Fixed(account.Off).Snapshot, noScan, noAgent, noRank, &fakeModes{}, token, nil)
	if w := call(t, h, "GET", "/api/v1/entries/pause", auth); w.Code != 405 || bot.paused {
		t.Errorf("GET tidak boleh mengubah keadaan: %d", w.Code)
	}
	if call(t, h, "POST", "/api/v1/entries/pause", auth); !bot.paused {
		t.Error("tidak terjeda")
	}
	if call(t, h, "POST", "/api/v1/entries/resume", auth); bot.paused {
		t.Error("tidak dilanjutkan")
	}
}

func TestCORS(t *testing.T) {
	h := Handler(&fakeBot{}, account.Fixed(account.Off).Snapshot, noScan, noAgent, noRank, &fakeModes{}, token, []string{"http://localhost:5173"})
	for origin, want := range map[string]string{"http://localhost:5173": "http://localhost:5173", "https://jahat.example": "", "": ""} {
		w := call(t, h, "OPTIONS", "/api/v1/status", map[string]string{"Origin": origin})
		if got := w.Header().Get("Access-Control-Allow-Origin"); got != want || w.Code != 204 {
			t.Errorf("%q: %d %q", origin, w.Code, got)
		}
	}
}

func TestCandlesAndTrades(t *testing.T) {
	bot := &fakeBot{trades: []store.Trade{{ID: "1", PnL: 10}, {ID: "2", PnL: -4}, {ID: "3", PnL: 1}}}
	h := Handler(bot, account.Fixed(account.Off).Snapshot, noScan, noAgent, noRank, &fakeModes{}, token, nil)
	if w := call(t, h, "GET", "/api/v1/candles?pair=x", auth); w.Code != 404 {
		t.Errorf("pair asing: %d", w.Code)
	}
	if b := call(t, h, "GET", "/api/v1/candles?pair=btc_idr", auth).Body.String(); b != `[{"time":900,"open":1,"high":3,"low":1,"close":2,"volume":5}]` {
		t.Error(b)
	}
	var l tradeList
	json.Unmarshal(call(t, h, "GET", "/api/v1/trades?limit=2", auth).Body.Bytes(), &l)
	if l.Total != 3 || l.Wins != 2 || l.PnL != 7 || len(l.Trades) != 2 || l.Trades[0].ID != "3" {
		t.Errorf("%+v", l)
	}
	for _, v := range []string{"0", "-1", "abc", "1001"} {
		if w := call(t, h, "GET", "/api/v1/trades?limit="+v, auth); w.Code != 400 {
			t.Errorf("limit=%s: %d", v, w.Code)
		}
	}
	if b := call(t, Handler(&fakeBot{}, account.Fixed(account.Off).Snapshot, noScan, noAgent, noRank, &fakeModes{}, token, nil), "GET", "/api/v1/trades", auth).Body.String(); !strings.Contains(b, `"trades":[]`) {
		t.Errorf("riwayat kosong harus berupa array: %s", b)
	}
}

// Field JSON setiap tipe harus sama persis dengan daftar required pada kontrak,
// karena tipe di repo frontend dihasilkan dari file itu. Field omitempty dicatat tanpa required.
func TestOpenAPIMatchesTypes(t *testing.T) {
	raw, err := os.ReadFile("../../docs/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	_, schemas, _ := strings.Cut(string(raw), "\n  schemas:\n")
	st := reflect.TypeOf(engine.Status{})
	field := func(t reflect.Type, name string) reflect.Type {
		f, _ := t.FieldByName(name)
		return f.Type
	}
	ps := reflect.TypeOf(engine.PairStatus{})
	for name, typ := range map[string]reflect.Type{
		"Status": st, "Day": field(st, "Day"), "PairStatus": ps, "Signal": field(ps, "Signal"), "Advice": reflect.TypeOf(advisor.Advice{}),
		"Position": reflect.TypeOf(engine.PositionStatus{}), "Entry": reflect.TypeOf(engine.EntryStatus{}),
		"Candle": reflect.TypeOf(candle{}), "TradeList": reflect.TypeOf(tradeList{}), "Trade": reflect.TypeOf(store.Trade{}),
		"Tick": reflect.TypeOf(engine.Tick{}), "Step": reflect.TypeOf(engine.Step{}), "Trace": reflect.TypeOf(engine.Trace{}),
		"Asset": reflect.TypeOf(engine.Asset{}), "Agent": reflect.TypeOf(advisor.AgentStatus{}), "AgentScore": reflect.TypeOf(advisor.Score{}), "AgentVersus": reflect.TypeOf(advisor.Versus{}), "AgentPoint": reflect.TypeOf(advisor.AgentPoint{}), "Decision": reflect.TypeOf(advisor.Decision{}), "Factor": reflect.TypeOf(advisor.Factor{}), "OutlookBoard": reflect.TypeOf(outlook.Board{}), "OutlookCoin": reflect.TypeOf(outlook.Coin{}), "Chance": reflect.TypeOf(advisor.Chance{}), "Record": reflect.TypeOf(advisor.Record{}), "ModeInfo": reflect.TypeOf(mode.Info{}), "Scan": reflect.TypeOf(scan.Result{}), "Coin": reflect.TypeOf(scan.Coin{}), "Recommendation": reflect.TypeOf(engine.Recommendation{}), "Suggestion": reflect.TypeOf(engine.Suggestion{}), "Account": reflect.TypeOf(account.Snapshot{}), "AccountAsset": reflect.TypeOf(account.Asset{}), "Cycle": reflect.TypeOf(engine.Cycle{}), "Event": reflect.TypeOf(engine.Event{}), "EquityPoint": reflect.TypeOf(store.EquityPoint{}),
	} {
		m := regexp.MustCompile(`(?s)(?:^|\n)    ` + name + `:\n.*?required: \[([^\]]*)\]`).FindStringSubmatch(schemas)
		if m == nil {
			t.Errorf("skema %s tidak ada", name)
			continue
		}
		want := strings.Split(m[1], ", ")
		var got []string
		for i := range typ.NumField() {
			field, optional := strings.CutSuffix(typ.Field(i).Tag.Get("json"), ",omitempty")
			if !optional {
				got = append(got, field)
				continue
			}
			body := regexp.MustCompile(`(?s)(?:^|\n)    ` + name + `:\n(.*?)(?:\n    \w|$)`).FindStringSubmatch(schemas)
			if !strings.Contains(body[1], "\n        "+field+":") {
				t.Errorf("%s.%s tidak ada di kontrak", name, field)
			}
		}
		slices.Sort(want)
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("%s: Go %v, kontrak %v", name, got, want)
		}
	}
}

type fakeModes struct{ to, confirm string }

func (f *fakeModes) Info() mode.Info { return mode.Info{Mode: "paper", Next: f.to} }
func (f *fakeModes) Change(_ context.Context, to, confirm string) error {
	if to == "live" && confirm != mode.Phrase {
		return &mode.RefusedError{Why: "Ketik dulu"}
	}
	f.to, f.confirm = to, confirm
	return nil
}

func TestRecommendForAmount(t *testing.T) {
	h := Handler(&fakeBot{}, account.Fixed(account.Off).Snapshot, noScan, noAgent, noRank, &fakeModes{}, token, nil)
	for q, want := range map[string]string{"": `"capital":0`, "?amount=200000": `"capital":200000`} {
		if w := call(t, h, "GET", "/api/v1/recommendation"+q, auth); w.Code != 200 || !strings.Contains(w.Body.String(), want) {
			t.Errorf("%q: %d %s", q, w.Code, w.Body)
		}
	}
	for _, v := range []string{"0", "-5", "1.5", "NaN", "abc", "1000000000001", "99999999999999999999"} {
		if w := call(t, h, "GET", "/api/v1/recommendation?amount="+v, auth); w.Code != 400 {
			t.Errorf("%s: %d", v, w.Code)
		}
	}
}

func TestChangeMode(t *testing.T) {
	m := &fakeModes{}
	h := Handler(&fakeBot{}, account.Fixed(account.Off).Snapshot, noScan, noAgent, noRank, m, token, nil)
	post := func(body, bearer string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/api/v1/mode", strings.NewReader(body))
		r.Header.Set("Authorization", bearer)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	ok := "Bearer " + token
	if w := post(`{"mode":"live","confirm":"SAYA PAHAM RESIKONYA"}`, "Bearer salah"); w.Code != 401 || m.to != "" {
		t.Errorf("tanpa token: %d", w.Code)
	}
	for body, code := range map[string]int{"": 400, "x": 400, `{"mode":"` + strings.Repeat("a", 2000) + `"}`: 400, `{"mode":"live"}`: 409} {
		if w := post(body, ok); w.Code != code || m.to != "" {
			t.Errorf("%.20s: %d %s", body, w.Code, w.Body)
		}
	}
	if w := post(`{"mode":"live","confirm":"SAYA PAHAM RESIKONYA"}`, ok); w.Code != 200 || m.to != "live" || !strings.Contains(w.Body.String(), `"next":"live"`) {
		t.Errorf("%d %s", w.Code, w.Body)
	}
}
