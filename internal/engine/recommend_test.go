package engine

import (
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
	if got.Capital != 1_000_000 || got.Fits != 1 || got.MinCapital <= 0 || got.MinCapital >= 1_000_000 {
		t.Errorf("%+v", got)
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

func TestFit(t *testing.T) {
	needs := func() []float64 { return []float64{40, 25, 50} }
	for _, tc := range []struct {
		capital, fixed float64
		n              int
		all            float64
	}{{150, 0, 3, 150}, {149, 0, 2, 150}, {30, 0, 1, 150}, {24, 0, 0, 150}, {100, 45, 2, 0}, {30, 45, 1, 0}} {
		if n, all := fit(needs(), tc.capital, tc.fixed); n != tc.n || all != tc.all {
			t.Errorf("%+v: %d %v", tc, n, all)
		}
	}
}
