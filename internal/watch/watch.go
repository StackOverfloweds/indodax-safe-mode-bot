// Package watch memeriksa bot dari luar prosesnya dan memberi tahu bila bot mati atau macet.
// Dijalankan berkala oleh safe-mode-pantau.timer.
package watch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"safe-mode/internal/atomicfile"
)

const (
	stale  = 3 * time.Minute // siklus normalnya beberapa detik
	remind = 6 * time.Hour
)

type Watch struct {
	URL, Token, Dir string
	Send            func(context.Context, string) error
	// Tries dan Pause memaafkan restart singkat saat deploy atau ganti mode.
	Tries int
	Pause time.Duration
	Now   func() time.Time
	// Boot mengembalikan id dan waktu server terakhir menyala; id kosong = tidak diketahui.
	Boot func() (string, time.Time)
	Zone *time.Location
	// Quiet: kabar pada jam ini hanya dicatat, belum sampai ke pengguna.
	Quiet func(time.Time) bool
}

type state struct {
	Since time.Time `json:"since"` // nol = bot sehat
	Told  time.Time `json:"told"`
	Boot  string    `json:"boot"`
	Seen  time.Time `json:"seen"` // pemeriksaan terakhir
}

// Run memeriksa sekali. Sebuah masalah dianggap sudah dikabarkan hanya setelah pesannya terkirim;
// yang gagal dicoba lagi pada pemeriksaan berikutnya.
func (w Watch) Run(ctx context.Context) error {
	path := filepath.Join(w.Dir, "pantau.json")
	var st state
	if err := atomicfile.ReadJSON(path, &st); err != nil && !errors.Is(err, os.ErrNotExist) {
		st = state{} // rusak: anggap sehat, paling buruk satu pesan terulang
	}
	why := w.check(ctx)
	for i := 1; i < w.Tries && why != ""; i++ {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(w.Pause):
		}
		why = w.check(ctx)
	}
	now := w.Now()
	if id, up := w.Boot(); id != "" {
		if st.Boot != "" && st.Boot != id {
			if err := w.Send(ctx, w.restarted(st.Seen, up, why)); err != nil {
				return err
			}
		}
		st.Boot = id
	}
	st.Seen = now
	// Disimpan lebih dulu, agar kabar restart tidak terulang bila pesan berikutnya gagal.
	if err := atomicfile.WriteJSON(path, st); err != nil {
		return err
	}
	switch {
	case why == "" && st.Since.IsZero():
		return nil
	case why == "":
		if err := w.Send(ctx, fmt.Sprintf("✅ <b>Bot berjalan lagi</b>\nSebelumnya bermasalah sekitar %s.", length(now.Sub(st.Since)))); err != nil {
			return err
		}
		return atomicfile.WriteJSON(path, state{Boot: st.Boot, Seen: now})
	case !st.Since.IsZero() && now.Sub(st.Told) < remind && (w.Quiet(now) || !w.Quiet(st.Told)):
		return nil
	}
	if st.Since.IsZero() {
		st.Since = now
	}
	if err := w.Send(ctx, "🚨 <b>BAHAYA: bot trading bermasalah</b>\n"+why+"\n\n🛡 Stop loss mungkin tidak dijaga.\n👉 Periksa menu Server."); err != nil {
		return err
	}
	st.Told = now
	return atomicfile.WriteJSON(path, st)
}

func (w Watch) restarted(seen, up time.Time, why string) string {
	msg := "🔄 <b>Server menyala lagi</b>\n🕒 Menyala pukul " + up.In(w.Zone).Format("15.04 MST")
	if off := up.Sub(seen); !seen.IsZero() && off > 0 {
		msg += fmt.Sprintf(", setelah mati atau restart paling lama %s", length(off))
	}
	if why == "" {
		return msg + ".\n✅ Bot trading sudah berjalan kembali."
	}
	return msg + ".\n❌ Bot trading BELUM berjalan."
}

// check mengembalikan masalahnya; kosong bila sehat.
func (w Watch) check(ctx context.Context) string {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, w.URL+"/api/v1/status", nil)
	if err != nil {
		return "Alamat API bot tidak valid."
	}
	req.Header.Set("Authorization", "Bearer "+w.Token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "Bot tidak menjawab."
	}
	defer resp.Body.Close()
	var s struct {
		StartedAt time.Time `json:"started_at"`
		Cycle     struct {
			Count      int64     `json:"count"`
			FinishedAt time.Time `json:"finished_at"`
		} `json:"cycle"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&s) != nil {
		return fmt.Sprintf("Bot menjawab HTTP %d yang tidak dikenali.", resp.StatusCode)
	}
	last := s.Cycle.FinishedAt
	if s.Cycle.Count == 0 {
		last = s.StartedAt
	}
	if age := w.Now().Sub(last); age > stale {
		return fmt.Sprintf("Pemeriksaan pasar berhenti sejak %s lalu.", length(age))
	}
	return ""
}

func length(d time.Duration) string {
	if d < time.Hour {
		return fmt.Sprintf("%d menit", max(1, int(d.Minutes())))
	}
	return fmt.Sprintf("%d jam %d menit", int(d.Hours()), int(d.Minutes())%60)
}
