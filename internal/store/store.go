// Package store menyimpan state bot dan riwayat trade di disk.
package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"safe-mode/internal/atomicfile"
	"safe-mode/internal/risk"
)

// Position adalah koin yang dibeli bot; koin lain di wallet tidak pernah dicatat.
type Position struct {
	Qty      float64   `json:"qty"`   // setelah biaya beli
	Gross    float64   `json:"gross"` // sebelum biaya beli
	Cost     float64   `json:"cost"`  // IDR
	Stop     float64   `json:"stop"`  // harga stop loss, tetap sejak dibeli
	OpenedAt time.Time `json:"opened_at"`
}

// Entry adalah harga beli rata-rata.
func (p Position) Entry() float64 { return p.Cost / p.Gross }

// EntryOrder adalah limit buy yang dikirim bot.
type EntryOrder struct {
	ClientID  string    `json:"client_id"`
	Price     float64   `json:"price"`
	Qty       float64   `json:"qty"`
	Stop      float64   `json:"stop"`
	Candle    time.Time `json:"candle"` // candle yang memicu sinyal
	FilledQty float64   `json:"filled_qty"`
	CreatedAt time.Time `json:"created_at"`
	// Accepted bernilai false selama belum ada kepastian order diterima bursa.
	Accepted bool `json:"accepted"`
	Misses   int  `json:"misses"`
}

// ExitOrder adalah market sell yang sedang berjalan.
type ExitOrder struct {
	ClientID string      `json:"client_id"`
	Qty      float64     `json:"qty"`
	RefPrice float64     `json:"ref_price"` // bid saat dikirim
	Reason   risk.Reason `json:"reason"`
	Accepted bool        `json:"accepted"`
	Misses   int         `json:"misses"`
	SentAt   time.Time   `json:"sent_at"`
}

type Pair struct {
	Position *Position    `json:"position"`
	Entries  []EntryOrder `json:"entries"`
	Exit     *ExitOrder   `json:"exit"`
	LastBuy  time.Time    `json:"last_buy"`
	LastSell time.Time    `json:"last_sell"`
	// LastCandle adalah candle terakhir yang sudah dinilai, agar sinyal jual yang
	// muncul saat bot mati tidak terlewat.
	LastCandle time.Time `json:"last_candle"`
	TrendOver  bool      `json:"trend_over"` // sinyal jual muncul selama posisi ini terbuka
	// EnteredCandle mencegah membeli dua kali dari sinyal yang sama.
	EnteredCandle time.Time `json:"entered_candle"`
}

// Busy bernilai true selama bot masih punya posisi atau order di pair ini.
func (p *Pair) Busy() bool { return p.Position != nil || p.Exit != nil || len(p.Entries) > 0 }

type State struct {
	Day   risk.Day         `json:"day"`
	Guard risk.Guard       `json:"guard"`
	Pairs map[string]*Pair `json:"pairs"`
}

type Trade struct {
	ID        string      `json:"id"`
	Pair      string      `json:"pair"`
	OpenedAt  time.Time   `json:"opened_at"`
	ClosedAt  time.Time   `json:"closed_at"`
	Entry     float64     `json:"entry"`
	Exit      float64     `json:"exit"`
	Qty       float64     `json:"qty"`
	PnL       float64     `json:"pnl"` // IDR, setelah biaya
	PnLPct    float64     `json:"pnl_pct"`
	Reason    risk.Reason `json:"reason"`
	Estimated bool        `json:"estimated"` // bursa tidak melaporkan harga jual
}

type control struct {
	Paused bool `json:"paused"`
}

// Store memisahkan file mode paper dan live agar tidak pernah tercampur.
type Store struct {
	equityPath                        string
	equity                            []EquityPoint // dijaga mu
	statePath, tradePath, controlPath string

	mu     sync.Mutex
	trades []Trade
	seen   map[string]bool
	ctl    control
}

func Open(dir, mode string) (*Store, State, error) {
	s := &Store{
		statePath:   filepath.Join(dir, "state-"+mode+".json"),
		tradePath:   filepath.Join(dir, "trades-"+mode+".jsonl"),
		controlPath: filepath.Join(dir, "control-"+mode+".json"),
		equityPath:  filepath.Join(dir, "equity-"+mode+".jsonl"),
		seen:        map[string]bool{},
	}
	st := State{}
	// State yang rusak harus menghentikan bot, bukan dianggap kosong: posisi bisa terlupakan.
	if err := atomicfile.ReadJSON(s.statePath, &st); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, st, fmt.Errorf("membaca %s: %w", s.statePath, err)
	}
	if st.Pairs == nil {
		st.Pairs = map[string]*Pair{}
	}
	for name, p := range st.Pairs {
		if p == nil || (p.Position != nil && (p.Position.Qty <= 0 || p.Position.Gross <= 0 || p.Position.Cost <= 0 || p.Position.Stop <= 0)) {
			return nil, st, fmt.Errorf("%s: data %s rusak", s.statePath, name)
		}
	}
	if err := atomicfile.ReadJSON(s.controlPath, &s.ctl); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, st, fmt.Errorf("membaca %s: %w", s.controlPath, err)
	}
	if err := s.loadEquity(); err != nil {
		return nil, st, err
	}
	return s, st, s.loadTrades()
}

func (s *Store) loadTrades() error {
	data, err := os.ReadFile(s.tradePath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	// Baris terakhir tanpa newline berarti proses mati saat menulis; trade itu
	// akan dicatat ulang karena state belum sempat disimpan.
	if end := bytes.LastIndexByte(data, '\n') + 1; end < len(data) {
		if err := os.Truncate(s.tradePath, int64(end)); err != nil {
			return err
		}
		data = data[:end]
	}
	for i, line := range bytes.Split(data, []byte("\n")) {
		if len(line) == 0 {
			continue
		}
		var t Trade
		if err := json.Unmarshal(line, &t); err != nil {
			return fmt.Errorf("%s baris %d: %w", s.tradePath, i+1, err)
		}
		if !s.seen[t.ID] {
			s.seen[t.ID] = true
			s.trades = append(s.trades, t)
		}
	}
	return nil
}

func (s *Store) Save(st State) error { return atomicfile.WriteJSON(s.statePath, st) }

// AddTrade mencatat trade; ID yang sama hanya dicatat sekali.
func (s *Store) AddTrade(t Trade) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.seen[t.ID] {
		return nil
	}
	line, err := json.Marshal(t)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(s.tradePath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err = f.Write(append(line, '\n')); err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	s.seen[t.ID] = true
	s.trades = append(s.trades, t)
	return nil
}

// Trades mengembalikan salinan riwayat, terlama lebih dulu.
func (s *Store) Trades() []Trade {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Trade{}, s.trades...)
}

func (s *Store) Paused() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ctl.Paused
}

// SetPaused disimpan ke disk agar jeda tetap berlaku setelah restart.
func (s *Store) SetPaused(v bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := atomicfile.WriteJSON(s.controlPath, control{v}); err != nil {
		return err
	}
	s.ctl.Paused = v
	return nil
}
