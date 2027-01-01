package engine

import (
	"context"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"safe-mode/internal/advisor"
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
	at     time.Time // waktu harga; nol = tidak dilaporkan
	broken bool      // hanya candle yang gagal
	calls  int       // jumlah permintaan candle
}

func (m *market) Ticker(context.Context, string) (exchange.Ticker, error) {
	return exchange.Ticker{Time: m.at, Last: m.bid, Bid: m.bid, Ask: m.bid + 1, High: m.bid * 1.1, Low: m.bid * 0.9}, nil
}
func (m *market) Candles(context.Context, string, int, int) ([]exchange.Candle, error) {
	m.calls++
	if m.broken {
		return nil, errNet
	}
	var cs []exchange.Candle
	for i := 4; i >= 1; i-- {
		cs = append(cs, exchange.Candle{Time: m.now.Truncate(m.tf).Add(-m.tf * time.Duration(i)), Close: m.bid})
	}
	return cs, nil
}
func (m *market) Rules(_ context.Context, name string) (exchange.Rules, error) {
	return exchange.Rules{Pair: name, PriceTick: 1, QtyStep: 1e-8, MinNotional: 10000, MinQty: 1e-6,
		MakerFee: 0.001, TakerFee: 0.002, SellTax: 0.0021, Tradable: true}, nil
}

// faulty menyisipkan gangguan di depan bursa simulasi.
type faulty struct {
	*paper.Exchange
	down      bool    // semua panggilan privat gagal
	placeLost bool    // order tidak sampai, jawaban juga tidak
	replyLost bool    // order masuk, tetapi jawabannya hilang
	lookup    error   // jawaban paksa untuk OrderByClientID
	reject    error   // penolakan paksa untuk Place
	hide      string  // "nol": saldo btc 0, "hilang": btc tidak ada di jawaban
	rest      bool    // order beli mengantre jauh di bawah harga, tidak langsung terisi
	partial   bool    // order beli hanya terisi separuh, sisanya mengantre
	halfID    string  // order separuh yang masih terbuka
	halfQty   float64 // jumlah penuh order separuh
	sells     int     // market sell yang benar-benar diterima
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
	o, err := f.Exchange.OrderByClientID(ctx, p, id)
	if err == nil && id == f.halfID {
		o.Qty, o.Status = f.halfQty, exchange.Open
	}
	return o, err
}
func (f *faulty) Cancel(ctx context.Context, p, id string) error {
	if f.down {
		return errNet
	}
	if id == f.halfID {
		f.halfID = ""
		return nil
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
	if q.Side == exchange.Buy && f.rest {
		q.Price = math.Floor(q.Price * 0.99)
	}
	if q.Side == exchange.Buy && f.partial {
		f.halfID, f.halfQty = q.ClientID, q.Qty
		q.Qty = math.Floor(q.Qty/2*1e8) / 1e8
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
	r := &rig{t: t, dir: t.TempDir(), now: time.Date(2026, 12, 28, 3, 0, 0, 0, time.UTC), action: strategy.Buy}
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
		Policy: risk.Policy{TakeProfitPct: 7, StopATR: 5, RiskPct: 4, MaxDailyLossPct: 5, MaxPositionPct: 100, MinModal: 20000, MaxPositions: 1,
			BuyCooldown: 2 * time.Minute, SellCooldown: 2 * time.Minute, EntryTTL: 15 * time.Minute}}, r.ex, db, st)
	if err != nil {
		r.t.Fatal(err)
	}
	r.e.now = func() time.Time { return r.now }
	// ATR 1% -> stop 5% di bawah harga beli, posisi 80% dari modal.
	r.e.evaluate = func(cs []exchange.Candle) strategy.Signal {
		c := cs[len(cs)-1]
		return strategy.Signal{Ready: true, Action: r.action, CandleTime: c.Time, Close: c.Close, ATR: c.Close / 100}
	}
}

// step memajukan waktu, mengatur harga, dan memaksa sinyal dihitung ulang.
func (r *rig) step(bid float64) {
	r.now = r.now.Add(5 * time.Second)
	r.mkt.bid = bid
	r.e.mem[pair].candles, r.e.mem[pair].nextFetch = nil, time.Time{}
	r.e.Step(context.Background())
}

func (r *rig) status() PairStatus { return r.e.Status().Pairs[0] }

