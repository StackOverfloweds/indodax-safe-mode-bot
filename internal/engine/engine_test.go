package engine

import (
	"context"
	"errors"
	"math"
	"path/filepath"
	"testing"
	"time"

	"safe-mode/internal/exchange"
	"safe-mode/internal/exchange/paper"
	"safe-mode/internal/risk"
	"safe-mode/internal/store"
	"safe-mode/internal/strategy"
)

const pair = "btc_idr"

var errNet = errors.New("koneksi putus")

type market struct {
	bid    float64
	tf     time.Duration
	now    *time.Time
	broken bool // hanya candle yang gagal
}

func (m *market) Ticker(context.Context, string) (exchange.Ticker, error) {
	return exchange.Ticker{Last: m.bid, Bid: m.bid, Ask: m.bid + 1, High: m.bid * 1.1, Low: m.bid * 0.9}, nil
}
func (m *market) Candles(context.Context, string, int, int) ([]exchange.Candle, error) {
	if m.broken {
		return nil, errNet
	}
	return []exchange.Candle{{Time: m.now.Truncate(m.tf).Add(-m.tf), Close: m.bid}}, nil
}
func (m *market) Rules(context.Context, string) (exchange.Rules, error) {
	return exchange.Rules{Pair: pair, PriceTick: 1, QtyStep: 1e-8, MinNotional: 10000, MinQty: 1e-6,
		MakerFee: 0.001, TakerFee: 0.002, Tradable: true}, nil
}

// faulty menyisipkan gangguan di depan bursa simulasi.
type faulty struct {
	*paper.Exchange
	down      bool   // semua panggilan privat gagal
	placeLost bool   // order tidak sampai, jawaban juga tidak
	replyLost bool   // order masuk, tetapi jawabannya hilang
	lookup    error  // jawaban paksa untuk OrderByClientID
	reject    error  // penolakan paksa untuk Place
	hide      string // "nol": saldo btc 0, "hilang": btc tidak ada di jawaban
	sells     int    // market sell yang benar-benar diterima
}

func (f *faulty) Balances(ctx context.Context) (map[string]exchange.Balance, error) {
	if f.down {
		return nil, errNet
	}
	b, err := f.Exchange.Balances(ctx)
	switch f.hide {
	case "nol":
		b["btc"] = exchange.Balance{}
	case "hilang":
		delete(b, "btc")
	}
	return b, err
}
func (f *faulty) OrderByClientID(ctx context.Context, p, id string) (exchange.Order, error) {
	if f.down {
		return exchange.Order{}, errNet
	}
	if f.lookup != nil {
		return exchange.Order{}, f.lookup
	}
	return f.Exchange.OrderByClientID(ctx, p, id)
}
func (f *faulty) Cancel(ctx context.Context, p, id string) error {
	if f.down {
		return errNet
	}
	return f.Exchange.Cancel(ctx, p, id)
}
func (f *faulty) Place(ctx context.Context, q exchange.OrderRequest) (string, error) {
	if f.down || f.placeLost {
		return "", errNet
	}
	if f.reject != nil {
		return "", f.reject
	}
	id, err := f.Exchange.Place(ctx, q)
	if err == nil && q.Side == exchange.Sell {
		f.sells++
	}
	if f.replyLost {
		return "", errNet
	}
	return id, err
}

type rig struct {
	t      *testing.T
	dir    string
	now    time.Time
	mkt    *market
	ex     *faulty
	e      *Engine
	action strategy.Action
}

func newRig(t *testing.T) *rig {
	r := &rig{t: t, dir: t.TempDir(), now: time.Date(2026, 12, 28, 3, 0, 0, 0, time.UTC), action: strategy.StrongBuy}
	r.mkt = &market{bid: 1_000_000, tf: 15 * time.Minute, now: &r.now}
	r.restart()
	return r
}

