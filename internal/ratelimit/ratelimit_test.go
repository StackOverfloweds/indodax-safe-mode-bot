package ratelimit

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"safe-mode/internal/exchange"
)

var ctx = context.Background()

func blocked(err error) bool {
	var b *exchange.BlockedError
	return errors.As(err, &b)
}

// Dua Gate pada file yang sama mewakili dua proses.
func TestSharedBudget(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "limit")
	a, b := New(path), New(path)
	start := time.Now()
	var wg sync.WaitGroup
	for i := range Burst + 3 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := []*Gate{a, b}[i%2].Wait(ctx); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if d := time.Since(start); d < 2*Interval || d > 5*Interval {
		t.Errorf("%d permintaan selesai dalam %s", Burst+3, d)
	}
}

func TestBlockSurvivesRestartAndThenSlows(t *testing.T) {
	path := filepath.Join(t.TempDir(), "limit")
	if err := New(path).Block(300 * time.Millisecond); !blocked(err) {
		t.Fatal(err)
	}
	g := New(path)
	if err := g.Wait(ctx); !blocked(err) {
		t.Fatalf("blokir dilupakan: %v", err)
	}
	time.Sleep(310 * time.Millisecond)
	start := time.Now()
	for range 2 {
		if err := g.Wait(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if d := time.Since(start); d < 3*Interval {
		t.Errorf("laju tidak dikurangi setelah blokir: %s", d)
	}
}

func TestBlockWhileWaiting(t *testing.T) {
	path := filepath.Join(t.TempDir(), "limit")
	g := New(path)
	for range Burst {
		g.Wait(ctx)
	}
	done := make(chan error)
	go func() { done <- g.Wait(ctx) }()
	time.Sleep(Interval / 3)
	New(path).Block(time.Minute)
	if err := <-done; !blocked(err) {
		t.Errorf("tetap mengirim setelah proses lain diblokir: %v", err)
	}
}

func TestDeadlineDoesNotTakeSlot(t *testing.T) {
	g := New("")
	for range Burst {
		g.Wait(ctx)
	}
	before := g.st.next
	short, cancel := context.WithTimeout(ctx, Interval/4)
	defer cancel()
	if err := g.Wait(short); !errors.Is(err, context.DeadlineExceeded) || g.st.next != before {
		t.Errorf("%v, jadwal bergeser %v", err, g.st.next != before)
	}
}

func TestBadFile(t *testing.T) {
	dir := t.TempDir()
	for name, content := range map[string]string{
		"rusak":       "xx",
		"masa depan":  "99999999999999999 99999999999999999 99999999999999999",
		"kosong":      "",
		"tidak penuh": "12 13",
	} {
		path := filepath.Join(dir, name)
		os.WriteFile(path, []byte(content), 0o600)
		if err := New(path).Wait(ctx); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		New(path).Block(time.Minute)
		if err := New(path).Wait(ctx); !blocked(err) {
			t.Errorf("%s: file tidak pulih: %v", name, err)
		}
	}
	g := New(dir) // folder, tidak bisa ditulis
	g.Block(time.Minute)
	if err := g.Wait(ctx); !blocked(err) {
		t.Errorf("tanpa file, batas harus tetap berlaku di proses ini: %v", err)
	}
}
