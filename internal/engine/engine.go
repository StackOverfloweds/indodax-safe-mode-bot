// Package engine menjalankan siklus trading: baca pasar, cocokkan order, kelola posisi.
//
// Aturan utama: kegagalan membaca data tidak pernah mengubah posisi, dan niat order
// disimpan ke disk sebelum dikirim agar selalu bisa dicocokkan setelah gangguan.
package engine

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"safe-mode/internal/advisor"
	"safe-mode/internal/exchange"
	"safe-mode/internal/risk"
	"safe-mode/internal/store"
	"safe-mode/internal/strategy"
)

const (
	// maxMisses adalah jumlah jawaban "order tidak dikenal" sebelum order beli yang
	// tidak pernah dikonfirmasi dianggap tidak sampai ke bursa.
	maxMisses = 3
	// Bursa bisa menjawab "tidak ditemukan" untuk order yang sudah masuk tetapi belum
	// terlihat, jadi order juga harus cukup tua. Menunggu order beli tidak merugikan;
	// order jual lebih singkat karena menunda percobaan stop loss berikutnya.
	buyLostAfter  = 5 * time.Minute
	sellLostAfter = time.Minute
	// maxMissing adalah jumlah siklus koin harus tidak terlihat di wallet sebelum
	// posisi dianggap sudah dijual atau ditarik manual.
	maxMissing = 3
	// jumpPct: lonjakan harga di atas ini harus terlihat dua kali sebelum dipercaya.
	jumpPct = 10.0
	// alertAfter adalah jumlah siklus gagal berturut-turut sebelum pemberitahuan dikirim.
	alertAfter = 12
	// Prediksi tidak boleh menahan pengawasan stop loss: tunggu sebentar, lalu lewati semenit.
	adviseTimeout = 3 * time.Second
	adviseRetry   = time.Minute
	candleRetry   = 30 * time.Second
	// catchUp adalah candle tambahan (10 hari pada 4 jam) untuk menilai ulang masa bot mati.
	catchUp     = 60
	stepTimeout = 45 * time.Second
)

type Advisor interface {
	Advise(ctx context.Context, cs []exchange.Candle) (advisor.Advice, error)
}

type Config struct {
	Mode      string // paper atau live
	Watch     bool   // tidak pernah membeli; posisi yang ada tetap dijaga
	Pairs     []string
	Timeframe int
	Interval  time.Duration
	Policy    risk.Policy
	Advisor   Advisor // boleh nil
	Sizing    bool    // saran Advisor boleh mengecilkan posisi
	// Agent menilai koin di Pairs; boleh nil. AgentDecides: keputusannya dijalankan, di mode
	// live hanya bila agen sudah lulus syarat.
	Agent        Decider
	AgentDecides bool
	// AgentConsent: setiap pembelian butuh persetujuan agen, juga bila sinyalnya dari strategi tren.
	AgentConsent bool
	// Candidates menambah koin di luar Pairs yang sedang layak dibeli; boleh nil.
	Candidates func() []string
	// Order mengurutkan koin dari peluang tertinggi, agar jatah yang terbatas dipakai koin
	// terbaik lebih dulu; boleh nil. Harus aman dipanggil dari goroutine lain.
	Order func(pairs []string) []string
	// Notify menerima setiap kejadian penting; boleh nil. Tidak boleh menunggu. urgent: uang sedang
	// berisiko, jadi pengguna perlu tahu saat itu juga.
	Notify func(kind, msg string, urgent bool)
}

type Engine struct {
	cfg      Config
	ex       exchange.Exchange
	db       *store.Store
	now      func() time.Time
	evaluate func([]exchange.Candle) strategy.Signal

	// st, mem, dan pairs hanya disentuh goroutine yang menjalankan Step.
	st  store.State
	mem map[string]*memory
	// pairs adalah Config.Pairs, koin lain yang masih dipegang bot, lalu kandidat.
	pairs []string
	// Setelah layanan prediksi gagal, semua pair menunggu sampai adviseAt.
	adviseAt   time.Time
	adviseDown bool
	agentAt    time.Time // sama, untuk agen
	agentDown  bool
	// moved menandai saldo berubah oleh order sehingga perlu dibaca ulang.
	moved bool
	// blockedUntil diisi selama bursa memblokir IP ini.
	blockedUntil time.Time

	snapMu sync.RWMutex
	snap   Status
	chart  map[string][]exchange.Candle
	rules  map[string]exchange.Rules // diganti utuh, tidak pernah diubah isinya
	ticks  map[string][]Tick
	events []Event
	steps  []Step
	seq    int64
}

