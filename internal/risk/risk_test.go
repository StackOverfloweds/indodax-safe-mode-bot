package risk

import (
	"testing"
	"time"

	"safe-mode/internal/exchange"
	"safe-mode/internal/strategy"
)

var policy = Policy{TakeProfitPct: 7, StopLossPct: 4, MaxDailyLossPct: 5, MaxPositionPct: 100, MinModal: 20000,
	SplitA: 60, SplitB: 40, BuyCooldown: 2 * time.Minute, SellCooldown: 5 * time.Minute, EntryTTL: 15 * time.Minute}

var btc = exchange.Rules{Pair: "btc_idr", PriceTick: 1000, QtyStep: 1e-8, MinNotional: 10000, MinQty: 1.1e-5, Tradable: true}

func TestExit(t *testing.T) {
	sell := strategy.Signal{Action: strategy.StrongSell}
	for name, tc := range map[string]struct {
		bid  float64
		sig  strategy.Signal
		want Reason
	}{
		"-0,8% belum SL":         {99.2, strategy.Signal{}, None},
		"tepat SL":               {96, strategy.Signal{}, StopLoss},
		"jauh di bawah SL":       {50, sell, StopLoss},
		"tepat TP":               {107, strategy.Signal{}, TakeProfit},
		"rugi dan strong sell":   {99, sell, SmartExit},
		"untung dan strong sell": {101, sell, None},
		"harga rusak":            {0, sell, None},
	} {
		if got := policy.Exit(100, tc.bid, tc.sig); got != tc.want {
			t.Errorf("%s: %q, mau %q", name, got, tc.want)
		}
	}
}

func TestPlan(t *testing.T) {
	const bid = 895004000
	total := func(ls []Leg) (sum float64) {
		for i, l := range ls {
			q := exchange.OrderRequest{ClientID: "x", Pair: "btc_idr", Side: exchange.Buy, Type: exchange.Limit, Price: l.Price, Qty: l.Qty}
			if err := btc.Validate(q); err != nil {
				t.Errorf("leg %d ditolak bursa: %v", i, err)
			}
			if l.Price >= bid {
				t.Errorf("leg %d di atas bid", i)
			}
			sum += l.Price * l.Qty
		}
		return sum
	}
	for name, tc := range map[string]struct {
		free, modal, pct float64
		legs             int
		budget           float64
	}{
		"split":                  {1_000_000, 0, 100, 2, 1_000_000},
		"modal tetap":            {1_000_000, 200_000, 100, 2, 200_000},
		"modal di atas saldo":    {100_000, 200_000, 100, 2, 100_000},
		"persen posisi":          {1_000_000, 0, 25, 2, 250_000},
		"B terlalu kecil":        {40_000, 0, 100, 1, 40_000},
		"di bawah modal minimum": {19_999, 0, 100, 0, 0},
	} {
		p := policy
		p.Modal, p.MaxPositionPct = tc.modal, tc.pct
		legs := p.Plan(tc.free, bid, btc)
		sum := total(legs)
		if len(legs) != tc.legs || sum > tc.budget || sum < tc.budget*0.999 {
			t.Errorf("%s: %d leg senilai %.0f, mau %d senilai %.0f", name, len(legs), sum, tc.legs, tc.budget)
		}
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
