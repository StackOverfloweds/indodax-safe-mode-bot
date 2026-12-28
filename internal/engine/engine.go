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
	"sync"
	"time"

	"safe-mode/internal/exchange"
	"safe-mode/internal/risk"
	"safe-mode/internal/store"
	"safe-mode/internal/strategy"
)

const (
	// maxMisses adalah jumlah jawaban "order tidak dikenal" sebelum order beli yang
	// tidak pernah dikonfirmasi dianggap tidak sampai ke bursa.
	maxMisses = 3
	// maxMissing adalah jumlah siklus koin harus tidak terlihat di wallet sebelum
	// posisi dianggap sudah dijual atau ditarik manual.
	maxMissing = 3
	// jumpPct: lonjakan harga di atas ini harus terlihat dua kali sebelum dipercaya.
	jumpPct = 10.0
	// alertAfter adalah jumlah siklus gagal berturut-turut sebelum pemberitahuan dikirim.
	alertAfter  = 12
	stepTimeout = 45 * time.Second
)

type Notifier interface{ Notify(msg string) }

type Config struct {
	Mode      string
	Pairs     []string
	Timeframe int
	Interval  time.Duration
	Policy    risk.Policy
}

type Engine struct {
	cfg      Config
	ex       exchange.Exchange
	db       *store.Store
	notifier Notifier
	now      func() time.Time
	evaluate func([]exchange.Candle) strategy.Signal

	// st dan mem hanya disentuh goroutine yang menjalankan Step.
	st  store.State
	mem map[string]*memory

	snapMu sync.RWMutex
	snap   Status
	chart  map[string][]exchange.Candle
}

// memory adalah data per pair yang tidak perlu disimpan.
type memory struct {
	candles   []exchange.Candle
	signal    strategy.Signal
	ticker    exchange.Ticker
	lastBid   float64
	missing   int
	failures  int
	lastError string
	updated   time.Time
}

func New(cfg Config, ex exchange.Exchange, db *store.Store, st store.State, n Notifier) (*Engine, error) {
	e := &Engine{cfg: cfg, ex: ex, db: db, notifier: n, now: time.Now, evaluate: strategy.Evaluate,
		st: st, mem: map[string]*memory{}, chart: map[string][]exchange.Candle{}}
	configured := map[string]bool{}
	for _, p := range cfg.Pairs {
		configured[p] = true
		e.mem[p] = &memory{signal: strategy.Signal{Action: strategy.Wait, RSI: 50}}
		if e.st.Pairs[p] == nil {
			e.st.Pairs[p] = &store.Pair{}
		}
	}
	for name, p := range st.Pairs {
		if !configured[name] && (p.Position != nil || p.Exit != nil || len(p.Entries) > 0) {
			return nil, fmt.Errorf("%s masih punya posisi atau order milik bot; masukkan kembali ke TRADING_PAIRS", name)
		}
	}
	e.snap = Status{Mode: cfg.Mode, Timeframe: cfg.Timeframe, StartedAt: e.now()}
	e.publish(0, 0)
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
	for _, pair := range e.cfg.Pairs {
		c, cancel := context.WithTimeout(ctx, stepTimeout)
		err := e.stepPair(c, pair)
		cancel()
		e.report(pair, err)
	}
}

func (e *Engine) report(pair string, err error) {
	m := e.mem[pair]
	if err == nil {
		if m.failures >= alertAfter {
			e.say("%s: kembali normal setelah %d siklus gagal", pair, m.failures)
		}
		m.failures, m.lastError, m.updated = 0, "", e.now()
	} else {
		m.failures++
		m.lastError = err.Error()
		log.Printf("[%s] %v", pair, err)
		if m.failures == alertAfter {
			e.say("%s: %d siklus gagal berturut-turut. Terakhir: %v", pair, m.failures, err)
		}
	}
	e.refreshSnapshot()
}

func (e *Engine) say(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	log.Print(msg)
	if e.notifier != nil {
		e.notifier.Notify("[" + e.cfg.Mode + "] " + msg)
	}
}