// memory adalah data per pair yang tidak perlu disimpan.
type memory struct {
	candles   []exchange.Candle
	trend     strategy.Signal // penilaian strategi tren
	signal    strategy.Signal // yang dijalankan: tren atau keputusan agen
	by        string          // penentu signal
	decision  *advisor.Decision
	ticker    exchange.Ticker
	rules     exchange.Rules
	lastBid   float64
	jumpAt    time.Time // waktu harga bursa saat lonjakan terlihat
	nextFetch time.Time
	advice    *advisor.Advice
	note      string // alasan sinyal beli tidak dijalankan
	missing   int
	failures  int
	lastError string
	updated   time.Time
}

func New(cfg Config, ex exchange.Exchange, db *store.Store, st store.State) (*Engine, error) {
	e := &Engine{cfg: cfg, ex: ex, db: db, now: time.Now, evaluate: strategy.Evaluate,
		st: st, mem: map[string]*memory{}, chart: map[string][]exchange.Candle{}, ticks: map[string][]Tick{}}
	e.selectPairs()
	e.snap = Status{Mode: name(cfg), Timeframe: cfg.Timeframe, StartedAt: e.now(), Wallet: []Asset{},
		Cycle: Cycle{IntervalMS: cfg.Interval.Milliseconds()}}
	e.refreshSnapshot()
	return e, nil
}

// Run menjalankan siklus sampai ctx selesai. Siklus yang sedang berjalan diselesaikan
// dulu, lalu order beli yang belum terisi dibatalkan agar tidak terisi tanpa pengawasan.
func (e *Engine) Run(ctx context.Context) {
	t := time.NewTicker(e.cfg.Interval)
	defer t.Stop()
	for ctx.Err() == nil {
		e.Step(context.WithoutCancel(ctx))
		select {
		case <-ctx.Done():
		case <-t.C:
		}
	}
	e.shutdown()
}

// Step memproses setiap pair satu kali.
func (e *Engine) Step(ctx context.Context) {
	start := time.Now()
	failed := 0
	e.selectPairs()
	for _, pair := range e.order(e.pairs) {
		c, cancel := context.WithTimeout(ctx, stepTimeout)
		err := e.stepPair(c, pair)
		cancel()
		e.report(pair, err)
		if err != nil {
			failed++
		}
	}
	e.trackEquity()
	e.finishCycle(time.Since(start), failed)
}

func (e *Engine) order(pairs []string) []string {
	if e.cfg.Order == nil {
		return pairs
	}
	return e.cfg.Order(pairs)
}

// selectPairs menyusun koin yang diperiksa siklus ini. Koin yang masih punya posisi atau
// order selalu ikut, juga setelah restart atau bila sudah dihapus dari pengaturan.
func (e *Engine) selectPairs() {
	want := slices.Clone(e.cfg.Pairs)
	add := func(names []string) {
		for _, name := range names {
			if !slices.Contains(want, name) {
				want = append(want, name)
			}
		}
	}
	var held []string
	for name, p := range e.st.Pairs {
		if p.Busy() {
			held = append(held, name)
		}
	}
	slices.Sort(held)
	add(held)
	if e.cfg.Candidates != nil {
		add(e.cfg.Candidates())
	}
	for _, name := range want {
		if e.mem[name] == nil {
			e.mem[name] = &memory{signal: strategy.Signal{Action: strategy.Wait}}
			if !slices.Contains(e.cfg.Pairs, name) {
				e.trace("candle", name, "Ditambahkan ke pantauan")
			}
		}
		if e.st.Pairs[name] == nil {
			e.st.Pairs[name] = &store.Pair{}
		}
	}
	for name := range e.mem {
		if !slices.Contains(want, name) {
			delete(e.mem, name)
			e.snapMu.Lock()
			delete(e.chart, name)
			delete(e.ticks, name)
			e.snapMu.Unlock()
		}
	}
	e.pairs = want
}

func name(c Config) string {
	if c.Watch {
		return "watch"
	}
	return c.Mode
}

// Open menghitung koin yang masih punya posisi atau order. Aman dari goroutine lain.
func (e *Engine) Open() (n int) {
	for _, p := range e.Status().Pairs {
		if p.Position != nil || p.Exiting || len(p.Entries) > 0 {
			n++
		}
	}
	return n
}

// openPositions menghitung koin yang sedang dipegang atau dibeli bot.
func (e *Engine) openPositions() (n int) {
	for _, p := range e.st.Pairs {
		if p.Busy() {
			n++
		}
	}
	return n
}

