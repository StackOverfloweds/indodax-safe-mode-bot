package risk

import (
	"testing"
	"time"

	"safe-mode/internal/exchange"
	"safe-mode/internal/strategy"
)

var policy = Policy{StopATR: 5, RiskPct: 4, MaxDailyLossPct: 5, MaxPositionPct: 100, MinModal: 20000,
	BuyCooldown: 2 * time.Minute, SellCooldown: 5 * time.Minute, EntryTTL: 15 * time.Minute}

var btc = exchange.Rules{Pair: "btc_idr", PriceTick: 1000, QtyStep: 1e-8, MinNotional: 10000, MinQty: 1.1e-5, Tradable: true}

func TestExit(t *testing.T) {
	sell := strategy.Signal{Ready: true, Action: strategy.Sell}
	withTP := policy
	withTP.TakeProfitPct = 7
	for name, tc := range map[string]struct {
		p    Policy
		bid  float64
		sig  strategy.Signal
		want Reason
	}{
		"di atas stop":        {policy, 90.1, strategy.Signal{}, None},
		"tepat stop":          {policy, 90, strategy.Signal{}, StopLoss},
		"stop didahulukan":    {policy, 50, sell, StopLoss},
		"tren berakhir, rugi": {policy, 99, sell, TrendExit},
		"tren berakhir, laba": {policy, 150, sell, TrendExit},
		"TP nonaktif":         {policy, 1000, strategy.Signal{}, None},
		"TP aktif":            {withTP, 107, strategy.Signal{}, TakeProfit},
		"sinyal jual basi":    {policy, 99, strategy.Signal{Action: strategy.Sell}, None},
		"harga rusak":         {policy, 0, sell, None},
	} {
		if got := tc.p.Exit(100, 90, tc.bid, tc.sig); got != tc.want {
			t.Errorf("%s: %q, mau %q", name, got, tc.want)
		}
	}
}

func TestPlan(t *testing.T) {
	tick := exchange.Ticker{Bid: 894_999_000, Ask: 895_000_000}
	// ATR 2% -> jarak stop 10% -> posisi 40% dari jatah agar rugi maksimal 4%.
	sig := strategy.Signal{Ready: true, Close: 895_000_000, ATR: 17_900_000}
	for name, tc := range map[string]struct {
		share, free, scale float64
		change             func(*Policy, *strategy.Signal)
		want               float64
	}{
		"risiko 4%":            {1_000_000, 1_000_000, 1, nil, 400_000},
		"saldo kurang":         {1_000_000, 150_000, 1, nil, 150_000},
		"diperkecil":           {1_000_000, 1_000_000, 0.5, nil, 200_000},
		"skala tidak membesar": {1_000_000, 1_000_000, 9, nil, 400_000},
		"modal tetap":          {1_000_000, 1_000_000, 1, func(p *Policy, _ *strategy.Signal) { p.Modal = 500_000 }, 200_000},
		"volatilitas rendah":   {1_000_000, 1_000_000, 1, func(_ *Policy, s *strategy.Signal) { s.ATR = 895_000 }, 1_000_000},
		"dinaikkan ke minimum": {40_000, 40_000, 1, nil, 20_000},
		"terlalu kecil":        {19_000, 19_000, 1, nil, 0},
		"terlalu bergejolak":   {1e9, 1e9, 1, func(_ *Policy, s *strategy.Signal) { s.ATR = 90_000_000 }, 0},
		"harga sudah lari":     {1e9, 1e9, 1, func(_ *Policy, s *strategy.Signal) { s.Close = 880_000_000 }, 0},
		"skala nol":            {1e9, 1e9, 0, nil, 0},
	} {
		p, s := policy, sig
		if tc.change != nil {
			tc.change(&p, &s)
		}
		o, why := p.Plan(tc.share, tc.free, tick, s, tc.scale, btc)
		got := o.Price * o.Qty
		if got > tc.want+1e-6 || got < tc.want*0.999 || (why == "") != (tc.want > 0) {
			t.Errorf("%s: Rp%.0f (%s), mau Rp%.0f", name, got, why, tc.want)
		}
		if tc.want == 0 {
			continue
		}
		q := exchange.OrderRequest{ClientID: "x", Pair: "btc_idr", Side: exchange.Buy, Type: exchange.Limit, Price: o.Price, Qty: o.Qty}
		if err := btc.Validate(q); err != nil {
			t.Errorf("%s: ditolak bursa: %v", name, err)
		}
		if loss := (tick.Ask - o.Stop) * o.Qty; tc.share >= 1_000_000 && p.Modal == 0 && loss > tc.share*0.041 {
			t.Errorf("%s: risiko Rp%.0f terlalu besar", name, loss)
		}
	}
	coarse := btc
	coarse.PriceTick = 50_000_000
	tick.Ask = 900_000_000
	sig.Close = 900_000_000
	if o, why := policy.Plan(1e6, 1e6, tick, sig, 1, coarse); why != "" || o.Price < tick.Ask {
		t.Errorf("order tidak akan terisi: %+v %s", o, why)
	}
}