func (r *rig) wantPosition(want bool) {
	r.t.Helper()
	if got := r.status().Position != nil; got != want {
		r.t.Fatalf("posisi ada=%v, mau %v; error: %s", got, want, r.status().Error)
	}
}

// nextCandle memajukan waktu ke candle berikutnya.
func (r *rig) nextCandle() { r.now = r.now.Add(r.mkt.tf) }

// buy membuka posisi di sekitar 1.000.000 dengan stop 950.000.
func (r *rig) buy() {
	r.t.Helper()
	r.step(1_000_000)
	r.wantPosition(true)
	if n := len(r.status().Entries); n != 0 {
		r.t.Fatalf("%d order terisi masih tercatat terbuka", n)
	}
	r.action = strategy.Wait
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
	r.step(1_071_000)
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
	r.step(951_000)
	r.wantPosition(true)
	r.step(949_000)
	r.wantPosition(false)
	r.wantTrade(risk.StopLoss)
}

func TestAPIFailureKeepsPosition(t *testing.T) {
	r := newRig(t)
	r.buy()
	before := *r.status().Position
	r.ex.down = true
	for range 5 {
		r.step(1_000_000)
	}
	r.wantPosition(true)
	if r.status().Error == "" {
		t.Error("kegagalan harus terlihat di status")
	}
	r.ex.down = false
	r.step(1_000_000)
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
	r.step(940_000)
	r.wantPosition(false)
	r.wantTrade(risk.StopLoss)
}

func TestSellReplyLost(t *testing.T) {
	r := newRig(t)
	r.buy()
	r.ex.replyLost = true
	r.step(940_000)
	r.ex.replyLost = false
	r.step(940_000)
	r.wantPosition(false)
	r.wantTrade(risk.StopLoss)
}

func TestSellNeverArrived(t *testing.T) {
	r := newRig(t)
	r.buy()
	r.ex.placeLost = true
	r.step(940_000)
	r.wantPosition(true)
	r.ex.placeLost = false
	r.step(940_000)
	r.wantPosition(false)
	r.wantTrade(risk.StopLoss)
}

func TestRestartDuringSell(t *testing.T) {
	r := newRig(t)
	r.buy()
	r.ex.replyLost = true
	r.step(940_000)
	r.restart()
	r.action = strategy.Wait
	r.step(940_000)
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
	r.restart()
	r.step(1_000_000)
	r.step(1_000_000)
	bal, _ := r.ex.Balances(context.Background())
	pos := r.status().Position
	if pos == nil || math.Abs(bal["btc"].Free-pos.Qty) > 1e-6 || pos.Qty > 0.81 {
		t.Errorf("posisi %+v, wallet %+v", pos, bal["btc"])
	}
}

func TestBuyNeverArrivedIsDropped(t *testing.T) {
	r := newRig(t)
	r.ex.placeLost = true
	r.step(1_000_000)
	r.ex.placeLost = false
	r.action = strategy.Wait
	r.now = r.now.Add(buyLostAfter)
	for range maxMisses {
		r.step(1_000_000)
	}
	if n := len(r.status().Entries); n != 0 {
		t.Errorf("%d order hantu tersisa", n)
	}
}

func TestPartialFillThenExit(t *testing.T) {
	r := newRig(t)
	r.ex.partial = true
	r.step(1_000_000)
	if s := r.status(); s.Position == nil || len(s.Entries) != 1 || s.Position.StopLoss < 940_000 {
		t.Fatalf("%+v", s)
	}
	r.action = strategy.Sell
	r.step(998_000)
	r.wantPosition(false)
	r.wantTrade(risk.TrendExit)
	if r.ex.halfID != "" {
		t.Error("sisa order beli tidak dibatalkan")
	}
}

type fakeAdvisor struct {
	scale float64
	err   error
	calls int
}

func (f *fakeAdvisor) Advise(_ context.Context, cs []exchange.Candle) (advisor.Advice, error) {
	f.calls++
	return advisor.Advice{CandleTime: cs[len(cs)-1].Time, Scale: f.scale}, f.err
}

