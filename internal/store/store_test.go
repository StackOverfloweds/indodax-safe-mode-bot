package store

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestTradesSurviveCrashAndDuplicates(t *testing.T) {
	dir := t.TempDir()
	s, _, err := Open(dir, "paper")
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"a", "a", "b"} {
		if err := s.AddTrade(Trade{ID: id, ClosedAt: time.Unix(1, 0)}); err != nil {
			t.Fatal(err)
		}
	}
	f, _ := os.OpenFile(filepath.Join(dir, "trades-paper.jsonl"), os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(`{"id":"c","pa`) // proses mati saat menulis
	f.Close()
	if s, _, err = Open(dir, "paper"); err != nil {
		t.Fatal(err)
	}
	if err := s.AddTrade(Trade{ID: "c"}); err != nil {
		t.Fatal(err)
	}
	if s, _, err = Open(dir, "paper"); err != nil || len(s.Trades()) != 3 {
		t.Fatalf("%+v %v", s.Trades(), err)
	}
	if live, _, _ := Open(dir, "live"); len(live.Trades()) != 0 {
		t.Error("riwayat paper bocor ke live")
	}
}

func TestCorruptStateIsRefused(t *testing.T) {
	for _, body := range []string{`{"pairs":`, `{"pairs":{"btc_idr":{"position":{"qty":0}}}}`} {
		dir := t.TempDir()
		os.WriteFile(filepath.Join(dir, "state-live.json"), []byte(body), 0o600)
		if _, _, err := Open(dir, "live"); err == nil {
			t.Errorf("state rusak diterima: %s", body)
		}
	}
}

func TestLock(t *testing.T) {
	dir := t.TempDir()
	f, err := Lock(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Lock(dir); err == nil {
		t.Error("dua bot pada folder yang sama")
	}
	f.Close()
	if g, err := Lock(dir); err != nil {
		t.Error(err)
	} else {
		g.Close()
	}
}