// restart membangun ulang semuanya dari disk, seperti proses yang baru dijalankan.
func (r *rig) restart() {
	r.t.Helper()
	px, err := paper.New(r.mkt, filepath.Join(r.dir, "paper.json"), 1_000_000)
	if err != nil {
		r.t.Fatal(err)
	}
	db, st, err := store.Open(r.dir, "paper")
	if err != nil {
		r.t.Fatal(err)
	}
	r.ex = &faulty{Exchange: px}
	r.e, err = New(Config{Mode: "paper", Pairs: []string{pair}, Timeframe: 15, Interval: time.Second,
		Policy: risk.Policy{TakeProfitPct: 7, StopLossPct: 4, MaxDailyLossPct: 5, MaxPositionPct: 100, MinModal: 20000,
			SplitA: 60, SplitB: 40, BuyCooldown: 2 * time.Minute, SellCooldown: 2 * time.Minute, EntryTTL: 15 * time.Minute}}, r.ex, db, st, nil)
	if err != nil {
		r.t.Fatal(err)
	}
	r.e.now = func() time.Time { return r.now }
	r.e.evaluate = func([]exchange.Candle) strategy.Signal {
		return strategy.Signal{Ready: true, Action: r.action}
	}
}

// step memajukan waktu, mengatur harga, dan memaksa sinyal dihitung ulang.
func (r *rig) step(bid float64) {
	r.now = r.now.Add(5 * time.Second)
	r.mkt.bid = bid
	r.e.mem[pair].candles = nil
	r.e.Step(context.Background())
}

func (r *rig) status() PairStatus { return r.e.Status().Pairs[0] }

func (r *rig) wantPosition(want bool) {
	r.t.Helper()
	if got := r.status().Position != nil; got != want {
		r.t.Fatalf("posisi ada=%v, mau %v; error: %s", got, want, r.status().Error)
	}
}

// buy membuka posisi penuh (kedua limit terisi, rata-rata sekitar 998.200).
func (r *rig) buy() {
	r.t.Helper()
	r.step(1_000_000)
	if n := len(r.status().Entries); n != 2 {
		r.t.Fatalf("mau 2 limit buy, dapat %d (%s)", n, r.status().Error)
	}
	r.action = strategy.Wait
	r.step(990_000)
	r.wantPosition(true)
	if len(r.status().Entries) != 0 {
		r.t.Fatal("order terisi masih tercatat terbuka")
	}
}

func (r *rig) wantTrade(why risk.Reason) store.Trade {
	r.t.Helper()
	ts := r.e.Trades()
	if len(ts) != 1 || ts[0].Reason != why {
		r.t.Fatalf("trade: %+v, mau satu %s", ts, why)
	}
	if r.ex.sells > 1 {
		r.t.Fatalf("terjual %d kali", r.ex.sells)
	}
	return ts[0]
}

func TestTakeProfitCycle(t *testing.T) {
	r := newRig(t)
	r.buy()
	r.step(1_060_000)
	r.wantPosition(true)
	r.step(1_070_000)
	r.wantPosition(false)
	tr := r.wantTrade(risk.TakeProfit)
	bal, _ := r.ex.Balances(context.Background())
	if diff := bal["idr"].Total() - 1_000_000 - tr.PnL; math.Abs(diff) > 5 {
		t.Errorf("PnL tercatat %.2f berbeda %.2f dari saldo", tr.PnL, diff)
	}
	if tr.PnL <= 0 || math.Abs(r.e.st.Day.Realized-tr.PnL) > 1e-9 {
		t.Errorf("PnL %v, hari ini %v", tr.PnL, r.e.st.Day.Realized)
	}
}

func TestStopLossOnlyAtLimit(t *testing.T) {
	r := newRig(t)
	r.buy()
	r.step(965_000) // sekitar -3,3%
	r.wantPosition(true)
	r.step(958_000) // sekitar -4,03%
	r.wantPosition(false)
	r.wantTrade(risk.StopLoss)
}

