// Package scan menilai semua koin rupiah dengan strategi bot dan menyaring yang layak dibeli.
//
// Saringannya berasal dari pengujian: tanpa saringan, strategi yang sama rugi besar di koin
// sepi dan koin yang terlalu bergejolak. Lihat docs/strategi.md.
package scan

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"safe-mode/internal/exchange"
	"safe-mode/internal/history"
	"safe-mode/internal/strategy"
)

const (
	maxSpread = 1.0  // persen
	maxStop   = 15.0 // persen dari harga
	// minATR: koin yang bergerak lebih kecil dari ini (stablecoin) habis dimakan biaya.
	minATR = 0.5 // persen
	// volumeDays: volume dinilai dari median, agar lonjakan sehari tidak meloloskan koin sepi.
	volumeDays = 30

	pricesEvery = 20 * time.Second
	retryAfter  = 10 * time.Minute
	settle      = time.Minute // jeda setelah candle tutup sebelum diminta
	pace        = time.Second // jeda antar koin, agar pengawasan posisi selalu didahulukan
)

// Source adalah bagian klien bursa yang dibutuhkan.
type Source interface {
	history.Source
	Markets(ctx context.Context) ([]exchange.Quote, error)
	Rules(ctx context.Context, pair string) (exchange.Rules, error)
}

// Coin adalah hasil penilaian satu koin.
type Coin struct {
	Pair     string          `json:"pair"`
	Last     float64         `json:"last"`
	Volume   float64         `json:"volume"`   // median rupiah per hari, 30 hari terakhir
	Spread   float64         `json:"spread"`   // persen selisih harga jual dan beli
	StopPct  float64         `json:"stop_pct"` // jarak stop loss dari harga, persen
	Gap      float64         `json:"gap"`      // persen yang masih harus naik ke batas beli; negatif = sudah di atas
	Action   strategy.Action `json:"action"`
	Eligible bool            `json:"eligible"` // boleh dibeli bot bila sinyal beli muncul
	Reason   string          `json:"reason"`   // alasan tidak boleh; kosong bila boleh
}

// Result adalah keadaan pemindaian terakhir.
type Result struct {
	Mode      string    `json:"mode"`  // trade, watch, off
	Total     int       `json:"total"` // jumlah koin rupiah
	Scanned   int       `json:"scanned"`
	UpdatedAt time.Time `json:"updated_at"`
	Coins     []Coin    `json:"coins"` // hanya yang sudah dinilai
}

type Config struct {
	Mode      string
	Dir       string
	Timeframe int
	StopATR   float64
	MinVolume float64  // rupiah per hari
	Core      []string // selalu boleh dibeli
}

type entry struct {
	signal   strategy.Signal
	volume   float64
	tradable bool
	scanned  bool
	next     time.Time
}

type Scanner struct {
	cfg Config
	src Source
	now func() time.Time

	// seen hanya disentuh goroutine Run.
	seen map[string]*entry

	mu     sync.RWMutex
	result Result
}

func New(cfg Config, src Source) *Scanner {
	return &Scanner{cfg: cfg, src: src, now: time.Now, seen: map[string]*entry{}, result: Result{Mode: cfg.Mode, Coins: []Coin{}}}
}

// Result mengembalikan salinan yang aman dibaca; Coins diganti utuh saat diperbarui.
func (s *Scanner) Result() Result {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.result
}

// Candidates mengembalikan koin di luar daftar inti yang layak dan sedang memberi sinyal
// beli, dari yang paling ramai.
func (s *Scanner) Candidates() []string {
	if s.cfg.Mode != "trade" {
		return nil
	}
	var out []string
	for _, c := range s.Result().Coins {
		if c.Eligible && c.Action == strategy.Buy && !slices.Contains(s.cfg.Core, c.Pair) {
			out = append(out, c.Pair)
		}
	}
	return out
}

// Run memindai sampai ctx selesai. Koin paling ramai dinilai lebih dulu.
func (s *Scanner) Run(ctx context.Context) {
	if s.cfg.Mode == "off" {
		return
	}
	var markets []exchange.Quote
	var at time.Time
	failing := false
	for ctx.Err() == nil {
		wait := pace
		err := func() error {
			if s.now().Sub(at) >= pricesEvery {
				fresh, err := s.src.Markets(ctx)
				if err != nil {
					return err
				}
				markets, at = fresh, s.now()
				s.publish(markets)
			}
			pair := s.due(markets)
			if pair == "" {
				wait = pricesEvery
				return nil
			}
			err := s.examine(ctx, pair)
			s.publish(markets)
			return err
		}()
		if ctx.Err() != nil {
			return
		}
		var blocked *exchange.BlockedError
		if errors.As(err, &blocked) {
			wait = max(time.Until(blocked.Until), pricesEvery)
		} else if err != nil {
			wait = 5 * time.Second
		}
		if err != nil && !failing {
			log.Printf("pemindai koin: %v", err)
		}
		failing = err != nil
		select {
		case <-ctx.Done():
		case <-time.After(wait):
		}
	}
}

