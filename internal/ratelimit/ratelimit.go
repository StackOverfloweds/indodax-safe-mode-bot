// Package ratelimit menjaga permintaan ke API publik tetap di bawah batas bursa.
//
// Batas bursa berlaku per IP, bukan per program. Karena itu jadwal dan catatan blokir
// disimpan di file yang dipakai bersama oleh bot, backtest, dan unduhan data, sehingga
// tetap berlaku setelah restart.
package ratelimit

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"safe-mode/internal/exchange"
)

const (
	// Indodax mengizinkan 180 permintaan per menit. Jarak ini setara 100 per menit;
	// sisanya untuk browser atau program lain dari IP yang sama.
	Interval = 600 * time.Millisecond
	Burst    = 15
	// Setelah blokir berakhir, laju dibagi dua dan tanpa burst selama SlowFor.
	SlowFor = time.Hour
	// maxBlock menolak catatan yang mustahil, misalnya karena jam komputer berubah.
	maxBlock = 24 * time.Hour
)

// Gate aman dipakai banyak goroutine dan banyak proses.
type Gate struct {
	path string
	mu   sync.Mutex
	st   state
}

// state berisi waktu Unix dalam milidetik.
type state struct {
	next    int64 // jadwal permintaan terakhir; boleh tertinggal sebesar burst
	blocked int64 // tidak mengirim apa pun sampai waktu ini
	slow    int64 // laju dikurangi sampai waktu ini
}

// New memakai file di path bersama proses lain. Path kosong berarti hanya untuk proses ini.
func New(path string) *Gate { return &Gate{path: path} }

// Wait menahan pemanggil sampai gilirannya, atau gagal bila IP sedang diblokir atau
// ctx tidak cukup lama.
func (g *Gate) Wait(ctx context.Context) error {
	var at time.Time
	var err error
	g.update(func(s *state, now time.Time) {
		if err = s.check(now); err != nil {
			return
		}
		gap, burst := Interval, time.Duration(Burst)
		if now.UnixMilli() < s.slow {
			gap, burst = 2*Interval, 0
		}
		next := max(s.next, now.Add(-burst*gap).UnixMilli()) + gap.Milliseconds()
		at = time.UnixMilli(next)
		if dl, ok := ctx.Deadline(); ok && at.After(dl) {
			err = fmt.Errorf("antrean permintaan ke Indodax terlalu panjang: %w", context.DeadlineExceeded)
			return
		}
		s.next = next
	})
	if err != nil {
		return err
	}
	if d := time.Until(at); d > 0 {
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
		}
		// Proses lain bisa saja terkena blokir selama menunggu.
		g.update(func(s *state, now time.Time) { err = s.check(now) })
	}
	if err != nil {
		return err
	}
	return ctx.Err()
}

// Block mencatat bahwa bursa menolak IP ini selama d.
func (g *Gate) Block(d time.Duration) error {
	var err error
	g.update(func(s *state, now time.Time) {
		s.blocked = max(s.blocked, now.Add(min(d, maxBlock)).UnixMilli())
		s.slow = s.blocked + SlowFor.Milliseconds()
		err = s.check(now)
	})
	return err
}

func (s *state) check(now time.Time) error {
	if until := time.UnixMilli(s.blocked); until.After(now) {
		return &exchange.BlockedError{Until: until}
	}
	return nil
}

// update menjalankan fn atas state terbaru. Bila file tidak bisa dipakai, batasnya
// tetap berlaku untuk proses ini saja: pembacaan harga tidak boleh berhenti karenanya.
func (g *Gate) update(fn func(*state, time.Time)) {
	g.mu.Lock()
	defer g.mu.Unlock()
	var f *os.File
	if g.path != "" {
		if err := os.MkdirAll(filepath.Dir(g.path), 0o700); err == nil {
			f, _ = os.OpenFile(g.path, os.O_CREATE|os.O_RDWR, 0o600)
		}
	}
	if f != nil {
		defer f.Close() // juga melepas kunci
		if lock(f) == nil {
			var d state
			if raw, err := io.ReadAll(io.LimitReader(f, 256)); err == nil {
				if n, _ := fmt.Sscan(string(raw), &d.next, &d.blocked, &d.slow); n == 3 {
					g.st = state{max(g.st.next, d.next), max(g.st.blocked, d.blocked), max(g.st.slow, d.slow)}
				}
			}
		}
	}
	now := time.Now()
	if limit := now.Add(maxBlock).UnixMilli(); g.st.blocked > limit || g.st.slow > limit+SlowFor.Milliseconds() {
		g.st.blocked, g.st.slow = 0, 0
	}
	if g.st.next > now.Add(10*time.Minute).UnixMilli() {
		g.st.next = 0
	}
	old := g.st
	fn(&g.st, now)
	if f != nil && g.st != old {
		// Lebar tetap, jadi isi lama selalu tertimpa seluruhnya.
		f.WriteAt([]byte(fmt.Sprintf("%20d %20d %20d\n", g.st.next, g.st.blocked, g.st.slow)), 0)
	}
}
