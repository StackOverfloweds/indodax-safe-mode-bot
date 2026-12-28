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
	policy = risk.Policy{StopATR: 5, RiskPct: 4, MaxPositionPct: 100, MinModal: 20000}
	rules  = exchange.Rules{Pair: "btc_idr", PriceTick: 1, QtyStep: 1e-8, MinNotional: 10000, MinQty: 1e-8, TakerFee: 0.002, SellTax: 0.0021, Tradable: true}
	opts   = Options{Cash: 1_000_000, SlippagePct: 0.1}
)

func series(n int, f func(x float64) float64) []exchange.Candle {
	cs := make([]exchange.Candle, n)
	prev := f(0)
	for i := range cs {
		c := f(float64(i))
		cs[i] = exchange.Candle{Time: time.Unix(1_600_000_000+int64(i)*14400, 0), Open: prev, Close: c,
			High: max(prev, c) * 1.001, Low: min(prev, c) * 0.999}
		prev = c
	}
	return cs
}

// wave naik perlahan dengan siklus bull dan bear yang jelas.
func wave(n int) []exchange.Candle {
	return series(n, func(x float64) float64 { return 1e6 * math.Exp(x/6000+0.5*math.Sin(x/250)+0.02*math.Sin(x/7)) })
}

func TestAccounting(t *testing.T) {
	r := Run(wave(9000), policy, rules, opts)
	if len(r.Trades) < 3 {
		t.Fatalf("hanya %d trade", len(r.Trades))
	}
	sum := 0.0
	for _, tr := range r.Trades {
		sum += tr.PnL
	}
	if !r.OpenPosition && math.Abs(r.Start+sum-r.End()) > 1e-3 {
		t.Errorf("jumlah PnL %.4f, perubahan ekuitas %.4f", sum, r.End()-r.Start)
	}
	free := rules
	free.TakerFee, free.SellTax = 0, 0
	if Run(wave(9000), policy, free, opts).End() <= r.End() {
		t.Error("biaya tidak mengurangi hasil")
	}
}

// Mengubah candle masa depan tidak boleh mengubah apa pun yang sudah terjadi.
func TestNoLookahead(t *testing.T) {
	const cut = 6000
	a, b := wave(9000), wave(9000)
	for i := cut; i < len(b); i++ {
		b[i].Open, b[i].High, b[i].Low, b[i].Close = 5e8, 5e8, 5e8, 5e8
	}
	x, y := Run(a, policy, rules, opts), Run(b, policy, rules, opts)
	for i := range cut - strategy.Window {
		if x.Curve[i] != y.Curve[i] {
			t.Fatalf("ekuitas pada %s berubah", x.Curve[i].Time)
		}
	}
	if len(x.Trades) == 0 || !x.Trades[0].Closed.Before(a[cut].Time) {
		t.Fatal("tidak ada trade sebelum titik potong")
	}
}

func TestCrashGapSellsAtMarketNotAtStop(t *testing.T) {
	cs := wave(9000)
	first := Run(cs, policy, rules, opts).Trades[0]
	from := int(first.Opened.Sub(cs[0].Time)/(4*time.Hour)) + 1
	for i := from; i < len(cs); i++ {
		cs[i].Open, cs[i].High, cs[i].Low, cs[i].Close = 1e5, 1e5, 1e5, 1e5
	}
	got := Run(cs, policy, rules, opts).Trades[0]
	if got.Reason != risk.StopLoss || got.Exit > 1e5 {
		t.Errorf("%+v", got)
	}
}

func TestScaleAndFrom(t *testing.T) {
	o := opts
	o.Scale = func([]exchange.Candle) float64 { return 0 }
	if r := Run(wave(9000), policy, rules, o); len(r.Trades) != 0 || r.End() != r.Start {
		t.Error("skala nol tetap membeli")
	}
	o = opts
	o.From = wave(9000)[8000].Time
	if r := Run(wave(9000), policy, rules, o); len(r.Curve) != 1000 {
		t.Errorf("%d titik, mau 1000", len(r.Curve))
	}
	if r := Run(wave(strategy.Window), policy, rules, opts); r.End() != opts.Cash {
		t.Error("candle kurang harus tanpa trade")
	}
}

func TestCombineAndDrawdown(t *testing.T) {
	at := func(s int64, e float64) Point { return Point{time.Unix(s, 0), e} }
	got := Combine([]Result{{Start: 100, Curve: []Point{at(1, 110), at(2, 90), at(3, 95)}}, {Start: 100, Curve: []Point{at(2, 100), at(3, 50)}}})
	want := []Point{at(1, 210), at(2, 190), at(3, 145)}
	if len(got) != 3 || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
		t.Errorf("%v", got)
	}
	if d := Drawdown(got); math.Abs(d-(1-145.0/210)*100) > 1e-9 {
		t.Errorf("drawdown %v", d)
	}
}
