package engine

import (
	"context"
	"math"
	"testing"
	"time"

	"safe-mode/internal/account"
	"safe-mode/internal/strategy"
)

func wallet(idr, btc float64) account.Snapshot {
	return account.Snapshot{State: account.OK, UpdatedAt: time.Unix(1, 0),
		Assets: []account.Asset{{Asset: "idr", Free: idr, Price: 1}, {Asset: "btc", Free: btc}}}
}

// Saran harus sama dengan yang benar-benar dibeli bot untuk modal yang sama.
func TestRecommendMatchesEngine(t *testing.T) {
	r := newRig(t)
	r.step(1_000_000)
	pos := r.status().Position
	if pos == nil {
		t.Fatal("bot tidak membeli")
	}
	got := r.e.Recommend(wallet(1_000_000, 0))
	it := got.Items[0]
	if it.Action != "buy" || math.Abs(it.Amount-pos.Cost)/pos.Cost > 0.005 || math.Abs(it.Stop-pos.StopLoss) > 1 {
		t.Errorf("saran %+v, posisi %+v", it, pos)
	}
	if it.Loss <= it.Amount*(1-it.Stop/1_000_000)*0.99 || it.Loss >= it.Amount {
		t.Errorf("rugi %.0f tidak wajar", it.Loss)
	}
	if got.Capital != 1_000_000 || got.Fits != 1 || got.MinCapital != 20_000 {
		t.Errorf("%+v", got)
	}
}

// Pembagian mengikuti nominal, dan totalnya tidak pernah melebihi nominal itu.
func TestRecommendSplitsAmount(t *testing.T) {
	r := newRig(t)
	r.e.cfg.Pairs = []string{pair, "eth_idr", "xrp_idr"}
	r.e.cfg.Policy.MaxPositions, r.e.cfg.Policy.MinModal = 3, 50_000
	r.e.Step(context.Background())
	for idr, want := range map[float64]int{40_000: 0, 50_000: 1, 120_000: 2, 900_000: 3} {
		buys, total := 0, 0.0
		for _, it := range r.e.Recommend(wallet(idr, 0)).Items {
			if it.Action == "buy" {
				buys++
				total += it.Amount
			}
		}
		if buys != want || total > idr {
			t.Errorf("Rp%.0f: %d koin senilai %.0f, mau %d koin", idr, buys, total, want)
		}
	}
}

func TestRecommendActions(t *testing.T) {
	r := newRig(t)
	for name, tc := range map[string]struct {
		signal   strategy.Action
		idr, btc float64
		want     string
		amount   bool
	}{
		"tunggu":           {strategy.Wait, 1_000_000, 0, "wait", true},
		"turun, tak punya": {strategy.Sell, 1_000_000, 0, "wait", true},
		"turun, punya":     {strategy.Sell, 0, 1, "sell", true},
		"punya":            {strategy.Wait, 1_000_000, 1, "hold", false},
		"beli, sudah ada":  {strategy.Buy, 1_000_000, 1, "hold", false},
		"debu diabaikan":   {strategy.Buy, 1_000_000, 1e-6, "buy", true},
		"modal kecil":      {strategy.Buy, 10_000, 0, "wait", false},
		"tanpa rupiah":     {strategy.Buy, 0, 0, "wait", false},
	} {
		r.action = tc.signal
		r.step(1_000_000)
		got := r.e.Recommend(wallet(tc.idr, tc.btc))
		if it := got.Items[0]; it.Action != tc.want || (it.Amount > 0) != tc.amount || it.Reason == "" {
			t.Errorf("%s: %+v", name, it)
		}
	}
	if got := r.e.Recommend(account.Fixed(account.Off).Snapshot()); got.Items == nil || len(got.Items) != 0 || got.State != account.Off {
		t.Errorf("tanpa saldo: %+v", got)
	}
	r.ex.down = true
	r.e.mem[pair].lastError = "putus"
	r.e.refreshSnapshot()
	if it := r.e.Recommend(wallet(1_000_000, 0)).Items[0]; it.Action != "wait" || it.Amount != 0 {
		t.Errorf("data basi dipakai: %+v", it)
	}
}