func TestAdviceScalesPosition(t *testing.T) {
	qty := func(sizing bool, a *fakeAdvisor) float64 {
		r := newRig(t)
		r.e.cfg.Advisor, r.e.cfg.Sizing = a, sizing
		r.buy()
		for range 3 {
			r.step(1_000_000)
		}
		if a.calls != 1 {
			t.Errorf("prediksi diminta %d kali untuk satu candle", a.calls)
		}
		return r.status().Position.Qty
	}
	full := qty(false, &fakeAdvisor{scale: 0.5})
	if half := qty(true, &fakeAdvisor{scale: 0.5}); math.Abs(half/full-0.5) > 0.01 {
		t.Errorf("ukuran %.4f dari %.4f", half, full)
	}
	if down := qty(true, &fakeAdvisor{err: errors.New("mati")}); down != full {
		t.Errorf("layanan mati mengubah ukuran: %.4f, mau %.4f", down, full)
	}
}

func TestStopLossWorksWithoutAdvisor(t *testing.T) {
	r := newRig(t)
	r.e.cfg.Advisor, r.e.cfg.Sizing = &fakeAdvisor{err: errors.New("mati")}, true
	r.buy()
	r.step(940_000)
	r.wantPosition(false)
	r.wantTrade(risk.StopLoss)
}

func TestOneEntryPerSignal(t *testing.T) {
	r := newRig(t)
	r.buy()
	r.step(949_000)
	r.wantPosition(false)
	r.action = strategy.Buy
	r.now = r.now.Add(3 * time.Minute) // cooldown lewat, candle masih sama
	r.step(949_000)
	r.wantPosition(false)
	r.nextCandle()
	r.step(949_000)
	r.wantPosition(true)
}

// Sinyal jual muncul saat bot mati, lalu harga kembali tenang sebelum bot hidup.
func TestMissedSellSignalIsHonored(t *testing.T) {
	r := newRig(t)
	r.buy()
	r.restart()
	r.now = r.now.Add(3 * r.mkt.tf)
	sellAt := r.now.Truncate(r.mkt.tf).Add(-2 * r.mkt.tf)
	r.e.evaluate = func(cs []exchange.Candle) strategy.Signal {
		c := cs[len(cs)-1]
		s := strategy.Signal{Ready: true, Action: strategy.Wait, CandleTime: c.Time, Close: c.Close, ATR: 1}
		if c.Time.Equal(sellAt) {
			s.Action = strategy.Sell
		}
		return s
	}
	r.e.Step(context.Background())
	r.wantPosition(false)
	r.wantTrade(risk.TrendExit)
}