func (e *Engine) finishCycle(took time.Duration, failed int) {
	e.snapMu.Lock()
	e.snap.Cycle.Count++
	e.snap.Cycle.FinishedAt, e.snap.Cycle.DurationMS = e.now(), took.Milliseconds()
	free, held := e.snap.IDRFree, e.snap.IDRHeld
	e.snapMu.Unlock()
	if failed < len(e.pairs) {
		e.trace("balance", "", "Saldo Rp%s bebas, Rp%s tertahan order", price(free), price(held))
	}
	result := fmt.Sprintf("%d koin diperiksa", len(e.pairs))
	if failed > 0 {
		result = fmt.Sprintf("%d dari %d koin gagal diperiksa", failed, len(e.pairs))
	}
	e.trace("cycle", "", "Siklus selesai: %s dalam %s detik", result, strings.Replace(fmt.Sprintf("%.1f", took.Seconds()), ".", ",", 1))
}

func (e *Engine) report(pair string, err error) {
	m := e.mem[pair]
	var blocked *exchange.BlockedError
	if errors.As(err, &blocked) {
		m.lastError = err.Error()
		if !blocked.Until.Equal(e.blockedUntil) {
			e.blockedUntil = blocked.Until
			e.trace("error", "", "%v", blocked)
			e.say("warn", "", "%v. Bot melanjutkan sendiri setelahnya; selama itu stop loss tidak terpantau", blocked)
		}
		e.refreshSnapshot()
		return
	}
	if err == nil && !e.blockedUntil.IsZero() {
		e.blockedUntil = time.Time{}
		e.say("info", "", "blokir IP berakhir, harga kembali terpantau")
	}
	if err == nil {
		if m.failures >= alertAfter {
			e.say("info", pair, "%s: kembali normal setelah %d siklus gagal", pair, m.failures)
		}
		m.failures, m.lastError, m.updated = 0, "", e.now()
	} else {
		m.failures++
		m.lastError = err.Error()
		log.Printf("[%s] %v", pair, err)
		e.trace("error", pair, "%v", err)
		if m.failures == alertAfter {
			e.say("warn", pair, "%s: %d siklus gagal berturut-turut. Terakhir: %v", pair, m.failures, err)
		}
	}
	e.refreshSnapshot()
}

// say mencatat kejadian penting ke log dan dashboard, lalu meneruskannya ke Notify.
func (e *Engine) say(kind, pair, format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	log.Print(msg)
	e.record(kind, pair, strings.TrimPrefix(msg, pair+": "))
	if e.cfg.Notify != nil {
		e.cfg.Notify(kind, msg, kind == "warn" && (e.openPositions() > 0 || e.cfg.Policy.Halted(e.st.Day)))
	}
}

func (e *Engine) stepPair(ctx context.Context, pair string) error {
	p, m := e.st.Pairs[pair], e.mem[pair]
	tick, err := e.ex.Ticker(ctx, pair)
	if err != nil {
		return fmt.Errorf("ticker: %w", err)
	}
	// Jawaban yang sama dari cache tidak boleh mengonfirmasi lonjakannya sendiri.
	if !m.jumpAt.IsZero() && tick.Time.Equal(m.jumpAt) {
		return errors.New("harga melonjak; menunggu harga baru dari bursa")
	}
	prev := m.lastBid
	m.lastBid, m.jumpAt = tick.Bid, time.Time{}
	if prev > 0 && math.Abs(tick.Bid/prev-1)*100 > jumpPct {
		if tick.Time.Unix() > 0 {
			m.jumpAt = tick.Time
		}
		return fmt.Errorf("harga melonjak dari %.8g ke %.8g; menunggu konfirmasi siklus berikutnya", prev, tick.Bid)
	}
	m.ticker = tick
	e.addTick(pair, tick.Last)
	e.trace("price", pair, "Harga Rp%s, tawaran beli Rp%s, tawaran jual Rp%s", price(tick.Last), price(tick.Bid), price(tick.Ask))
	rules, err := e.ex.Rules(ctx, pair)
	if err != nil {
		return fmt.Errorf("aturan pair: %w", err)
	}
	m.rules = rules

	// Kegagalan candle dilaporkan tetapi tidak menghentikan pengawasan TP/SL.
	errs := []error{e.refreshSignal(ctx, pair)}
	if p.Exit != nil {
		if err := e.syncExit(ctx, pair, rules); err != nil {
			return errors.Join(append(errs, fmt.Errorf("memeriksa order jual: %w", err))...)
		}
	}
	if len(p.Entries) > 0 {
		e.trace("order", pair, "Memeriksa order beli yang belum terisi")
	}
	entriesErr := e.syncEntries(ctx, pair, rules)
	errs = append(errs, entriesErr)

	bal, err := e.ex.Balances(ctx)
	if err != nil {
		return errors.Join(append(errs, fmt.Errorf("saldo: %w", err))...)
	}
	e.st.Day = e.st.Day.Roll(e.now(), e.equity(bal["idr"].Total()))
	e.publish(bal)
	e.moved = false

	if p.Position == nil || tick.Bid > p.Position.Stop {
		e.decide(ctx, pair) // stop loss tidak boleh menunggu jawaban agen
	}
	if pos := p.Position; pos != nil {
		why := e.cfg.Policy.Exit(pos.Entry(), pos.Stop, tick.Bid, m.signal)
		if why == risk.None && p.TrendOver && m.by == byTrend {
			why = risk.TrendExit
		}
		if why != risk.None {
			text := reasonText[why]
			if why == risk.TrendExit && m.by == byAgent {
				text = "keputusan agen"
			}
			e.trace("guard", pair, "Menjual: %s", text)
			errs = append(errs, e.exit(ctx, pair, rules, tick.Bid, why), e.refreshBalance(ctx))
			return errors.Join(errs...)
		}
		e.trace("guard", pair, "Stop loss Rp%s aman, harga %s di atasnya", price(pos.Stop), percent((tick.Bid/pos.Stop-1)*100))
	}
	errs = append(errs, e.cancelStale(ctx, pair))
	e.consult(ctx, pair)
	if entriesErr == nil {
		errs = append(errs, e.enter(ctx, pair, rules, bal["idr"]))
	}
	err = errors.Join(append(errs, e.refreshBalance(ctx))...)
	if err == nil {
		e.traceDecision(pair)
	}
	return err
}