func TestAPIFailureKeepsPosition(t *testing.T) {
	r := newRig(t)
	r.buy()
	before := *r.status().Position
	r.ex.down = true
	for range 5 {
		r.step(990_000)
	}
	r.wantPosition(true)
	if r.status().Error == "" {
		t.Error("kegagalan harus terlihat di status")
	}
	r.ex.down = false
	r.step(990_000)
	if after := *r.status().Position; after != before {
		t.Errorf("posisi berubah: %+v -> %+v", before, after)
	}
	if r.status().Error != "" {
		t.Errorf("error tidak hilang: %s", r.status().Error)
	}
}

func TestStopLossWorksWithoutCandles(t *testing.T) {
	r := newRig(t)
	r.buy()
	r.mkt.broken = true
	r.step(950_000)
	r.wantPosition(false)
	r.wantTrade(risk.StopLoss)
}

func TestSellReplyLost(t *testing.T) {
	r := newRig(t)
	r.buy()
	r.ex.replyLost = true
	r.step(950_000)
	r.ex.replyLost = false
	r.step(950_000)
	r.wantPosition(false)
	r.wantTrade(risk.StopLoss)
}

func TestSellNeverArrived(t *testing.T) {
	r := newRig(t)
	r.buy()
	r.ex.placeLost = true
	r.step(950_000)
	r.wantPosition(true)
	r.ex.placeLost = false
	r.step(950_000)
	r.wantPosition(false)
	r.wantTrade(risk.StopLoss)
}

func TestRestartDuringSell(t *testing.T) {
	r := newRig(t)
	r.buy()
	r.ex.replyLost = true
	r.step(950_000)
	r.restart()
	r.action = strategy.Wait
	r.step(950_000)
	r.wantPosition(false)
	r.wantTrade(risk.StopLoss)
	if r.ex.sells != 0 {
		t.Error("order jual dikirim ulang setelah restart")
	}
}

func TestBuyReplyLostIsNotDuplicated(t *testing.T) {
	r := newRig(t)
	r.ex.replyLost = true
	r.step(1_000_000)
	r.ex.replyLost = false
	r.restart()
	r.step(1_000_000)
	open, _ := r.ex.OpenOrders(context.Background(), pair)
	if len(open) != 2 || len(r.status().Entries) != 2 {
		t.Errorf("order di bursa %d, tercatat %d, mau 2", len(open), len(r.status().Entries))
	}
}

func TestBuyNeverArrivedIsDropped(t *testing.T) {
	r := newRig(t)
	r.ex.placeLost = true
	r.step(1_000_000)
	r.ex.placeLost = false
	r.action = strategy.Wait
	for range maxMisses {
		r.step(1_000_000)
	}
	if n := len(r.status().Entries); n != 0 {
		t.Errorf("%d order hantu tersisa", n)
	}
}

func TestPartialFillThenExit(t *testing.T) {
	r := newRig(t)
	r.step(1_000_000)
	r.action = strategy.Wait
	r.step(998_000) // hanya limit A (999.000) yang terisi
	if s := r.status(); s.Position == nil || len(s.Entries) != 1 {
		t.Fatalf("%+v", s)
	}
	r.action = strategy.StrongSell
	r.step(998_000)
	r.wantPosition(false)
	r.wantTrade(risk.SmartExit)
	if bal, _ := r.ex.Balances(context.Background()); bal["idr"].Held > 1e-6 || len(r.status().Entries) != 0 {
		t.Errorf("limit B masih terbuka: %+v", bal["idr"])
	}
}

func TestUserCoinsAreNeverTouched(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	// Pengguna sudah punya koin sendiri sebelum bot membeli.
	if _, err := r.ex.Exchange.Place(ctx, exchange.OrderRequest{ClientID: "manual", Pair: pair, Side: exchange.Buy, Type: exchange.Limit, Price: 1_100_000, Qty: 0.2}); err != nil {
		t.Fatal(err)
	}
	bal, _ := r.ex.Balances(ctx)
	own := bal["btc"].Free
	r.action = strategy.StrongSell
	r.step(1_000_000)
	r.wantPosition(false)
	r.action = strategy.StrongBuy
	r.buy()
	r.step(950_000)
	r.wantPosition(false)
	bal, _ = r.ex.Balances(ctx)
	if left := bal["btc"].Free; left < own-1e-9 || left > own+1e-6 {
		t.Errorf("koin pengguna %.8f menjadi %.8f", own, left)
	}
}