func TestCandleRequestsAreSparse(t *testing.T) {
	r := newRig(t)
	r.action = strategy.Wait
	for range 50 {
		r.now = r.now.Add(5 * time.Second)
		r.e.Step(context.Background())
	}
	if r.mkt.calls != 1 {
		t.Errorf("candle diminta %d kali dalam satu candle", r.mkt.calls)
	}
	r.mkt.broken = true
	r.nextCandle()
	for range 12 { // satu menit gagal terus
		r.now = r.now.Add(5 * time.Second)
		r.e.Step(context.Background())
	}
	if n := r.mkt.calls - 1; n > 3 {
		t.Errorf("%d percobaan dalam satu menit", n)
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
	r.action = strategy.Sell
	r.step(1_000_000)
	r.wantPosition(false)
	r.action = strategy.Buy
	r.buy()
	r.step(940_000)
	r.wantPosition(false)
	bal, _ = r.ex.Balances(ctx)
	if left := bal["btc"].Free; left < own-1e-9 || left > own+1e-6 {
		t.Errorf("koin pengguna %.8f menjadi %.8f", own, left)
	}
}

func TestEntryExpiresAndCooldown(t *testing.T) {
	r := newRig(t)
	r.ex.rest = true
	r.step(1_000_000)
	if len(r.status().Entries) != 1 {
		t.Fatal("order seharusnya mengantre")
	}
	r.action = strategy.Wait
	r.now = r.now.Add(15 * time.Minute)
	r.step(1_000_000)
	r.step(1_000_000)
	if len(r.status().Entries) != 0 {
		t.Fatal("order kedaluwarsa tidak dibatalkan")
	}

	r = newRig(t)
	r.now = r.now.Add(r.mkt.tf - 20*time.Second) // sesaat sebelum candle berganti
	r.buy()
	r.step(945_000)
	r.wantPosition(false)
	r.now = r.now.Add(time.Minute) // candle baru, masih cooldown
	r.action = strategy.Buy
	r.step(945_000)
	r.wantPosition(false)
	if r.status().Note != "cooldown" {
		t.Errorf("catatan: %q", r.status().Note)
	}
	r.now = r.now.Add(2 * time.Minute)
	r.step(945_000)
	r.wantPosition(true)
}

func TestPauseBlocksEntryButNotStopLoss(t *testing.T) {
	r := newRig(t)
	if err := r.e.SetPaused(true); err != nil {
		t.Fatal(err)
	}
	r.step(1_000_000)
	r.wantPosition(false)
	r.e.SetPaused(false)
	r.buy()
	r.e.SetPaused(true)
	r.restart()
	if !r.e.Status().Paused {
		t.Error("jeda hilang setelah restart")
	}
	r.action = strategy.Wait
	r.step(940_000)
	r.wantPosition(false)
}

func TestDailyLossStopsEntries(t *testing.T) {
	r := newRig(t)
	r.buy()
	r.step(910_000) // rugi sekitar 7% dari modal
	r.wantPosition(false)
	r.action = strategy.Buy
	r.now = r.now.Add(time.Hour)
	r.step(910_000)
	if !r.e.Status().Halted || r.status().Position != nil {
		t.Error("harus berhenti membeli setelah batas rugi harian")
	}
	r.now = r.now.Add(24 * time.Hour)
	r.step(910_000)
	if r.e.Status().Halted || r.status().Position == nil {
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
	r.ex.rest = true
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { r.e.Run(ctx); close(done) }()
	deadline := time.Now().Add(5 * time.Second)
	for len(r.status().Entries) != 1 {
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

// Posisi di koin luar daftar tetap dijaga stop loss, lalu koinnya dilepas setelah terjual.
func TestHeldPairOutsideConfigIsGuarded(t *testing.T) {
	r := newRig(t)
	r.buy()
	db, st, err := store.Open(r.dir, "paper")
	if err != nil {
		t.Fatal(err)
	}
	cfg := r.e.cfg
	cfg.Pairs = []string{"eth_idr"}
	e, err := New(cfg, r.ex, db, st)
	if err != nil {
		t.Fatal(err)
	}
	e.now, e.evaluate = r.e.now, r.e.evaluate
	r.mkt.bid = 940_000
	e.Step(context.Background())
	if e.st.Pairs[pair].Position != nil || len(e.Trades()) != 1 {
		t.Fatalf("posisi tidak dijaga: %+v", e.st.Pairs[pair])
	}
	e.Step(context.Background())
	if ps := e.Status().Pairs; len(ps) != 1 || ps[0].Pair != "eth_idr" {
		t.Errorf("%+v", ps)
	}
	if _, ok := e.Candles(pair); ok {
		t.Error("grafik koin lama tertinggal")
	}
}

func TestCandidateIsBoughtAndSlotsLimited(t *testing.T) {
	r := newRig(t)
	cands := []string{pair}
	r.e.cfg.Pairs, r.e.cfg.Candidates = nil, func() []string { return cands }
	r.e.Step(context.Background())
	if r.e.st.Pairs[pair].Position == nil {
		t.Fatalf("kandidat tidak dibeli: %+v", r.e.Status().Pairs)
	}
	// Kandidat hilang, tetapi posisinya tetap dipantau; slot penuh menolak koin kedua.
	cands = []string{"eth_idr"}
	r.now = r.now.Add(5 * time.Second)
	r.e.Step(context.Background())
	ps := r.e.Status().Pairs
	if len(ps) != 2 || ps[0].Pair != pair || ps[0].Position == nil || !strings.Contains(ps[1].Note, "sudah memegang 1 koin") {
		t.Errorf("%+v", ps)
	}
}

func TestWatchNeverBuysButKeepsStopLoss(t *testing.T) {
	r := newRig(t)
	r.e.cfg.Watch = true
	r.step(1_000_000)
	if s := r.status(); s.Position != nil || s.Note != "mode pantau" || r.e.Open() != 0 {
		t.Errorf("%+v", s)
	}
	r.e.cfg.Watch = false
	r.step(1_000_000)
	r.wantPosition(true)
	if r.e.Open() != 1 {
		t.Error("posisi tidak terhitung")
	}
	r.e.cfg.Watch = true
	r.step(940_000)
	r.wantPosition(false)
	r.wantTrade(risk.StopLoss)
}

// Jatah yang terbatas dipakai koin dengan peluang tertinggi, dan saran untuk akun sama.
func TestOrderDecidesWhoGetsTheSlot(t *testing.T) {
	r := newRig(t)
	r.e.cfg.Pairs = []string{pair, "eth_idr"}
	r.e.cfg.Order = func(ps []string) []string {
		out := slices.Clone(ps)
		slices.Reverse(out)
		return out
	}
	r.e.Step(context.Background())
	ps := r.e.Status().Pairs
	if len(ps) != 2 || ps[0].Pair != pair || ps[0].Position != nil || ps[1].Position == nil {
		t.Errorf("%+v", ps)
	}
	items := r.e.Recommend(wallet(1_000_000, 0)).Items
	if len(items) != 2 || items[0].Pair != pair || items[0].Action != "wait" || items[1].Action != "buy" {
		t.Errorf("%+v", items)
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
	r.ex.replyLost, r.ex.rest = true, true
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
	if n := len(r.status().Entries); n != 1 {
		t.Errorf("tersisa %d order tercatat, mau 1", n)
	}
}

func TestSellResentDespiteUnknownRejection(t *testing.T) {
	r := newRig(t)
	r.buy()
	r.ex.placeLost = true
	r.step(940_000)
	r.ex.placeLost = false
	r.ex.lookup = &exchange.APIError{Message: "kalimat tak dikenal"}
	r.step(940_000)
	r.step(940_000)
	if r.ex.sells != 1 {
		t.Errorf("market sell diterima %d kali, mau 1", r.ex.sells)
	}
	r.ex.lookup = nil
	r.step(940_000)
	r.wantPosition(false)
	r.wantTrade(risk.StopLoss)
}

func TestMissingCoinNeedsConfirmation(t *testing.T) {
	r := newRig(t)
	r.buy()
	r.ex.hide = "hilang"
	for range maxMissing + 2 {
		r.step(940_000)
	}
	r.wantPosition(true)
	r.ex.hide = "nol"
	r.step(940_000)
	r.wantPosition(true)
	r.step(940_000)
	r.step(940_000)
	r.wantPosition(false)
	if len(r.e.Trades()) != 0 || r.ex.sells != 0 {
		t.Error("tidak boleh ada penjualan yang dicatat")
	}
}

func TestHaltCancelsPendingEntries(t *testing.T) {
	r := newRig(t)
	r.ex.rest = true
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
	r.step(940_000)
	r.ex.replyLost = false
	id := r.e.st.Pairs[pair].Exit.ClientID
	r.ex.lookup = &exchange.APIError{Message: "Order not found"}
	r.ex.reject = &exchange.APIError{Message: "Insufficient balance."}
	for range maxMisses - 1 {
		r.step(940_000)
	}
	if x := r.e.st.Pairs[pair].Exit; x == nil || x.ClientID != id {
		t.Fatalf("order jual dilupakan: %+v", x)
	}
	r.ex.lookup, r.ex.reject = nil, nil
	r.step(940_000)
	r.wantPosition(false)
	r.wantTrade(risk.StopLoss)
}

// Bila order pertama memang tidak pernah masuk, stop loss tidak boleh macet.
func TestRejectedResendEventuallyRetries(t *testing.T) {
	r := newRig(t)
	r.buy()
	r.ex.placeLost = true
	r.step(940_000)
	r.ex.placeLost = false
	r.ex.reject = &exchange.APIError{Message: "Insufficient balance."}
	r.now = r.now.Add(sellLostAfter)
	for range maxMisses {
		r.step(940_000)
	}
	r.ex.reject = nil
	r.step(940_000)
	r.wantPosition(false)
	r.wantTrade(risk.StopLoss)
}

func TestBlockedIPAlertsOnce(t *testing.T) {
	r := newRig(t)
	r.buy()
	var told []string
	r.e.cfg.Notify = func(kind, msg string, _ bool) { told = append(told, kind+" "+msg) }
	before := len(r.e.events)
	alerts := func() (out []Event) {
		for _, ev := range r.e.events[before:] {
			if ev.Kind != "scan" { // catatan rutin
				out = append(out, ev)
			}
		}
		return out
	}
	err := fmt.Errorf("ticker: %w", &exchange.BlockedError{Until: time.Now().Add(time.Hour)})
	for range 30 {
		r.e.report(pair, err)
	}
	if len(told) != len(alerts()) {
		t.Errorf("notifikasi %q, kejadian %v", told, alerts())
	}
	if len(alerts()) != 1 || r.status().Error == "" {
		t.Errorf("%d pemberitahuan: %v", len(alerts()), alerts())
	}
	r.step(1_000_000)
	r.wantPosition(true)
	if len(alerts()) != 2 {
		t.Errorf("akhir blokir tidak diberitahukan: %v", alerts())
	}
}

// Harga dari cache yang sama tidak boleh dihitung sebagai konfirmasi lonjakan.
func TestSpikeNeedsNewPrice(t *testing.T) {
	r := newRig(t)
	r.buy()
	r.mkt.at = time.Unix(100, 0)
	for range 3 {
		r.step(500_000)
	}
	r.wantPosition(true)
	r.mkt.at = time.Unix(110, 0)
	r.step(500_000)
	r.wantPosition(false)
}

func TestDashboardHistory(t *testing.T) {
	r := newRig(t)
	r.buy()
	kinds := map[string]bool{}
	for _, ev := range r.e.Events() {
		kinds[ev.Kind] = true
		if ev.Pair != pair || strings.HasPrefix(ev.Message, pair) {
			t.Errorf("%+v", ev)
		}
	}
	if !kinds["scan"] || !kinds["order"] || !kinds["buy"] {
		t.Errorf("kejadian: %v", kinds)
	}
	for range maxTicks + 5 {
		r.step(1_000_000)
	}
	ticks, ok := r.e.Ticks(pair)
	if !ok || len(ticks) != maxTicks || ticks[len(ticks)-1].Price != 1_000_000 {
		t.Errorf("%d tick", len(ticks))
	}
	if _, ok := r.e.Ticks("asing_idr"); ok {
		t.Error("pair asing diterima")
	}
	eq := r.e.Equity()
	if len(eq) < 2 || eq[1].Time-eq[0].Time < 300 {
		t.Fatalf("ekuitas: %v", eq)
	}
}

func TestTraceExplainsCycle(t *testing.T) {
	r := newRig(t)
	r.action = strategy.Wait
	r.step(1_000_000)
	stages := func(tr Trace) (out []string) {
		for _, s := range tr.Steps {
			out = append(out, s.Stage)
		}
		return
	}
	first := r.e.Trace(0)
	if got := strings.Join(stages(first), " "); got != "price candle decide balance cycle" {
		t.Errorf("menunggu: %s", got)
	}
	r.action = strategy.Buy
	r.step(1_000_000)
	next := r.e.Trace(first.Last)
	if got := strings.Join(stages(next), " "); !strings.Contains(got, "order order decide") || next.Steps[0].Seq != first.Last+1 {
		t.Errorf("membeli: %s", got)
	}
	r.action = strategy.Wait
	r.step(1_000_000)
	if got := strings.Join(stages(r.e.Trace(next.Last)), " "); !strings.Contains(got, "guard decide") {
		t.Errorf("menahan: %s", got)
	}
	if n := len(r.e.Trace(r.e.seq).Steps); n != 0 {
		t.Errorf("%d langkah lama terkirim ulang", n)
	}
	if len(r.e.Trace(r.e.seq+100).Steps) != len(r.e.steps) {
		t.Error("klien dari bot sebelum restart harus menerima semuanya")
	}
	for range maxTrace {
		r.e.trace("price", pair, "x")
	}
	if tr := r.e.Trace(1); len(tr.Steps) != maxTrace {
		t.Errorf("%d langkah", len(tr.Steps))
	}
}

func TestWalletFollowsOrders(t *testing.T) {
	r := newRig(t)
	check := func(when string, assets int) {
		t.Helper()
		s := r.e.Status()
		sum := 0.0
		for _, a := range s.Wallet {
			sum += (a.Free + a.Held) * a.Price
		}
		if len(s.Wallet) != assets || s.Wallet[0].Asset != "idr" || math.Abs(sum-s.Equity) > 1 || s.Equity > 1_000_000 || s.Equity < 900_000 {
			t.Errorf("%s: saldo %+v, ekuitas %.0f", when, s.Wallet, s.Equity)
		}
	}
	r.buy() // satu siklus: saldo harus sudah mencerminkan pembelian
	check("setelah beli", 2)
	if w := r.e.Status().Wallet[1]; w.Asset != "btc" || w.Bot != w.Free || w.Bot <= 0 {
		t.Errorf("%+v", w)
	}
	r.step(949_000)
	r.wantPosition(false)
	s := r.e.Status()
	if s.IDRFree < 900_000 || s.Slot <= 0 {
		t.Errorf("setelah jual: %+v", s)
	}
}

// Order yang jawabannya hilang dan lama belum terlihat tetap ditunggu, bukan dilupakan.
func TestInvisibleOrdersAreAwaited(t *testing.T) {
	r := newRig(t)
	missing := &exchange.APIError{Code: "-2013", Message: "Order not found or not yet available."}
	r.ex.replyLost, r.ex.lookup = true, missing
	r.step(1_000_000)
	r.ex.replyLost = false
	for range 20 {
		r.step(1_000_000)
	}
	if n := len(r.status().Entries); n != 1 {
		t.Fatalf("%d order beli tercatat, mau 1", n)
	}
	r.ex.lookup = nil
	r.step(1_000_000)
	r.wantPosition(true)

	r.ex.replyLost = true
	r.step(940_000)
	r.ex.replyLost, r.ex.lookup = false, missing
	r.ex.reject = &exchange.APIError{Message: "Insufficient balance."}
	for range 8 {
		r.step(940_000)
	}
	r.ex.lookup, r.ex.reject = nil, nil
	r.step(940_000)
	r.wantPosition(false)
	r.wantTrade(risk.StopLoss)
	if r.ex.sells != 1 {
		t.Errorf("terjual %d kali", r.ex.sells)
	}
}

func TestOnlyMoneyAtRiskIsUrgent(t *testing.T) {
	e := &Engine{now: time.Now, st: store.State{Pairs: map[string]*store.Pair{"btc_idr": {}}}}
	var got []bool
	e.cfg.Notify = func(_, _ string, urgent bool) { got = append(got, urgent) }
	e.say("warn", "", "tanpa posisi")
	e.st.Pairs["btc_idr"].Position = &store.Position{}
	e.say("warn", "", "memegang koin")
	e.say("sell", "", "transaksi biasa")
	if !slices.Equal(got, []bool{false, true, false}) {
		t.Errorf("%v", got)
	}
}

func TestLossStreakPausesBuyingAndSurvivesRestart(t *testing.T) {
	r := newRig(t)
	limit := func() {
		r.e.cfg.Policy.MaxDailyLossPct = 0
		r.e.cfg.Policy.MaxLossStreak, r.e.cfg.Policy.LossPause = 2, 48*time.Hour
	}
	limit()
	lose := func() {
		t.Helper()
		r.action = strategy.Buy
		r.nextCandle()
		r.step(1_000_000)
		r.wantPosition(true)
		r.action = strategy.Wait
		r.now = r.now.Add(time.Hour)
		r.step(945_000)
		r.wantPosition(false)
		r.now = r.now.Add(time.Hour)
	}
	lose()
	lose()
	r.restart()
	limit()
	r.action = strategy.Buy
	r.nextCandle()
	r.step(1_000_000)
	if r.wantPosition(false); r.status().Note != "jeda setelah rugi" {
		t.Errorf("catatan: %q", r.status().Note)
	}
	r.now = r.now.Add(48 * time.Hour)
	r.step(1_000_000)
	r.wantPosition(true)
}

func TestRestKeepsStopLossAndCancelsEntries(t *testing.T) {
	r := newRig(t)
	r.e.cfg.Policy.MaxLossStreak = 1
	r.buy()
	r.e.st.Guard.Until = r.now.Add(time.Hour)
	r.step(940_000)
	r.wantPosition(false)

	r = newRig(t)
	r.e.cfg.Policy.MaxLossStreak = 1
	r.ex.rest = true
	r.step(1_000_000)
	r.e.st.Guard.Until = r.now.Add(time.Hour)
	r.step(1_000_000)
	if open, _ := r.ex.OpenOrders(context.Background(), pair); len(open) != 0 {
		t.Errorf("%d limit buy masih terbuka selama jeda", len(open))
	}
}

func TestWideSpreadIsNotBought(t *testing.T) {
	r := newRig(t)
	r.e.cfg.Policy.MaxSpreadPct = 0.00001
	r.step(1_000_000)
	if r.wantPosition(false); r.status().Note != "selisih harga beli dan jual terlalu lebar" {
		t.Errorf("catatan: %q", r.status().Note)
	}
	r.e.cfg.Policy.MaxSpreadPct = 1
	r.step(1_000_000)
	r.wantPosition(true)
}
