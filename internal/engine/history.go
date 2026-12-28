package engine

import (
	"log"
	"slices"
	"time"

	"safe-mode/internal/store"
)

const (
	maxTicks    = 360 // satu jam pada siklus 10 detik
	maxEvents   = 200
	equityEvery = 5 * time.Minute
)

// Tick adalah harga terakhir yang dibaca bot pada satu siklus.
type Tick struct {
	Time  int64   `json:"time"` // detik Unix
	Price float64 `json:"price"`
}

// Event adalah kejadian yang ditampilkan di dashboard; tidak disimpan ke disk.
type Event struct {
	Time    time.Time `json:"time"`
	Pair    string    `json:"pair"` // kosong bila menyangkut seluruh bot
	Kind    string    `json:"kind"` // scan, order, buy, sell, info, warn
	Message string    `json:"message"`
}

// push menambah ke slice baru agar salinan yang sedang dibaca API tidak berubah.
func push[T any](s []T, v T, limit int) []T {
	return append(slices.Clone(s[max(0, len(s)+1-limit):]), v)
}

func (e *Engine) record(kind, pair, msg string) {
	e.snapMu.Lock()
	defer e.snapMu.Unlock()
	e.events = push(e.events, Event{e.now(), pair, kind, msg}, maxEvents)
}

func (e *Engine) addTick(pair string, price float64) {
	e.snapMu.Lock()
	defer e.snapMu.Unlock()
	e.ticks[pair] = push(e.ticks[pair], Tick{e.now().Unix(), price}, maxTicks)
}

// trackEquity mencatat ekuitas berkala. Kegagalannya tidak memengaruhi trading.
func (e *Engine) trackEquity() {
	v := e.Status()
	// Tanpa harga terbaru, nilai posisi hanyalah perkiraan dari harga beli.
	for _, p := range v.Pairs {
		if p.Position != nil && (p.Error != "" || p.Bid <= 0) {
			return
		}
	}
	if v.Day.Date == "" || v.Equity <= 0 {
		return
	}
	if err := e.db.AddEquity(store.EquityPoint{Time: e.now().Unix(), Equity: v.Equity}, equityEvery); err != nil {
		log.Printf("menyimpan riwayat ekuitas: %v", err)
	}
}

// Ticks mengembalikan harga terbaru; false bila pair tidak dikenal.
func (e *Engine) Ticks(pair string) ([]Tick, bool) {
	e.snapMu.RLock()
	defer e.snapMu.RUnlock()
	_, ok := e.chart[pair]
	return e.ticks[pair], ok
}

// Events mengembalikan kejadian sejak bot berjalan, terlama lebih dulu.
func (e *Engine) Events() []Event {
	e.snapMu.RLock()
	defer e.snapMu.RUnlock()
	return e.events
}

func (e *Engine) Equity() []store.EquityPoint { return e.db.Equity() }
