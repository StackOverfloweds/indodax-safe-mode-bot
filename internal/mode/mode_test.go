package mode

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func open(t *testing.T, o Options) *Switch {
	t.Helper()
	if o.CheckLive == nil {
		o.CheckLive = func(context.Context) error { return nil }
	}
	s, err := Open(o)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func begin(t *testing.T, s *Switch, busy int) *bool {
	t.Helper()
	stopped := false
	if err := s.Begin(func() int { return busy }, func() { stopped = true }); err != nil {
		t.Fatal(err)
	}
	return &stopped
}

func TestLiveNeedsEverything(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		o       Options
		confirm string
		want    string
	}{
		"tanpa izin .env":  {Options{LiveBlock: "izin belum ada"}, Phrase, "izin belum ada"},
		"tanpa konfirmasi": {Options{}, "", "Ketik"},
		"konfirmasi salah": {Options{}, "SAYA PAHAM", "Ketik"},
		"key ditolak":      {Options{CheckLive: func(context.Context) error { return errors.New("tanpa izin trading") }}, Phrase, "tanpa izin trading"},
		"make paper":       {Options{Forced: true}, Phrase, "make paper"},
	} {
		tc.o.Dir, tc.o.DryRun = t.TempDir(), true
		s := open(t, tc.o)
		stopped := begin(t, s, 0)
		err := s.Change(ctx, Live, tc.confirm)
		var refused *RefusedError
		if !errors.As(err, &refused) || !strings.Contains(err.Error(), tc.want) || *stopped || s.Info().Next != "" {
			t.Errorf("%s: %v, berhenti %v", name, err, *stopped)
		}
	}
	dir := t.TempDir()
	s := open(t, Options{Dir: dir, DryRun: true})
	stopped := begin(t, s, 3) // posisi simulasi tidak menghalangi
	if err := s.Change(ctx, Live, " saya paham resikonya "); err != nil || !*stopped || s.Info().Next != Live || s.Info().Mode != Paper {
		t.Fatalf("%v %+v", err, s.Info())
	}
	if err := s.Change(ctx, Watch, ""); err == nil {
		t.Error("pergantian kedua diterima selama masih berganti")
	}
	if next := s.Finish(3); next != Live {
		t.Fatal(next)
	}
	// Baru tercatat setelah sesinya benar-benar berjalan.
	if m := open(t, Options{Dir: dir, DryRun: true}).Info().Mode; m != Paper {
		t.Error(m)
	}
	begin(t, s, 0)
	if m := open(t, Options{Dir: dir, DryRun: true}).Info().Mode; m != Live {
		t.Error(m)
	}
	// .env yang diubah mengalahkan pilihan lama, dan izin yang dicabut menghentikan bot.
	if m := open(t, Options{Dir: dir, DryRun: false}).Info().Mode; m != Live {
		t.Error(m)
	}
	if _, err := Open(Options{Dir: dir, DryRun: true, LiveBlock: "x"}); err == nil {
		t.Error("posisi sungguhan bisa terlantar tanpa pemberitahuan")
	}
	if m := open(t, Options{Dir: dir, DryRun: true, Forced: true, LiveBlock: "x"}).Info().Mode; m != Paper {
		t.Error(m)
	}
}

func TestEnvChangeWins(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "mode.json"), []byte(`{"mode":"live","dry_run":false}`), 0o600)
	if m := open(t, Options{Dir: dir, DryRun: true}).Info().Mode; m != Paper {
		t.Errorf("DRY_RUN=true diabaikan: %s", m)
	}
	os.WriteFile(filepath.Join(dir, "mode.json"), []byte(`{"mode":"aneh"}`), 0o600)
	if _, err := Open(Options{Dir: dir}); err == nil {
		t.Error("mode aneh diterima")
	}
}

func TestLiveKeepsItsPositions(t *testing.T) {
	ctx := context.Background()
	s := open(t, Options{Dir: t.TempDir()})
	stopped := begin(t, s, 2)
	if err := s.Change(ctx, Paper, ""); err == nil || *stopped {
		t.Error("posisi sungguhan ditinggalkan")
	}
	begin(t, s, 0)
	if err := s.Change(ctx, Paper, ""); err != nil {
		t.Fatal(err)
	}
	// Order terisi tepat saat sesi berhenti.
	if next := s.Finish(1); next != Live || s.Info().Error == "" {
		t.Errorf("%s %+v", next, s.Info())
	}
	begin(t, s, 1)
	if i := s.Info(); i.Mode != Live || i.Next != "" {
		t.Errorf("%+v", i)
	}
	if next := s.Finish(1); next != "" { // Ctrl+C
		t.Error(next)
	}
}

func TestRevert(t *testing.T) {
	s := open(t, Options{Dir: t.TempDir(), DryRun: true})
	begin(t, s, 0)
	s.Change(context.Background(), Watch, "")
	s.Finish(0)
	s.Revert(Paper, errors.New("disk penuh"))
	begin(t, s, 0)
	if i := s.Info(); i.Mode != Paper || i.Next != "" || !strings.Contains(i.Error, "disk penuh") {
		t.Errorf("%+v", i)
	}
}
