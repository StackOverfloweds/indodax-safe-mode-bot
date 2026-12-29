// Package outlook memberi peringkat koin menurut perkiraan peluang untungnya.
//
// Peringkat hanya menentukan urutan pembelian saat jatah koin terbatas. Ia tidak pernah
// memicu beli atau jual; itu tetap keputusan agen atau strategi tren.
package outlook

import (
	"cmp"
	"context"
	"errors"
	"log"
	"slices"
	"sync"
	"time"

	"safe-mode/internal/advisor"
	"safe-mode/internal/exchange"
	"safe-mode/internal/history"
	"safe-mode/internal/scan"
)

const (
	minutes = 15          // candle untuk perkiraan jangka pendek
	settle  = time.Minute // jeda setelah candle tutup sebelum diminta
	pace    = time.Second // jeda antar koin, agar pengawasan posisi didahulukan
	every   = 30 * time.Second
	retry   = 5 * time.Minute
	// freshFor: peringkat yang lebih tua dari ini tidak dipakai mengurutkan pembelian.
	freshFor = 10 * time.Minute
	// Layanan menerima paling banyak 100 koin.
	maxCoins = 100
	// ranked adalah jangka waktu terpanjang yang rapornya masih lebih baik dari tebakan.
	ranked = "1 hari"
)

// Coin adalah satu baris peringkat.
type Coin struct {
	Pair    string           `json:"pair"`
	Core    bool             `json:"core"`  // koin utama
	Score   *float64         `json:"score"` // peluang untung dikurangi peluang rugi dalam 1 hari; null bila belum ada
	Outlook []advisor.Chance `json:"outlook"`
}

// Board adalah peringkat terakhir, dari skor tertinggi.
type Board struct {
	Enabled   bool             `json:"enabled"`
	UpdatedAt time.Time        `json:"updated_at"`
	Error     string           `json:"error"`
	Cost      float64          `json:"cost"` // persen biaya beli dan jual yang harus dilampaui
	Lessons   int              `json:"lessons"`
	Horizons  []advisor.Record `json:"horizons"`
	Coins     []Coin           `json:"coins"`
}

type Forecaster interface {
	Forecast(ctx context.Context, pairs []string) (advisor.Forecast, error)
}

type Ranker struct {
	model Forecaster // nil = mati
	src   history.Source
	dir   string
	core  []string
	coins func() scan.Result
	now   func() time.Time
	next  map[string]time.Time // hanya disentuh goroutine Run

	mu    sync.RWMutex
	board Board
}

func New(model Forecaster, src history.Source, dir string, core []string, coins func() scan.Result) *Ranker {
	return &Ranker{model: model, src: src, dir: dir, core: core, coins: coins, now: time.Now, next: map[string]time.Time{},
		board: Board{Enabled: model != nil, Horizons: []advisor.Record{}, Coins: []Coin{}}}
}

// Board mengembalikan salinan yang aman dibaca; isinya diganti utuh saat diperbarui.
func (r *Ranker) Board() Board {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.board
}

// Order mengurutkan koin dari peluang tertinggi. Koin utama selalu didahulukan, karena
// menukar koin utama dengan koin lain memperburuk hasil di pengujian.
func (r *Ranker) Order(pairs []string) []string {
	b := r.Board()
	if b.UpdatedAt.IsZero() || r.now().Sub(b.UpdatedAt) > freshFor {
		return pairs
	}
	pos := map[string]int{}
	for i, c := range b.Coins {
		if c.Score != nil {
			pos[c.Pair] = i
		}
	}
	key := func(p string) (group, rank int) {
		rank, ok := pos[p]
		if !ok {
			rank = len(b.Coins)
		}
		if !slices.Contains(r.core, p) {
			group = 1
		}
		return group, rank
	}
	out := slices.Clone(pairs)
	slices.SortStableFunc(out, func(x, y string) int {
		gx, rx := key(x)
		gy, ry := key(y)
		return cmp.Or(cmp.Compare(gx, gy), cmp.Compare(rx, ry))
	})
	return out
}

// watch adalah koin utama dan koin lain yang lolos saringan pemindai.
func (r *Ranker) watch() []string {
	out := slices.Clone(r.core)
	for _, c := range r.coins().Coins {
		if c.Eligible && !slices.Contains(out, c.Pair) {
			out = append(out, c.Pair)
		}
	}
	return out[:min(len(out), maxCoins)]
}

func (r *Ranker) refresh(ctx context.Context, pairs []string) error {
	c, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	f, err := r.model.Forecast(c, pairs)
	r.mu.Lock()
	defer r.mu.Unlock()
	if err != nil {
		r.board.Error = "Layanan peluang belum menjawab"
		return err
	}
	b := Board{Enabled: true, UpdatedAt: r.now(), Error: f.Error, Cost: f.Cost, Lessons: f.Lessons, Horizons: f.Horizons, Coins: []Coin{}}
	if b.Horizons == nil {
		b.Horizons = []advisor.Record{}
	}
	for _, c := range f.Coins {
		row := Coin{Pair: c.Pair, Core: slices.Contains(r.core, c.Pair), Outlook: c.Outlook}
		for _, o := range c.Outlook {
			if o.Horizon == ranked {
				s := o.Gain - o.Loss
				row.Score = &s
			}
		}
		b.Coins = append(b.Coins, row)
	}
	slices.SortStableFunc(b.Coins, func(x, y Coin) int {
		switch {
		case x.Score == nil || y.Score == nil:
			return cmp.Compare(b2i(x.Score == nil), b2i(y.Score == nil))
		}
		return cmp.Compare(*y.Score, *x.Score)
	})
	r.board = b
	return nil
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// download memperbarui candle 15 menit satu koin yang sudah waktunya; false bila tidak ada.
func (r *Ranker) download(ctx context.Context, pairs []string) (bool, error) {
	const step = minutes * time.Minute
	for _, p := range pairs {
		if r.now().Before(r.next[p]) {
			continue
		}
		r.next[p] = r.now().Add(retry)
		if _, err := history.Load(ctx, r.src, r.dir, p, minutes, r.now().Add(-step*(advisor.Candles+20))); err != nil {
			return true, err
		}
		r.next[p] = r.now().Truncate(step).Add(step + settle)
		return true, nil
	}
	return false, nil
}

// Run memperbarui candle dan peringkat sampai ctx selesai.
func (r *Ranker) Run(ctx context.Context) {
	if r.model == nil {
		return
	}
	var asked time.Time
	ready, failing := false, false
	for ctx.Err() == nil {
		wait, pairs := pace, r.watch()
		var err error
		if r.now().Sub(asked) >= every {
			err = r.refresh(ctx, pairs)
			asked, ready = r.now(), err == nil
		}
		if ready { // jangan mengunduh untuk layanan yang mati atau belum dilatih
			var busy bool
			if busy, err = r.download(ctx, pairs); !busy {
				wait = every
			}
		} else {
			wait = every
		}
		if ctx.Err() != nil {
			return
		}
		var blocked *exchange.BlockedError
		if errors.As(err, &blocked) {
			wait = max(time.Until(blocked.Until), every)
		}
		if err != nil && !failing {
			log.Printf("peringkat koin: %v", err)
		}
		failing = err != nil
		select {
		case <-ctx.Done():
		case <-time.After(wait):
		}
	}
}
