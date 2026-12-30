// Package mode mengatur pergantian mode bot saat berjalan: pantau, simulasi, dan uang sungguhan.
package mode

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"safe-mode/internal/atomicfile"
)

const (
	Watch = "watch" // menilai pasar tanpa membeli; memakai catatan simulasi
	Paper = "paper"
	Live  = "live" // uang sungguhan
)

// Phrase harus diketik pengguna di dashboard untuk masuk mode live.
const Phrase = "SAYA PAHAM RESIKONYA"

// Info adalah keadaan yang ditampilkan dashboard.
type Info struct {
	Mode      string `json:"mode"`
	Next      string `json:"next"`       // mode tujuan selama pergantian; kosong bila tidak sedang berganti
	LiveBlock string `json:"live_block"` // alasan mode live belum bisa dipilih; kosong bila bisa
	Phrase    string `json:"phrase"`     // kalimat konfirmasi untuk mode live
	Error     string `json:"error"`      // kegagalan pergantian terakhir
}

// saved ikut mencatat DRY_RUN: bila pengguna mengubahnya di .env, .env yang berlaku.
type saved struct {
	Mode   string `json:"mode"`
	DryRun bool   `json:"dry_run"`
}

type Options struct {
	Dir       string
	DryRun    bool   // DRY_RUN di .env, mode awal bila belum pernah dipilih
	Forced    bool   // make paper: selalu simulasi dan tidak bisa live
	LiveBlock string // syarat di .env yang belum dipenuhi
	// CheckLive memastikan API key bisa trading. Gangguan jaringan juga dianggap gagal.
	CheckLive func(ctx context.Context) error
}

type Switch struct {
	o    Options
	path string

	mu     sync.Mutex
	info   Info
	busy   func() int // posisi dan order milik bot di mode sekarang
	cancel func()     // menghentikan sesi sekarang
}

// Open menentukan mode awal.
func Open(o Options) (*Switch, error) {
	s := &Switch{o: o, path: filepath.Join(o.Dir, "mode.json")}
	m := Paper
	if !o.DryRun {
		m = Live
	}
	var v saved
	switch err := atomicfile.ReadJSON(s.path, &v); {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return nil, fmt.Errorf("membaca %s: %w", s.path, err)
	case v.Mode != Watch && v.Mode != Paper && v.Mode != Live:
		return nil, fmt.Errorf("%s: mode %q tidak dikenal", s.path, v.Mode)
	case v.DryRun == o.DryRun:
		m = v.Mode
	}
	if o.Forced {
		m, s.o.LiveBlock = Paper, "Bot dijalankan dengan make paper. Jalankan dengan make restart untuk memakai mode ini"
	}
	// Diam-diam pindah ke simulasi bisa meninggalkan posisi sungguhan tanpa stop loss.
	if m == Live && s.o.LiveBlock != "" {
		return nil, fmt.Errorf("mode terakhir adalah uang sungguhan, tetapi belum bisa dijalankan: %s. Untuk simulasi: make paper", s.o.LiveBlock)
	}
	s.info = Info{Mode: m, LiveBlock: s.o.LiveBlock, Phrase: Phrase}
	return s, nil
}

func (s *Switch) Info() Info {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.info
}

// Begin dipanggil saat sesi sebuah mode mulai berjalan.
func (s *Switch) Begin(busy func() int, cancel func()) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.busy, s.cancel, s.info.Next = busy, cancel, ""
	if s.o.Forced {
		return nil
	}
	return atomicfile.WriteJSON(s.path, saved{s.info.Mode, s.o.DryRun})
}

// Finish dipanggil setelah sesi berhenti. Hasilnya mode berikutnya, atau kosong bila bot
// memang diminta berhenti.
func (s *Switch) Finish(left int) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.info.Next
	s.busy, s.cancel = nil, nil
	if next == "" {
		return ""
	}
	// Order bisa terisi di antara pemeriksaan dan berhentinya sesi.
	if s.info.Mode == Live && left > 0 {
		s.info.Error = "Tetap memakai uang sungguhan karena sebuah order baru saja terisi"
		return Live
	}
	s.info.Mode = next
	return next
}

// Revert kembali ke mode sebelumnya karena mode baru gagal dimulai.
func (s *Switch) Revert(to string, why error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.info.Mode, s.info.Next, s.info.Error = to, "", "Gagal berganti mode: "+why.Error()
}

// RefusedError adalah penolakan yang alasannya boleh ditampilkan ke pengguna.
type RefusedError struct{ Why string }

func (e *RefusedError) Error() string { return e.Why }

func refuse(format string, args ...any) error { return &RefusedError{fmt.Sprintf(format, args...)} }

// Change meminta pergantian mode. Pergantiannya selesai setelah siklus berjalan rampung.
func (s *Switch) Change(ctx context.Context, to, confirm string) error {
	if to != Watch && to != Paper && to != Live {
		return refuse("Mode tidak dikenal")
	}
	if err := s.allowed(to, confirm); err != nil {
		return err
	}
	if to == Live && s.Info().Mode != Live {
		if err := s.o.CheckLive(ctx); err != nil {
			return refuse("API key belum bisa dipakai: %v", err)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(to, confirm); err != nil { // keadaan bisa berubah selama API key diperiksa
		return err
	}
	if s.info.Mode == to {
		return nil
	}
	s.info.Next, s.info.Error = to, ""
	s.cancel()
	return nil
}

func (s *Switch) allowed(to, confirm string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.check(to, confirm)
}

func (s *Switch) check(to, confirm string) error {
	switch {
	case s.info.Next != "" || s.cancel == nil:
		return refuse("Bot sedang berganti mode, tunggu sebentar")
	case s.info.Mode == to:
		return nil
	case to == Live && s.info.LiveBlock != "":
		return refuse("%s", s.info.LiveBlock)
	case to == Live && strings.ToUpper(strings.TrimSpace(confirm)) != Phrase:
		return refuse("Ketik %s untuk melanjutkan", Phrase)
	case s.info.Mode == Live && s.busy() > 0:
		return refuse("Masih ada %d koin atau order dengan uang sungguhan. Bila mode diganti, stop loss-nya tidak dijaga. Pakai Jeda beli, lalu tunggu semuanya terjual", s.busy())
	}
	return nil
}
