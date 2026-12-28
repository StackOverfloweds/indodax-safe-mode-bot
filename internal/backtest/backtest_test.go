package backtest

import (
	"math"
	"testing"
	"time"

	"safe-mode/internal/exchange"
	"safe-mode/internal/risk"
	"safe-mode/internal/strategy"
)

var (
	policy = risk.Policy{TakeProfitPct: 7, StopLossPct: 4, MaxDailyLossPct: 5, MaxPositionPct: 100, MinModal: 20000,
		SplitA: 60, SplitB: 40, EntryTTL: 15 * time.Minute}
	rules = exchange.Rules{Pair: "btc_idr", PriceTick: 1, QtyStep: 1e-8, MinNotional: 10000, MinQty: 1e-8, MakerFee: 0.001, TakerFee: 0.002, Tradable: true}
	opts  = Options{Cash: 1_000_000, SlippagePct: 0.1, Minutes: 15}
)

// series membangun candle dari harga penutupan dengan sumbu kecil di kedua sisi.
func series(closes []float64) []exchange.Candle {
	cs := make([]exchange.Candle, len(closes))
	prev := closes[0]
	for i, c := range closes {
		cs[i] = exchange.Candle{Time: time.Unix(1_800_000_000+int64(i)*900, 0), Open: prev, Close: c,
			High: max(prev, c) * 1.002, Low: min(prev, c) * 0.996}
		prev = c
	}
	return cs
}

func wave(n int) []exchange.Candle {
	out := make([]float64, n)
	for i := range out {
		x := float64(i)
		out[i] = 1e6 * (1 + 0.06*math.Sin(x/40) + 0.01*math.Sin(x/5))
	}
	return series(out)
}

func TestAccounting(t *testing.T) {
	r := Run(wave(3000), policy, rules, opts)
	if len(r.Trades) < 5 {
		t.Fatalf("hanya %d trade, data uji tidak berguna", len(r.Trades))
	}
	sum := 0.0
	for _, tr := range r.Trades {
		sum += tr.PnL
		if tr.Closed.Before(tr.Opened) {
			t.Error("trade ditutup sebelum dibuka")
		}
		if tr.Reason == risk.TakeProfit && tr.PnL <= 0 {
			t.Errorf("TP tetapi rugi: %+v", tr)
		}
	}
	if !r.OpenPosition && math.Abs(r.StartEquity+sum-r.EndEquity) > 1e-3 {
		t.Errorf("jumlah PnL %.4f tidak cocok dengan ekuitas %.4f", sum, r.EndEquity-r.StartEquity)
	}
	free := rules
	free.MakerFee, free.TakerFee = 0, 0
	if Run(wave(3000), policy, free, opts).EndEquity <= r.EndEquity {
		t.Error("biaya transaksi tidak mengurangi hasil")
	}
}

// Mengubah candle masa depan tidak boleh mengubah trade yang sudah terjadi.
func TestNoLookahead(t *testing.T) {
	a, b := wave(2000), wave(2000)
	const cut = 1200
	for i := cut; i < len(b); i++ {
		b[i].Open, b[i].High, b[i].Low, b[i].Close = 5e6, 5e6, 5e6, 5e6
	}
	before := func(r Result) (out []Trade) {
		for _, tr := range r.Trades {
			if tr.Closed.Before(a[cut].Time) {
				out = append(out, tr)
			}
		}
		return out
	}
	x, y := before(Run(a, policy, rules, opts)), before(Run(b, policy, rules, opts))
	if len(x) == 0 || len(x) != len(y) {
		t.Fatalf("jumlah trade berbeda: %d dan %d", len(x), len(y))
	}
	for i := range x {
		if x[i] != y[i] {
			t.Errorf("trade %d berubah: %+v vs %+v", i, x[i], y[i])
		}
	}
}

func holding(entry float64) *sim {
	return &sim{p: policy, r: rules, qty: 0.999, gross: 1, cost: entry}
}

func TestCrashGapSellsAtMarketNotAtStop(t *testing.T) {
	// Harga anjlok melewati SL di antara dua candle: harga jual harus harga pasar.
	base := wave(3000)
	first := Run(base, policy, rules, opts).Trades[0]
	idx := int(first.Opened.Sub(base[0].Time)/(15*time.Minute)) + 1
	for i := idx; i < len(base); i++ {
		base[i].Open, base[i].High, base[i].Low, base[i].Close = 5e5, 5e5, 5e5, 5e5
	}
	got := Run(base, policy, rules, opts).Trades[0]
	if got.Reason != risk.StopLoss || got.Exit > 5e5 {
		t.Errorf("%+v", got)
	}
}

func TestFillNeedsPriceThrough(t *testing.T) {
	s := &sim{p: policy, r: rules, cash: 1000, orders: []pending{{Leg: risk.Leg{Price: 100, Qty: 1}}}}
	if s.fillBuys(exchange.Candle{Low: 100}) {
		t.Error("harga yang hanya menyentuh limit dianggap terisi")
	}
	if !s.fillBuys(exchange.Candle{Low: 99}) || s.cash != 900 || math.Abs(s.qty-0.999) > 1e-12 {
		t.Errorf("%+v", s)
	}
}

func TestSellAccounting(t *testing.T) {
	s := holding(100)
	s.sell(time.Unix(1, 0), 110, risk.TakeProfit)
	want := 0.999*110*0.998 - 100
	if got := s.res.Trades[0].PnL; math.Abs(got-want) > 1e-9 || math.Abs(s.day.Realized-want) > 1e-9 {
		t.Errorf("PnL %v, mau %v", got, want)
	}
}

func TestTooFewCandles(t *testing.T) {
	if r := Run(wave(strategy.MinCandles), policy, rules, opts); r.EndEquity != opts.Cash || len(r.Trades) != 0 {
		t.Errorf("%+v", r)
	}
}