var reasonText = map[risk.Reason]string{risk.TakeProfit: "take profit tercapai", risk.StopLoss: "stop loss tersentuh", risk.TrendExit: "tren berakhir"}

// refreshBalance membaca ulang saldo setelah order, agar dashboard tidak menghitung uang
// yang sudah menjadi koin dua kali.
func (e *Engine) refreshBalance(ctx context.Context) error {
	if !e.moved {
		return nil
	}
	bal, err := e.ex.Balances(ctx)
	if err != nil {
		return fmt.Errorf("saldo setelah order: %w", err)
	}
	e.moved = false
	e.publish(bal)
	return nil
}

// consult meminta prediksi sekali per candle. Kegagalannya hanya dicatat di log.
func (e *Engine) consult(ctx context.Context, pair string) {
	m := e.mem[pair]
	if e.cfg.Advisor == nil || len(m.candles) == 0 {
		return
	}
	if m.advice != nil && m.advice.CandleTime.Equal(m.candles[len(m.candles)-1].Time) {
		return
	}
	m.advice = nil
	if e.now().Before(e.adviseAt) {
		return
	}
	c, cancel := context.WithTimeout(ctx, adviseTimeout)
	defer cancel()
	a, err := e.cfg.Advisor.Advise(c, m.candles)
	if err != nil {
		e.adviseAt = e.now().Add(adviseRetry)
		if !e.adviseDown {
			log.Printf("[%s] prediksi tidak tersedia, bot berjalan tanpanya: %v", pair, err)
		}
		e.adviseDown = true
		return
	}
	if e.adviseDown {
		log.Print("prediksi kembali tersedia")
	}
	e.adviseDown = false
	m.advice = &a
	e.trace("model", pair, "Prediksi gejolak 7 hari: %s %s dari sekarang", percent((a.VolChange-1)*100), map[bool]string{true: "lebih tinggi", false: "lebih rendah"}[a.VolChange >= 1])
}

func (e *Engine) equity(idr float64) float64 {
	for name, p := range e.st.Pairs {
		if p.Position == nil {
			continue
		}
		price := p.Position.Entry()
		if m := e.mem[name]; m != nil && m.lastBid > 0 {
			price = m.lastBid
		}
		idr += p.Position.Qty * price
	}
	return idr
}

// refreshSignal mengambil candle hanya bila seharusnya sudah ada candle baru yang tutup.
func (e *Engine) refreshSignal(ctx context.Context, pair string) error {
	m, tf := e.mem[pair], time.Duration(e.cfg.Timeframe)*time.Minute
	due, want := true, strategy.Window+catchUp+1
	var last time.Time
	if n := len(m.candles); n > 0 {
		last = m.candles[n-1].Time
		due = !e.now().Before(last.Add(2 * tf))
		want = min(want, int(e.now().Sub(last)/tf)+2)
	}
	var err error
	if due && !e.now().Before(m.nextFetch) {
		m.nextFetch = e.now().Add(candleRetry)
		var cs []exchange.Candle
		if cs, err = e.ex.Candles(ctx, pair, e.cfg.Timeframe, want); err != nil {
			err = fmt.Errorf("candle: %w", err)
		} else {
			err = e.addCandles(pair, exchange.ClosedCandles(cs, e.cfg.Timeframe, e.now()))
		}
	}
	// Sinyal basi tidak boleh dipakai membeli maupun menjual.
	if n := len(m.candles); n == 0 || e.now().Sub(m.candles[n-1].Time) > 4*tf {
		m.trend = strategy.Signal{Action: strategy.Wait}
		m.signal = m.trend
	}
	return err
}

