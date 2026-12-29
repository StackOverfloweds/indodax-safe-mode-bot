package engine

import (
	"cmp"
	"time"

	"safe-mode/internal/advisor"
	"safe-mode/internal/exchange"
	"safe-mode/internal/risk"
	"safe-mode/internal/store"
	"safe-mode/internal/strategy"
)

// Status adalah salinan keadaan bot untuk dibaca dari goroutine lain.
type Status struct {
	Mode      string       `json:"mode"` // watch, paper, live
	StartedAt time.Time    `json:"started_at"`
	Timeframe int          `json:"timeframe_minutes"`
	Paused    bool         `json:"paused"`
	Halted    bool         `json:"halted"` // batas rugi harian tercapai
	IDRFree   float64      `json:"idr_free"`
	IDRHeld   float64      `json:"idr_held"`
	Equity    float64      `json:"equity"`
	Wallet    []Asset      `json:"wallet"` // IDR dulu, lalu koin; kosong sebelum saldo terbaca
	Slot      float64      `json:"slot"`   // modal terbesar per koin
	Cycle     Cycle        `json:"cycle"`
	Day       risk.Day     `json:"day"`
	Pairs     []PairStatus `json:"pairs"`
}

type PairStatus struct {
	Pair      string            `json:"pair"`
	Last      float64           `json:"last"`
	Bid       float64           `json:"bid"`
	Ask       float64           `json:"ask"`
	High24h   float64           `json:"high_24h"`
	Low24h    float64           `json:"low_24h"`
	Signal    strategy.Signal   `json:"signal"`
	Advice    *advisor.Advice   `json:"advice"`   // null bila prediksi tidak tersedia
	Decider   string            `json:"decider"`  // penentu sinyal: trend, agent, atau pending
	Decision  *advisor.Decision `json:"decision"` // keputusan agen; null bila tidak tersedia
	Position  *PositionStatus   `json:"position"`
	Entries   []EntryStatus     `json:"entries"`
	Exiting   bool              `json:"exiting"`
	Note      string            `json:"note"`       // alasan sinyal beli tidak dijalankan
	UpdatedAt time.Time         `json:"updated_at"` // siklus sukses terakhir
	Error     string            `json:"error"`
}

type PositionStatus struct {
	Qty        float64   `json:"qty"`
	Entry      float64   `json:"entry"`
	Cost       float64   `json:"cost"`
	TakeProfit float64   `json:"take_profit"` // 0 = nonaktif
	StopLoss   float64   `json:"stop_loss"`
	PnL        float64   `json:"pnl"` // belum terealisasi, sebelum biaya jual
	PnLPct     float64   `json:"pnl_pct"`
	OpenedAt   time.Time `json:"opened_at"`
}

type EntryStatus struct {
	Price     float64   `json:"price"`
	Qty       float64   `json:"qty"`
	FilledQty float64   `json:"filled_qty"`
	CreatedAt time.Time `json:"created_at"`
}

func (e *Engine) publish(bal map[string]exchange.Balance) {
	idr, wallet := bal["idr"], e.wallet(bal)
	e.snapMu.Lock()
	e.snap.IDRFree, e.snap.IDRHeld, e.snap.Wallet = idr.Free, idr.Held, wallet
	e.snap.Slot = e.slot(idr.Total())
	e.snapMu.Unlock()
	e.refreshSnapshot()
}

func (e *Engine) refreshSnapshot() {
	pairs := make([]PairStatus, 0, len(e.pairs))
	rules := map[string]exchange.Rules{}
	for _, name := range e.pairs {
		p, m := e.st.Pairs[name], e.mem[name]
		s := PairStatus{Pair: name, Last: m.ticker.Last, Bid: m.ticker.Bid, Ask: m.ticker.Ask,
			High24h: m.ticker.High, Low24h: m.ticker.Low, Signal: m.signal, Advice: m.advice, Decider: cmp.Or(m.by, byTrend), Decision: m.decision, Entries: []EntryStatus{},
			Exiting: p.Exit != nil, Note: m.note, UpdatedAt: m.updated, Error: m.lastError}
		for _, o := range p.Entries {
			s.Entries = append(s.Entries, EntryStatus{o.Price, o.Qty, o.FilledQty, o.CreatedAt})
		}
		if pos := p.Position; pos != nil {
			s.Position = &PositionStatus{Qty: pos.Qty, Entry: pos.Entry(), Cost: pos.Cost, TakeProfit: e.cfg.Policy.Target(pos.Entry()), StopLoss: pos.Stop, OpenedAt: pos.OpenedAt}
			if m.ticker.Bid > 0 {
				s.Position.PnL = pos.Qty*m.ticker.Bid - pos.Cost
				s.Position.PnLPct = s.Position.PnL / pos.Cost * 100
			}
		}
		pairs = append(pairs, s)
		if m.rules.Pair != "" {
			rules[name] = m.rules
		}
	}
	e.snapMu.Lock()
	defer e.snapMu.Unlock()
	e.snap.Pairs, e.snap.Day, e.rules = pairs, e.st.Day, rules
	e.snap.Halted = e.cfg.Policy.Halted(e.st.Day)
	e.snap.Equity = e.equity(e.snap.IDRFree + e.snap.IDRHeld)
	for name, m := range e.mem {
		e.chart[name] = m.candles // slice diganti utuh saat diperbarui, tidak pernah diubah isinya
	}
}

func (e *Engine) Status() Status {
	e.snapMu.RLock()
	defer e.snapMu.RUnlock()
	s := e.snap
	s.Paused = e.db.Paused()
	return s
}

// Candles mengembalikan candle yang sudah tutup; false bila pair tidak dikenal.
func (e *Engine) Candles(pair string) ([]exchange.Candle, bool) {
	e.snapMu.RLock()
	defer e.snapMu.RUnlock()
	cs, ok := e.chart[pair]
	return cs, ok
}

func (e *Engine) Trades() []store.Trade { return e.db.Trades() }

// SetPaused menghentikan atau melanjutkan pembelian baru; TP/SL tetap berjalan.
func (e *Engine) SetPaused(v bool) error { return e.db.SetPaused(v) }