func TestEntryExpiresAndCooldown(t *testing.T) {
	r := newRig(t)
	r.step(1_000_000)
	r.now = r.now.Add(15 * time.Minute)
	r.action = strategy.Wait
	r.step(1_000_000)
	r.step(1_000_000)
	if len(r.status().Entries) != 0 {
		t.Fatal("order kedaluwarsa tidak dibatalkan")
	}

	r = newRig(t)
	r.buy()
	r.step(958_000)
	r.action = strategy.StrongBuy
	r.step(958_000)
	if len(r.status().Entries) != 0 {
		t.Error("membeli saat cooldown")
	}
	r.now = r.now.Add(2 * time.Minute)
	r.step(958_000)
	if len(r.status().Entries) != 2 {
		t.Errorf("harus membeli lagi setelah cooldown: %s", r.status().Error)
	}
}

func TestPauseBlocksEntryButNotStopLoss(t *testing.T) {
	r := newRig(t)
	if err := r.e.SetPaused(true); err != nil {
		t.Fatal(err)
	}
	r.step(1_000_000)
	if len(r.status().Entries) != 0 {
		t.Fatal("membeli saat dijeda")
	}
	r.e.SetPaused(false)
	r.buy()
	r.e.SetPaused(true)
	r.restart()
	if !r.e.Status().Paused {
		t.Error("jeda hilang setelah restart")
	}
	r.action = strategy.Wait
	r.step(950_000)
	r.wantPosition(false)
}

func TestDailyLossStopsEntries(t *testing.T) {
	r := newRig(t)
	r.buy()
	r.step(930_000) // rugi sekitar 7% dari modal
	r.wantPosition(false)
	r.action = strategy.StrongBuy
	r.now = r.now.Add(time.Hour)
	r.step(930_000)
	if !r.e.Status().Halted || len(r.status().Entries) != 0 {
		t.Error("harus berhenti membeli setelah batas rugi harian")
	}
	r.now = r.now.Add(24 * time.Hour)
	r.step(930_000)
	if r.e.Status().Halted || len(r.status().Entries) != 2 {
		t.Error("harus kembali normal keesokan harinya")
	}
}

func TestPriceSpikeNeedsConfirmation(t *testing.T) {
	r := newRig(t)
	r.buy()
	r.step(500_000)
	r.wantPosition(true)
	r.step(500_000)
	r.wantPosition(false)
	r.wantTrade(risk.StopLoss)
}