func (e *Engine) addCandles(pair string, fresh []exchange.Candle) error {
	p, m := e.st.Pairs[pair], e.mem[pair]
	// Slice baru: salinan lama mungkin sedang dibaca API.
	all := slices.Clone(m.candles)
	for _, c := range fresh {
		if len(all) == 0 || c.Time.After(all[len(all)-1].Time) {
			all = append(all, c)
		}
	}
	if len(all) == 0 || (len(m.candles) > 0 && len(all) == len(m.candles)) {
		return nil
	}
	added := len(all) - len(m.candles)
	m.candles = all[max(0, len(all)-strategy.Window-catchUp):]
	for i, c := range m.candles {
		if p.Position != nil && !p.LastCandle.IsZero() && c.Time.After(p.LastCandle) &&
			e.evaluate(m.candles[:i+1]).Action == strategy.Sell {
			p.TrendOver = true
		}
	}
	m.trend = e.evaluate(m.candles)
	m.signal, m.by = m.trend, byTrend
	e.traceSignal(pair, added)
	e.record("scan", pair, "candle baru dinilai: "+string(m.trend.Action))
	p.LastCandle = m.candles[len(m.candles)-1].Time
	return e.save()
}

func (e *Engine) save() error {
	if err := e.db.Save(e.st); err != nil {
		return fmt.Errorf("menyimpan state: %w", err)
	}
	return nil
}

// ---------- beli ----------

func (e *Engine) enter(ctx context.Context, pair string, rules exchange.Rules, idr exchange.Balance) error {
	p, m := e.st.Pairs[pair], e.mem[pair]
	if p.Position != nil || p.Exit != nil || len(p.Entries) > 0 ||
		!m.signal.Ready || m.signal.Action != strategy.Buy || m.signal.CandleTime.Equal(p.EnteredCandle) {
		m.note = ""
		return nil
	}
	skip := func(why string) error {
		if m.note != why {
			m.note = why
			log.Printf("[%s] sinyal beli dilewati: %s", pair, why)
			e.record("info", pair, "sinyal beli dilewati: "+why)
		}
		return nil
	}
	switch {
	case e.cfg.Watch:
		return skip("mode pantau")
	case e.db.Paused():
		return skip("pembelian dijeda")
	case e.cfg.Policy.Halted(e.st.Day):
		return skip("batas rugi harian tercapai")
	case e.refusal(pair, m.signal, m.decision) != "":
		return skip(e.refusal(pair, m.signal, m.decision))
	case e.cfg.Policy.Resting(e.st.Guard, e.now()):
		return skip("jeda setelah rugi")
	case !rules.Tradable:
		return skip("pasar dihentikan bursa")
	case !e.cfg.Policy.CooledDown(e.now(), p.LastBuy, p.LastSell):
		return skip("cooldown")
	case e.cfg.Policy.Wide(m.ticker):
		return skip("selisih harga beli dan jual terlalu lebar")
	}
	equity := e.equity(idr.Total())
	slots := e.cfg.Policy.Slots(equity)
	switch {
	case slots == 0:
		return skip("modal di bawah Rp" + price(e.cfg.Policy.MinModal))
	case e.openPositions() >= slots:
		return skip(fmt.Sprintf("sudah memegang %d koin, batas untuk modal ini", slots))
	}
	share := equity / float64(slots)
	scale := 1.0
	if a := m.advice; e.cfg.Sizing && a != nil && a.CandleTime.Equal(m.signal.CandleTime) {
		scale = a.Scale
	}
	plan, why := e.cfg.Policy.Plan(share, idr.Free, m.ticker, m.signal, scale, rules)
	if why != "" {
		return skip(why)
	}
	m.note = ""
	o := store.EntryOrder{ClientID: newID("b"), Price: plan.Price, Qty: plan.Qty, Stop: plan.Stop,
		Candle: m.signal.CandleTime, CreatedAt: e.now()}
	prevBuy := p.LastBuy
	p.Entries, p.LastBuy = []store.EntryOrder{o}, e.now()
	if err := e.save(); err != nil {
		p.Entries, p.LastBuy = nil, prevBuy
		return err
	}
	_, err := e.ex.Place(ctx, exchange.OrderRequest{ClientID: o.ClientID, Pair: pair, Side: exchange.Buy,
		Type: exchange.Limit, Price: o.Price, Qty: o.Qty})
	if err != nil {
		if exchange.Rejected(err) {
			p.Entries = nil
		}
		return errors.Join(fmt.Errorf("order beli: %w", err), e.save())
	}
	p.Entries[0].Accepted = true
	e.moved = true
	e.trace("order", pair, "Order beli %s maksimal Rp%s dikirim, senilai Rp%s", amount(o.Qty), price(o.Price), price(o.Qty*o.Price))
	e.say("order", pair, "%s: order beli %s maksimal Rp%s", pair, amount(o.Qty), price(o.Price))
	// Order biasanya langsung terisi; catat sekarang agar stop segera aktif.
	return errors.Join(e.save(), e.syncEntries(ctx, pair, rules))
}