func (e *Engine) stepPair(ctx context.Context, pair string) error {
	p, m := e.st.Pairs[pair], e.mem[pair]
	tick, err := e.ex.Ticker(ctx, pair)
	if err != nil {
		return fmt.Errorf("ticker: %w", err)
	}
	prev := m.lastBid
	m.lastBid = tick.Bid
	if prev > 0 && math.Abs(tick.Bid/prev-1)*100 > jumpPct {
		return fmt.Errorf("harga melonjak dari %.8g ke %.8g; menunggu konfirmasi siklus berikutnya", prev, tick.Bid)
	}
	m.ticker = tick
	rules, err := e.ex.Rules(ctx, pair)
	if err != nil {
		return fmt.Errorf("aturan pair: %w", err)
	}

	// Kegagalan candle dilaporkan tetapi tidak menghentikan pengawasan TP/SL.
	errs := []error{e.refreshSignal(ctx, pair)}
	if p.Exit != nil {
		if err := e.syncExit(ctx, pair, rules); err != nil {
			return errors.Join(append(errs, fmt.Errorf("memeriksa order jual: %w", err))...)
		}
	}
	entriesErr := e.syncEntries(ctx, pair, rules)
	errs = append(errs, entriesErr)

	bal, err := e.ex.Balances(ctx)
	if err != nil {
		return errors.Join(append(errs, fmt.Errorf("saldo: %w", err))...)
	}
	e.st.Day = e.st.Day.Roll(e.now(), e.equity(bal["idr"].Total()))
	e.publish(bal["idr"].Free, bal["idr"].Held)

	if p.Position != nil {
		if why := e.cfg.Policy.Exit(p.Position.Entry(), tick.Bid, m.signal); why != risk.None {
			errs = append(errs, e.exit(ctx, pair, rules, tick.Bid, why))
			return errors.Join(errs...)
		}
	}
	errs = append(errs, e.cancelStale(ctx, pair))
	if entriesErr == nil {
		errs = append(errs, e.enter(ctx, pair, rules, bal["idr"].Free))
	}
	return errors.Join(errs...)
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
	var err error
	if n := len(m.candles); n == 0 || !e.now().Before(m.candles[n-1].Time.Add(2*tf)) {
		var cs []exchange.Candle
		cs, err = e.ex.Candles(ctx, pair, e.cfg.Timeframe, strategy.Window+1)
		if err == nil {
			m.candles = exchange.ClosedCandles(cs, e.cfg.Timeframe, e.now())
			m.signal = e.evaluate(m.candles)
		} else {
			err = fmt.Errorf("candle: %w", err)
		}
	}
	// Sinyal basi tidak boleh dipakai membeli maupun menjual.
	if n := len(m.candles); n == 0 || e.now().Sub(m.candles[n-1].Time) > 4*tf {
		m.signal = strategy.Signal{Action: strategy.Wait, RSI: 50}
	}
	return err
}

func (e *Engine) save() error {
	if err := e.db.Save(e.st); err != nil {
		return fmt.Errorf("menyimpan state: %w", err)
	}
	return nil
}

// ---------- beli ----------