func TestCooldown(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	if !policy.CooledDown(now, time.Time{}, time.Time{}) {
		t.Error("belum pernah trading harus boleh")
	}
	if policy.CooledDown(now, now.Add(-time.Minute), time.Time{}) || policy.CooledDown(now, time.Time{}, now.Add(-4*time.Minute)) {
		t.Error("cooldown tidak dipatuhi")
	}
}

func TestDailyLoss(t *testing.T) {
	noon := time.Date(2026, 12, 28, 5, 0, 0, 0, time.UTC) // 12.00 WIB
	d := Day{}.Roll(noon, 1000)
	d.Realized = -49
	if policy.Halted(d) {
		t.Error("belum mencapai batas")
	}
	d.Realized = -50
	if !policy.Halted(d) || !policy.Halted(d.Roll(noon.Add(11*time.Hour), 950)) {
		t.Error("harus berhenti sampai hari berganti")
	}
	if next := d.Roll(noon.Add(12*time.Hour), 950); policy.Halted(next) || next.StartEquity != 950 {
		t.Errorf("tengah malam WIB harus memulai hari baru: %+v", next)
	}
}

func TestSlots(t *testing.T) {
	p := Policy{MinModal: 50_000, MaxPositions: 10}
	for equity, want := range map[float64]int{0: 0, 49_999: 0, 50_000: 1, 99_999: 1, 260_000: 5, 1e9: 10} {
		if n := p.Slots(equity); n != want {
			t.Errorf("%.0f: %d, mau %d", equity, n, want)
		}
	}
	p.Modal = 200_000
	if n := p.Slots(500_000); n != 2 {
		t.Errorf("modal tetap: %d", n)
	}
}

// Saldo Rp50.000 harus benar-benar bisa membeli, dan tidak lebih dari saldonya.
func TestSmallCapital(t *testing.T) {
	p := policy
	p.MinModal, p.MaxPositions = 50_000, 10
	tick := exchange.Ticker{Bid: 894_999_000, Ask: 895_000_000}
	for atr, ok := range map[float64]bool{13_000_000: true, 26_000_000: true, 28_000_000: false} {
		o, why := p.Plan(50_000, 50_000, tick, strategy.Signal{Ready: true, Close: tick.Ask, ATR: atr}, 1, btc)
		if v := o.Price * o.Qty; (why == "") != ok || v > 50_000 || (ok && v < 49_900) {
			t.Errorf("ATR %.0f: Rp%.0f (%s)", atr, v, why)
		}
	}
	if _, why := p.Plan(50_000, 49_000, tick, strategy.Signal{Ready: true, Close: tick.Ask, ATR: 13_000_000}, 1, btc); why == "" {
		t.Error("membeli di bawah nilai minimum")
	}
}

func TestGuardRestsThenRecovers(t *testing.T) {
	p := policy
	p.MaxLossStreak, p.LossPause = 3, 48*time.Hour
	now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	var g Guard
	for _, pnl := range []float64{-1, -1, 5, -1, -1} { // untung memutus rugi beruntun
		g = p.Record(g, pnl, 1000, true, now)
	}
	g = p.Record(g, -1, 1000, false, now) // penjualan sebagian belum dihitung satu rugi
	if p.Resting(g, now) || g.Losses != 2 {
		t.Fatalf("belum waktunya jeda: %+v", g)
	}
	g = p.Record(g, -1, 1000, true, now)
	if !p.Resting(g, now.Add(47*time.Hour)) || p.Resting(g, now.Add(48*time.Hour)) {
		t.Fatalf("jeda harus tepat 48 jam: %+v", g)
	}
	if again := p.Record(g, -500, 1000, true, now.Add(time.Hour)); again != g {
		t.Errorf("rugi selama jeda tidak boleh memperpanjang jeda: %+v", again)
	}
	later := now.Add(49 * time.Hour)
	if g = p.Record(g, -1, 1000, true, later); g.Losses != 1 || p.Resting(g, later) {
		t.Errorf("setelah jeda harus mulai dari nol: %+v", g)
	}
	if policy.Resting(Guard{Until: later.Add(time.Hour)}, later) {
		t.Error("mematikan batas harus mengakhiri jeda")
	}
}

func TestGuardDrawdownFromPeak(t *testing.T) {
	p := policy
	p.MaxDrawdownPct, p.LossPause = 10, time.Hour
	now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	g := p.Record(Guard{}, 200, 1000, true, now)
	if g = p.Record(g, -99, 1000, true, now); p.Resting(g, now) {
		t.Fatal("turun 9,9% belum mencapai batas")
	}
	if g = p.Record(g, -1, 1000, true, now); !p.Resting(g, now) {
		t.Fatal("turun 10% dari puncak harus dijeda, walau totalnya masih untung")
	}
}

func TestWide(t *testing.T) {
	p := policy
	tick := exchange.Ticker{Bid: 100, Ask: 101.5}
	if p.Wide(tick) {
		t.Error("nonaktif secara bawaan")
	}
	p.MaxSpreadPct = 1
	if !p.Wide(tick) || p.Wide(exchange.Ticker{Bid: 100, Ask: 100.9}) || !p.Wide(exchange.Ticker{Ask: 100}) {
		t.Error("batas selisih harga salah")
	}
}