func TestShutdownCancelsEntries(t *testing.T) {
	r := newRig(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { r.e.Run(ctx); close(done) }()
	deadline := time.Now().Add(5 * time.Second)
	for len(r.status().Entries) != 2 {
		if time.Now().After(deadline) {
			t.Fatal("order beli tidak pernah dipasang")
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done
	if open, _ := r.ex.OpenOrders(context.Background(), pair); len(open) != 0 {
		t.Errorf("%d order beli tertinggal", len(open))
	}
}

func TestRemovedPairWithPositionIsRefused(t *testing.T) {
	r := newRig(t)
	r.buy()
	db, st, err := store.Open(r.dir, "paper")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := New(Config{Pairs: []string{"eth_idr"}}, r.ex, db, st, nil); err == nil {
		t.Error("posisi btc_idr akan terlupakan")
	}
}

func TestPriceFormat(t *testing.T) {
	for v, want := range map[float64]string{895004000: "895.004.000", -1234: "-1.234", 999: "999,00", 12.5: "12,50", 0.0012: "0,001200"} {
		if got := price(v); got != want {
			t.Errorf("price(%v) = %q, mau %q", v, got, want)
		}
	}
}

func TestAmbiguousLookupNeverDropsEntry(t *testing.T) {
	r := newRig(t)
	r.ex.replyLost = true
	r.step(1_000_000)
	r.ex.replyLost = false
	for _, msg := range []string{"Invalid credentials", "too many requests", "kalimat tak dikenal"} {
		r.ex.lookup = &exchange.APIError{Message: msg}
		for range maxMisses + 2 {
			r.step(1_000_000)
		}
	}
	// Bursa bilang tidak ada, tetapi ordernya terlihat di daftar order terbuka.
	r.ex.lookup = &exchange.APIError{Message: "Order not found"}
	for range maxMisses + 2 {
		r.step(1_000_000)
	}
	if n := len(r.status().Entries); n != 2 {
		t.Errorf("tersisa %d order tercatat, mau 2", n)
	}
}

func TestSellResentDespiteUnknownRejection(t *testing.T) {
	r := newRig(t)
	r.buy()
	r.ex.placeLost = true
	r.step(950_000)
	r.ex.placeLost = false
	r.ex.lookup = &exchange.APIError{Message: "kalimat tak dikenal"}
	r.step(950_000)
	r.step(950_000)
	if r.ex.sells != 1 {
		t.Errorf("market sell diterima %d kali, mau 1", r.ex.sells)
	}
	r.ex.lookup = nil
	r.step(950_000)
	r.wantPosition(false)
	r.wantTrade(risk.StopLoss)
}

func TestMissingCoinNeedsConfirmation(t *testing.T) {
	r := newRig(t)
	r.buy()
	r.ex.hide = "hilang"
	for range maxMissing + 2 {
		r.step(950_000)
	}
	r.wantPosition(true)
	r.ex.hide = "nol"
	r.step(950_000)
	r.wantPosition(true)
	r.step(950_000)
	r.step(950_000)
	r.wantPosition(false)
	if len(r.e.Trades()) != 0 || r.ex.sells != 0 {
		t.Error("tidak boleh ada penjualan yang dicatat")
	}
}

func TestHaltCancelsPendingEntries(t *testing.T) {
	r := newRig(t)
	r.step(1_000_000)
	r.e.st.Day.Realized = -r.e.st.Day.StartEquity // rugi dari pair lain
	r.step(1_000_000)
	if open, _ := r.ex.OpenOrders(context.Background(), pair); len(open) != 0 {
		t.Errorf("%d limit buy masih terbuka setelah batas rugi tercapai", len(open))
	}
}

// Order jual terisi, tetapi jawabannya hilang dan bursa sempat melaporkan "tidak ada".
// Pengiriman ulang ditolak karena koin sudah terjual; order tidak boleh dilupakan.
func TestLateSellReportIsNotForgotten(t *testing.T) {
	r := newRig(t)
	r.buy()
	r.ex.replyLost = true
	r.step(950_000)
	r.ex.replyLost = false
	id := r.e.st.Pairs[pair].Exit.ClientID
	r.ex.lookup = &exchange.APIError{Message: "Order not found"}
	r.ex.reject = &exchange.APIError{Message: "Insufficient balance."}
	for range maxMisses - 1 {
		r.step(950_000)
	}
	if x := r.e.st.Pairs[pair].Exit; x == nil || x.ClientID != id {
		t.Fatalf("order jual dilupakan: %+v", x)
	}
	r.ex.lookup, r.ex.reject = nil, nil
	r.step(950_000)
	r.wantPosition(false)
	r.wantTrade(risk.StopLoss)
}

// Bila order pertama memang tidak pernah masuk, stop loss tidak boleh macet.
func TestRejectedResendEventuallyRetries(t *testing.T) {
	r := newRig(t)
	r.buy()
	r.ex.placeLost = true
	r.step(950_000)
	r.ex.placeLost = false
	r.ex.reject = &exchange.APIError{Message: "Insufficient balance."}
	for range maxMisses {
		r.step(950_000)
	}
	r.ex.reject = nil
	r.step(950_000)
	r.wantPosition(false)
	r.wantTrade(risk.StopLoss)
}