func (e *Engine) enter(ctx context.Context, pair string, rules exchange.Rules, free float64) error {
	p, m := e.st.Pairs[pair], e.mem[pair]
	if p.Position != nil || p.Exit != nil || len(p.Entries) > 0 || !rules.Tradable ||
		!m.signal.Ready || e.db.Paused() || e.cfg.Policy.Halted(e.st.Day) ||
		!e.cfg.Policy.CooledDown(e.now(), p.LastBuy, p.LastSell) ||
		!strategy.WantEntry(m.signal, m.ticker.Last, m.ticker.High, m.ticker.Low) {
		return nil
	}
	legs := e.cfg.Policy.Plan(free, m.ticker.Bid, rules)
	if len(legs) == 0 {
		return nil
	}
	for _, l := range legs {
		p.Entries = append(p.Entries, store.EntryOrder{ClientID: newID("b"), Price: l.Price, Qty: l.Qty, CreatedAt: e.now()})
	}
	prevBuy := p.LastBuy
	p.LastBuy = e.now()
	if err := e.save(); err != nil {
		p.Entries, p.LastBuy = nil, prevBuy
		return err
	}
	var errs []error
	kept := p.Entries[:0]
	for _, o := range p.Entries {
		_, err := e.ex.Place(ctx, exchange.OrderRequest{ClientID: o.ClientID, Pair: pair, Side: exchange.Buy,
			Type: exchange.Limit, Price: o.Price, Qty: o.Qty})
		if err != nil {
			errs = append(errs, fmt.Errorf("limit buy: %w", err))
			if exchange.Rejected(err) {
				continue
			}
		} else {
			o.Accepted = true
			e.say("%s: limit buy %.8f @ Rp%s (%s)", pair, o.Qty, price(o.Price), m.signal.Action)
		}
		kept = append(kept, o)
	}
	p.Entries = kept
	return errors.Join(append(errs, e.save())...)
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
				if o.Misses >= maxMisses && e.notOpen(ctx, pair, o.ClientID) {
					log.Printf("[%s] order beli %s tidak pernah sampai ke bursa", pair, o.ClientID)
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
			e.addFill(pair, filled-o.FilledQty, o.Price, rules.MakerFee)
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

func (e *Engine) addFill(pair string, qty, limit, fee float64) {
	p := e.st.Pairs[pair]
	if p.Position == nil {
		p.Position = &store.Position{OpenedAt: e.now()}
	}
	p.Position.Gross += qty
	p.Position.Qty += qty * (1 - fee)
	p.Position.Cost += qty * limit
	tp, sl := e.cfg.Policy.Levels(p.Position.Entry())
	e.say("%s: terbeli %.8f @ Rp%s. TP Rp%s, SL Rp%s", pair, qty, price(limit), price(tp), price(sl))
}

// cancelStale membatalkan order beli yang kedaluwarsa atau tidak lagi diinginkan.
// Order baru dihapus dari state setelah bursa memastikan statusnya.
func (e *Engine) cancelStale(ctx context.Context, pair string) error {
	p := e.st.Pairs[pair]
	all := e.mem[pair].signal.Action == strategy.StrongSell || e.db.Paused() || e.cfg.Policy.Halted(e.st.Day)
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
			e.say("%s: sisa %.8f terlalu kecil untuk dijual; bot berhenti mencatatnya", pair, p.Position.Qty)
		case coin.Held > 0:
			return errors.Join(append(errs, errors.New("koin tertahan order lain; batalkan order itu agar bot bisa menjual"))...)
		default:
			m := e.mem[pair]
			if m.missing++; m.missing < maxMissing {
				return errors.Join(append(errs, fmt.Errorf("koin posisi tidak terlihat di wallet (%d/%d)", m.missing, maxMissing))...)
			}
			e.say("%s: koin posisi tidak ada lagi di wallet (dijual atau ditarik manual); bot berhenti mencatatnya", pair)
		}
		p.Position, p.LastSell, e.mem[pair].missing = nil, e.now(), 0
		return errors.Join(append(errs, e.save())...)
	}
	e.mem[pair].missing = 0
	p.Exit = &store.ExitOrder{ClientID: newID("s"), Qty: qty, RefPrice: bid, Reason: why}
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
	if p.Exit.Misses >= maxMisses && e.notOpen(ctx, pair, p.Exit.ClientID) {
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
		t.PnL = t.Exit*sold*(1-rules.TakerFee) - cost
		t.PnLPct = t.PnL / cost * 100
		if err := e.db.AddTrade(t); err != nil {
			return fmt.Errorf("mencatat trade: %w", err)
		}
		e.st.Day.Realized += t.PnL
		if share == 1 {
			p.Position = nil
		} else {
			pos.Qty, pos.Gross, pos.Cost = left, pos.Gross*(1-share), pos.Cost-cost
		}
		e.say("%s: terjual %.8f @ Rp%s (%s). Hasil Rp%s (%+.2f%%)", pair, sold, price(t.Exit), t.Reason, price(t.PnL), t.PnLPct)
		if e.cfg.Policy.Halted(e.st.Day) {
			e.say("Batas rugi harian tercapai; pembelian baru berhenti sampai besok")
		}
	}
	p.Exit, p.LastSell = nil, e.now()
	return e.save()
}

func (e *Engine) shutdown() {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	for _, pair := range e.cfg.Pairs {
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
			e.say("%s: bot berhenti dengan posisi terbuka %.8f. TP/SL TIDAK dipantau selama bot mati", pair, p.Position.Qty)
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

// price memformat rupiah dengan pemisah ribuan; koin murah menampilkan desimal.
func price(v float64) string {
	digits := 0
	switch a := math.Abs(v); {
	case a < 1:
		digits = 6
	case a < 1000:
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