// due memilih koin berikutnya; markets sudah urut dari yang paling ramai.
func (s *Scanner) due(markets []exchange.Quote) string {
	for _, m := range markets {
		if e := s.seen[m.Pair]; e == nil || !s.now().Before(e.next) {
			return m.Pair
		}
	}
	return ""
}

func (s *Scanner) examine(ctx context.Context, pair string) error {
	e := s.seen[pair]
	if e == nil {
		e = &entry{}
		s.seen[pair] = e
	}
	e.next = s.now().Add(retryAfter)
	tf := time.Duration(s.cfg.Timeframe) * time.Minute
	// Candle disimpan di disk, jadi setelah pemindaian pertama hanya yang baru yang diunduh.
	cs, err := history.Load(ctx, s.src, s.cfg.Dir, pair, s.cfg.Timeframe, s.now().Add(-tf*(strategy.Window+volumeDays)))
	if err != nil {
		return fmt.Errorf("%s: %w", pair, err)
	}
	rules, err := s.src.Rules(ctx, pair)
	// Pair tanpa aturan tidak bisa dibeli, tetapi tetap ditampilkan.
	e.tradable = err == nil && rules.Tradable
	e.signal, e.volume, e.scanned = strategy.Evaluate(cs), dailyVolume(cs, s.now()), true
	// Koin yang jarang diperdagangkan tidak punya candle baru; jangan diminta terus.
	e.next = s.now().Truncate(tf).Add(tf + settle)
	return nil
}

// dailyVolume adalah median nilai transaksi per hari. Hari tanpa transaksi dihitung nol.
func dailyVolume(cs []exchange.Candle, now time.Time) float64 {
	const day = 24 * time.Hour
	today := now.Truncate(day)
	sums := make([]float64, volumeDays)
	for _, c := range cs {
		if ago := int(today.Sub(c.Time.Truncate(day)) / day); ago >= 1 && ago <= volumeDays {
			sums[ago-1] += c.Volume * c.Close
		}
	}
	slices.Sort(sums)
	return (sums[(volumeDays-1)/2] + sums[volumeDays/2]) / 2
}

func (s *Scanner) publish(markets []exchange.Quote) {
	r := Result{Mode: s.cfg.Mode, Total: len(markets), UpdatedAt: s.now(), Coins: make([]Coin, 0, len(markets))}
	for _, m := range markets {
		if e := s.seen[m.Pair]; e != nil && e.scanned {
			r.Coins = append(r.Coins, s.judge(m, e))
		}
	}
	r.Scanned = len(r.Coins)
	slices.SortStableFunc(r.Coins, func(a, b Coin) int { return cmp.Compare(b.Volume, a.Volume) })
	s.mu.Lock()
	s.result = r
	s.mu.Unlock()
}

func (s *Scanner) judge(m exchange.Quote, e *entry) Coin {
	c := Coin{Pair: m.Pair, Last: m.Last, Volume: e.volume, Action: strategy.Wait, Spread: 100}
	if m.Bid > 0 && m.Ask >= m.Bid {
		c.Spread = math.Min(100, (m.Ask/m.Bid-1)*100)
	}
	sig, tf := e.signal, time.Duration(s.cfg.Timeframe)*time.Minute
	stale := s.now().Sub(sig.CandleTime) > 3*tf
	atr := 0.0
	if sig.Ready && m.Last > 0 {
		atr = sig.ATR / m.Last * 100
		c.StopPct = math.Min(100, s.cfg.StopATR*atr)
		c.Gap = (max(sig.Breakout, sig.Trend)/m.Last - 1) * 100
		if !stale {
			c.Action = sig.Action
		}
	}
	switch {
	case !e.tradable:
		c.Reason = "Pasar dihentikan bursa"
	case !sig.Ready:
		c.Reason = "Riwayat harga kurang dari 200 hari"
	case slices.Contains(s.cfg.Core, m.Pair):
	case stale:
		c.Reason = "Jarang diperdagangkan"
	case atr < minATR:
		c.Reason = "Gerak harga terlalu kecil dibanding biaya"
	case e.volume < s.cfg.MinVolume:
		c.Reason = "Terlalu sepi, sulit dijual saat harga jatuh"
	case c.StopPct > maxStop:
		c.Reason = "Terlalu bergejolak, stop loss " + strings.Replace(fmt.Sprintf("%.0f%%", c.StopPct), ".", ",", 1) + " dari harga"
	case c.Spread > maxSpread:
		c.Reason = "Selisih harga beli dan jual terlalu lebar"
	}
	c.Eligible = c.Reason == ""
	return c
}
