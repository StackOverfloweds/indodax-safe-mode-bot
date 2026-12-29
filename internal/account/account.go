// Package account membaca saldo akun Indodax untuk ditampilkan. Paket ini hanya menerima
// fungsi baca, sehingga tidak bisa mengirim order, dan tidak pernah dipakai untuk trading.
package account

import (
	"cmp"
	"context"
	"errors"
	"log"
	"maps"
	"slices"
	"sync"
	"time"

	"safe-mode/internal/exchange"
)

const (
	every = time.Minute
	// rejectedEvery dipakai setelah bursa menolak key, agar tidak terus mencoba key yang salah.
	rejectedEvery = 10 * time.Minute
	timeout       = 20 * time.Second
)

// State adalah keadaan pembacaan saldo.
type State string

const (
	Off     State = "off"     // API key belum diisi
	Live    State = "live"    // bot live; saldonya sudah ada di status
	Loading State = "loading" // belum ada jawaban
	OK      State = "ok"
	Failed  State = "error" // assets adalah bacaan terakhir yang berhasil, bila ada
)

// Asset adalah saldo satu aset.
type Asset struct {
	Asset string  `json:"asset"`
	Free  float64 `json:"free"`
	Held  float64 `json:"held"`
	Price float64 `json:"price"` // dalam IDR; 0 bila tidak diketahui
}

// Snapshot adalah hasil pembacaan terakhir.
type Snapshot struct {
	State     State     `json:"state"`
	Error     string    `json:"error"`
	UpdatedAt time.Time `json:"updated_at"` // kosong sebelum pembacaan pertama berhasil
	Assets    []Asset   `json:"assets"`     // IDR dulu, lalu menurut nilai
}

// Reader membaca saldo secara berkala.
type Reader struct {
	balances func(context.Context) (map[string]exchange.Balance, error)
	prices   func(context.Context) (map[string]float64, error)
	last     map[string]float64

	mu   sync.RWMutex
	snap Snapshot
}

// Fixed membuat Reader yang tidak membaca apa pun.
func Fixed(s State) *Reader { return &Reader{snap: Snapshot{State: s, Assets: []Asset{}}} }

// New membuat Reader. prices mengembalikan harga IDR per aset.
func New(balances func(context.Context) (map[string]exchange.Balance, error), prices func(context.Context) (map[string]float64, error)) *Reader {
	r := Fixed(Loading)
	r.balances, r.prices = balances, prices
	return r
}

// Snapshot mengembalikan hasil pembacaan terakhir.
func (r *Reader) Snapshot() Snapshot {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.snap
}

// Run membaca saldo sampai ctx selesai.
func (r *Reader) Run(ctx context.Context) {
	if r.balances == nil {
		return
	}
	for {
		wait := r.read(ctx)
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

func (r *Reader) read(ctx context.Context) time.Duration {
	c, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	bal, err := r.balances(c)
	if ctx.Err() != nil {
		return every
	}
	next := r.Snapshot()
	if err != nil {
		if next.Error != err.Error() {
			log.Printf("saldo Indodax gagal dibaca: %v", err)
		}
		next.State, next.Error = Failed, err.Error()
	} else {
		// Tanpa harga terbaru, harga sebelumnya masih cukup untuk ditampilkan.
		if p, err := r.prices(c); err == nil {
			r.last = p
		}
		if next.State != OK {
			log.Print("saldo Indodax terbaca")
		}
		next = Snapshot{State: OK, UpdatedAt: time.Now(), Assets: list(bal, r.last)}
	}
	r.mu.Lock()
	r.snap = next
	r.mu.Unlock()
	var rejected *exchange.APIError
	if errors.As(err, &rejected) && !exchange.Late(err) {
		return rejectedEvery
	}
	return every
}

func list(bal map[string]exchange.Balance, prices map[string]float64) []Asset {
	idr := bal["idr"]
	out := []Asset{{"idr", idr.Free, idr.Held, 1}}
	for _, name := range slices.Sorted(maps.Keys(bal)) {
		if b := bal[name]; name != "idr" && b.Total() > 0 {
			out = append(out, Asset{name, b.Free, b.Held, prices[name]})
		}
	}
	slices.SortStableFunc(out[1:], func(a, b Asset) int {
		return cmp.Compare((b.Free+b.Held)*b.Price, (a.Free+a.Held)*a.Price)
	})
	return out
}
