package scan

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"safe-mode/internal/exchange"
	"safe-mode/internal/strategy"
)

var now = time.Date(2026, 12, 29, 9, 0, 0, 0, time.UTC)

func scanner(mode string) *Scanner {
	s := New(Config{Mode: mode, Timeframe: 240, StopATR: 5, MinVolume: 5e8, Core: []string{"btc_idr"}}, nil)
	s.now = func() time.Time { return now }
	return s
}

func good() (exchange.Quote, *entry) {
	return exchange.Quote{Pair: "abc_idr", Last: 1000, Bid: 999, Ask: 1001},
		&entry{tradable: true, scanned: true, volume: 1e9, signal: strategy.Signal{Ready: true, Action: strategy.Buy,
			CandleTime: now.Truncate(4 * time.Hour).Add(-4 * time.Hour), Close: 1000, Breakout: 990, Trend: 800, ATR: 20}}
}

func TestJudge(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*exchange.Quote, *entry)
		ok     bool
	}{
		"layak":        {func(*exchange.Quote, *entry) {}, true},
		"sepi":         {func(_ *exchange.Quote, e *entry) { e.volume = 4e8 }, false},
		"bergejolak":   {func(_ *exchange.Quote, e *entry) { e.signal.ATR = 31 }, false},
		"stablecoin":   {func(_ *exchange.Quote, e *entry) { e.signal.ATR = 1 }, false},
		"spread lebar": {func(m *exchange.Quote, _ *entry) { m.Ask = 1010 }, false},
		"tanpa bid":    {func(m *exchange.Quote, _ *entry) { m.Bid = 0 }, false},
		"dihentikan":   {func(_ *exchange.Quote, e *entry) { e.tradable = false }, false},
		"koin baru":    {func(_ *exchange.Quote, e *entry) { e.signal = strategy.Signal{Action: strategy.Wait} }, false},
		"basi":         {func(_ *exchange.Quote, e *entry) { e.signal.CandleTime = now.Add(-24 * time.Hour) }, false},
		"inti, sepi":   {func(m *exchange.Quote, e *entry) { m.Pair, e.volume = "btc_idr", 1 }, true},
	} {
		m, e := good()
		tc.change(&m, e)
		if c := scanner("trade").judge(m, e); c.Eligible != tc.ok || (c.Reason == "") != tc.ok {
			t.Errorf("%s: %+v", name, c)
		}
	}
	m, e := good()
	e.signal.CandleTime = now.Add(-24 * time.Hour)
	if c := scanner("trade").judge(m, e); c.Action != strategy.Wait {
		t.Error("sinyal basi masih dipakai")
	}
}

func TestCandidates(t *testing.T) {
	for mode, want := range map[string][]string{"trade": {"ramai_idr", "abc_idr"}, "watch": nil} {
		s := scanner(mode)
		var ms []exchange.Quote
		add := func(pair string, change func(*entry)) {
			m, e := good()
			m.Pair = pair
			change(e)
			ms = append(ms, m)
			s.seen[pair] = e
		}
		add("abc_idr", func(*entry) {})
		add("ramai_idr", func(e *entry) { e.volume = 9e9 })
		add("sepi_idr", func(e *entry) { e.volume = 1 })
		add("tunggu_idr", func(e *entry) { e.signal.Action = strategy.Wait })
		add("btc_idr", func(*entry) {})
		ms = append(ms, exchange.Quote{Pair: "belum_idr"})
		s.publish(ms)
		if got := s.Candidates(); !slices.Equal(got, want) {
			t.Errorf("%s: %v, mau %v", mode, got, want)
		}
		if r := s.Result(); r.Total != 6 || r.Scanned != 5 {
			t.Errorf("%+v", r)
		}
	}
}

func TestDailyVolume(t *testing.T) {
	var cs []exchange.Candle
	for d := 1; d <= 30; d++ {
		v := 1.0
		if d <= 14 {
			v = 1000 // lonjakan di kurang dari separuh hari tidak mengangkat median
		}
		cs = append(cs, exchange.Candle{Time: now.Add(-24 * time.Hour * time.Duration(d)), Close: 10, Volume: v})
	}
	if v := dailyVolume(cs, now); v != 10 {
		t.Errorf("%v", v)
	}
	if v := dailyVolume(cs[:10], now); v != 0 {
		t.Errorf("hari kosong harus dihitung nol: %v", v)
	}
}

type fake struct {
	fail  error
	calls []string
}

func (f *fake) Markets(context.Context) ([]exchange.Quote, error) {
	return []exchange.Quote{{Pair: "a_idr", Last: 1}, {Pair: "b_idr", Last: 1}}, nil
}
func (f *fake) Rules(context.Context, string) (exchange.Rules, error) {
	return exchange.Rules{Tradable: true}, nil
}
func (f *fake) Candles(_ context.Context, p string, _, _ int) ([]exchange.Candle, error) {
	f.calls = append(f.calls, p)
	return nil, f.fail
}

// Koin yang sudah dinilai atau gagal tidak boleh diminta lagi sebelum waktunya.
func TestNoRepeatedRequests(t *testing.T) {
	f := &fake{}
	s := scanner("trade")
	s.src, s.cfg.Dir = f, t.TempDir()
	ms, _ := f.Markets(context.Background())
	pass := func() {
		for p := s.due(ms); p != ""; p = s.due(ms) {
			_ = s.examine(context.Background(), p)
		}
	}
	at := now
	s.now = func() time.Time { return at }
	pass()
	pass()
	if !slices.Equal(f.calls, []string{"a_idr", "b_idr"}) {
		t.Fatalf("%v", f.calls)
	}
	at = now.Truncate(4 * time.Hour).Add(4*time.Hour + settle)
	f.fail = errors.New("putus")
	pass()
	pass()
	if len(f.calls) != 4 {
		t.Errorf("%v", f.calls)
	}
}