func (e *Engine) syncEntries(ctx context.Context, pair string, rules exchange.Rules) error {
	p := e.st.Pairs[pair]
	if len(p.Entries) == 0 {
		return nil
	}
	var errs []error
	kept := make([]store.EntryOrder, 0, len(p.Entries))
	changed := false
	for _, o := range p.Entries {
		got, err := e.ex.OrderByClientID(ctx, pair, o.ClientID)
		if err != nil {
			if !o.Accepted && exchange.NotFound(err) {
				o.Misses++
				changed = true
				if o.Misses >= maxMisses && e.now().Sub(o.CreatedAt) >= buyLostAfter && e.notOpen(ctx, pair, o.ClientID) {
					e.say("warn", pair, "%s: order beli %s tidak pernah sampai ke bursa", pair, o.ClientID)
					continue
				}
			}
			errs = append(errs, fmt.Errorf("memeriksa order beli: %w", err))
			kept = append(kept, o)
			continue
		}
		if !o.Accepted {
			o.Accepted, changed = true, true
		}
		if filled := min(got.FilledQty, o.Qty); filled > o.FilledQty {
			paid := o.Price
			if got.Price > 0 && got.Price < paid {
				paid = got.Price
			}
			e.addFill(pair, o, filled-o.FilledQty, paid, rules.TakerFee)
			o.FilledQty, changed = filled, true
		}
		if got.Status == exchange.Open {
			kept = append(kept, o)
		} else {
			changed = true
		}
	}
	p.Entries = kept
	if changed {
		errs = append(errs, e.save())
	}
	return errors.Join(errs...)
}

// notOpen memastikan order juga tidak ada di daftar order terbuka.
func (e *Engine) notOpen(ctx context.Context, pair, clientID string) bool {
	open, err := e.ex.OpenOrders(ctx, pair)
	return err == nil && !slices.ContainsFunc(open, func(o exchange.Order) bool { return o.ClientID == clientID })
}

func (e *Engine) addFill(pair string, o store.EntryOrder, qty, paid, fee float64) {
	p := e.st.Pairs[pair]
	if p.Position == nil {
		p.Position = &store.Position{OpenedAt: e.now(), Stop: o.Stop}
		p.TrendOver = false
	}
	p.EnteredCandle = o.Candle
	p.Position.Gross += qty
	p.Position.Qty += qty * (1 - fee)
	p.Position.Cost += qty * paid
	e.moved = true
	e.trace("order", pair, "Terbeli %s senilai Rp%s", amount(qty), price(qty*paid))
	e.say("buy", pair, "%s: terbeli %s @ Rp%s, stop loss Rp%s", pair, amount(qty), price(paid), price(p.Position.Stop))
}

// cancelStale membatalkan order beli yang kedaluwarsa atau tidak lagi diinginkan.
// Order baru dihapus dari state setelah bursa memastikan statusnya.
func (e *Engine) cancelStale(ctx context.Context, pair string) error {
	p := e.st.Pairs[pair]
	all := e.mem[pair].signal.Action == strategy.Sell || e.cfg.Watch || e.db.Paused() || e.cfg.Policy.Halted(e.st.Day) || e.cfg.Policy.Resting(e.st.Guard, e.now())
	return e.cancelEntries(ctx, pair, func(o store.EntryOrder) bool {
		return all || e.now().Sub(o.CreatedAt) >= e.cfg.Policy.EntryTTL
	}, p.Entries)
}

func (e *Engine) cancelEntries(ctx context.Context, pair string, want func(store.EntryOrder) bool, orders []store.EntryOrder) error {
	var errs []error
	for _, o := range orders {
		if !want(o) {
			continue
		}
		if err := e.ex.Cancel(ctx, pair, o.ClientID); err != nil && !exchange.NotFound(err) {
			errs = append(errs, fmt.Errorf("membatalkan order beli: %w", err))
		}
	}
	return errors.Join(errs...)
}

// ---------- jual ----------

func (e *Engine) exit(ctx context.Context, pair string, rules exchange.Rules, bid float64, why risk.Reason) error {
	p := e.st.Pairs[pair]
	var errs []error
	if len(p.Entries) > 0 {
		errs = append(errs, e.cancelEntries(ctx, pair, func(store.EntryOrder) bool { return true }, p.Entries),
			e.syncEntries(ctx, pair, rules))
	}
	bal, err := e.ex.Balances(ctx)
	if err != nil {
		return errors.Join(append(errs, fmt.Errorf("saldo sebelum jual: %w", err))...)
	}
	sellable := func(q float64) bool { return q >= rules.MinQty && q*bid >= rules.MinNotional }
	coin, ok := bal[exchange.Coin(pair)]
	if !ok {
		return errors.Join(append(errs, errors.New("saldo koin tidak ada di jawaban bursa"))...)
	}
	qty := rules.FloorQty(min(p.Position.Qty, coin.Free))
	if !sellable(qty) {
		switch {
		case !sellable(p.Position.Qty):
			if len(p.Entries) > 0 {
				return errors.Join(errs...) // sisa order masih bisa menambah posisi
			}
			e.say("warn", pair, "%s: sisa %.8f terlalu kecil untuk dijual; bot berhenti mencatatnya", pair, p.Position.Qty)
		case coin.Held > 0:
			return errors.Join(append(errs, errors.New("koin tertahan order lain; batalkan order itu agar bot bisa menjual"))...)
		default:
			m := e.mem[pair]
			if m.missing++; m.missing < maxMissing {
				return errors.Join(append(errs, fmt.Errorf("koin posisi tidak terlihat di wallet (%d/%d)", m.missing, maxMissing))...)
			}
			e.say("warn", pair, "%s: koin posisi tidak ada lagi di wallet (dijual atau ditarik manual); bot berhenti mencatatnya", pair)
		}
		p.Position, p.LastSell, e.mem[pair].missing = nil, e.now(), 0
		return errors.Join(append(errs, e.save())...)
	}
	e.mem[pair].missing = 0
	p.Exit = &store.ExitOrder{ClientID: newID("s"), Qty: qty, RefPrice: bid, Reason: why, SentAt: e.now()}
	if err := e.save(); err != nil {
		p.Exit = nil
		return errors.Join(append(errs, err)...)
	}
	if err := e.placeExit(ctx, pair); err != nil {
		return errors.Join(append(errs, err)...)
	}
	return errors.Join(append(errs, e.syncExit(ctx, pair, rules))...)
}

func (e *Engine) sendExit(ctx context.Context, pair string) error {
	x := e.st.Pairs[pair].Exit
	_, err := e.ex.Place(ctx, exchange.OrderRequest{ClientID: x.ClientID, Pair: pair, Side: exchange.Sell,
		Type: exchange.Market, Qty: x.Qty})
	if err == nil {
		x.Accepted = true
		return e.save()
	}
	return err
}

// placeExit mengirim order jual untuk pertama kali. Hanya di sini penolakan membuktikan
// bahwa tidak ada order yang masuk.
func (e *Engine) placeExit(ctx context.Context, pair string) error {
	err := e.sendExit(ctx, pair)
	if exchange.Rejected(err) {
		e.st.Pairs[pair].Exit = nil // dicoba lagi pada siklus berikutnya dengan jumlah terbaru
		return errors.Join(fmt.Errorf("market sell ditolak: %w", err), e.save())
	}
	if err != nil {
		return fmt.Errorf("market sell belum pasti: %w", err)
	}
	return nil
}

// resendExit mengirim ulang dengan ID yang sama, sehingga bursa menolak bila order
// pertama sebenarnya sudah masuk. Penolakan di sini tidak membuktikan apa pun: saldo
// bisa kurang justru karena order pertama sudah terisi. Order baru dilupakan setelah
// berkali-kali dinyatakan tidak ada.
func (e *Engine) resendExit(ctx context.Context, pair string, lookup error) error {
	p := e.st.Pairs[pair]
	err := e.sendExit(ctx, pair)
	if err == nil || !exchange.Rejected(err) {
		return err
	}
	err = fmt.Errorf("pengiriman ulang market sell ditolak: %w", err)
	if !exchange.NotFound(lookup) {
		return err
	}
	p.Exit.Misses++
	if p.Exit.Misses >= maxMisses && e.now().Sub(p.Exit.SentAt) >= sellLostAfter && e.notOpen(ctx, pair, p.Exit.ClientID) {
		p.Exit = nil
	}
	return errors.Join(err, e.save())
}

// syncExit mencocokkan order jual. Penolakan apa pun saat memeriksa boleh memicu
// pengiriman ulang karena aman diulang; menunggu justru bisa membuat stop loss macet.
func (e *Engine) syncExit(ctx context.Context, pair string, rules exchange.Rules) error {
	p := e.st.Pairs[pair]
	x := p.Exit
	got, err := e.ex.OrderByClientID(ctx, pair, x.ClientID)
	if err != nil {
		if x.Accepted || !exchange.Rejected(err) {
			return err
		}
		if err := e.resendExit(ctx, pair, err); err != nil {
			return err
		}
		if got, err = e.ex.OrderByClientID(ctx, pair, x.ClientID); err != nil {
			return err
		}
	}
	if got.Status == exchange.Open {
		return errors.New("market sell belum selesai")
	}
	pos := p.Position
	if sold := min(got.FilledQty, x.Qty); sold > 0 && pos != nil {
		t := store.Trade{ID: x.ClientID, Pair: pair, OpenedAt: pos.OpenedAt, ClosedAt: e.now(), Entry: pos.Entry(),
			Exit: got.Price, Qty: sold, Reason: x.Reason}
		if t.Exit <= 0 {
			t.Exit, t.Estimated = x.RefPrice, true
		}
		left := pos.Qty - sold
		share := sold / pos.Qty
		// Sisa di bawah minimum bursa hanyalah debu pembulatan; biayanya ikut trade ini.
		if left < rules.MinQty || left*t.Exit < rules.MinNotional {
			share = 1
		}
		cost := pos.Cost * share
		t.PnL = t.Exit*sold*(1-rules.SellCost()) - cost
		t.PnLPct = t.PnL / cost * 100
		if err := e.db.AddTrade(t); err != nil {
			return fmt.Errorf("mencatat trade: %w", err)
		}
		e.st.Day.Realized += t.PnL
		rested := e.cfg.Policy.Resting(e.st.Guard, e.now())
		e.st.Guard = e.cfg.Policy.Record(e.st.Guard, t.PnL, e.st.Day.StartEquity, share == 1, e.now())
		e.moved = true
		e.trace("order", pair, "Terjual %s senilai Rp%s", amount(sold), price(sold*t.Exit))
		if share == 1 {
			p.Position = nil
		} else {
			pos.Qty, pos.Gross, pos.Cost = left, pos.Gross*(1-share), pos.Cost-cost
		}
		e.say("sell", pair, "%s: terjual %s @ Rp%s (%s). Hasil Rp%s (%+.2f%%)", pair, amount(sold), price(t.Exit), t.Reason, price(t.PnL), t.PnLPct)
		if e.cfg.Policy.Halted(e.st.Day) {
			e.say("warn", "", "Batas rugi harian tercapai; pembelian baru berhenti sampai besok")
		}
		if !rested && e.cfg.Policy.Resting(e.st.Guard, e.now()) {
			e.say("warn", "", "Batas rugi beruntun atau drawdown tercapai; pembelian baru dijeda %.0f jam", e.cfg.Policy.LossPause.Hours())
		}
	}
	p.Exit, p.LastSell = nil, e.now()
	return e.save()
}

func (e *Engine) shutdown() {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	for _, pair := range e.pairs {
		p := e.st.Pairs[pair]
		if len(p.Entries) > 0 {
			err := e.cancelEntries(ctx, pair, func(store.EntryOrder) bool { return true }, p.Entries)
			rules, rulesErr := e.ex.Rules(ctx, pair)
			if rulesErr == nil {
				err = errors.Join(err, e.syncEntries(ctx, pair, rules))
			}
			if err = errors.Join(err, rulesErr); err != nil {
				log.Printf("[%s] order beli mungkin masih terbuka di bursa: %v", pair, err)
			}
		}
		if p.Position != nil {
			e.say("warn", pair, "%s: bot berhenti dengan posisi terbuka %.8f. TP/SL TIDAK dipantau selama bot mati", pair, p.Position.Qty)
		}
	}
	e.refreshSnapshot()
}

func newID(side string) string {
	var b [10]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err) // tanpa sumber acak, ID order tidak bisa dijamin unik
	}
	return "sm-" + side + "-" + hex.EncodeToString(b[:])
}

// amount memformat jumlah koin tanpa nol di belakang.
func amount(v float64) string {
	return strconv.FormatFloat(math.Round(v*1e8)/1e8, 'f', -1, 64)
}

// price memformat rupiah dengan pemisah ribuan; koin murah menampilkan desimal.
func price(v float64) string {
	digits := 0
	switch a := math.Abs(v); {
	case a > 0 && a < 1:
		digits = 6
	case a > 0 && a < 1000:
		digits = 2
	}
	s := strconv.FormatFloat(math.Abs(v), 'f', digits, 64)
	whole, frac := s, ""
	if digits > 0 {
		whole, frac = s[:len(s)-digits-1], ","+s[len(s)-digits:]
	}
	for i := len(whole) - 3; i > 0; i -= 3 {
		whole = whole[:i] + "." + whole[i:]
	}
	if v < 0 {
		whole = "-" + whole
	}
	return whole + frac
}
