// Package forward mengirim hasil uji berjalan mingguan ke Telegram. Ujinya sendiri dikerjakan
// prediction_service/maju.py di luar proses bot, dan tidak memengaruhi beli atau jual.
package forward

import (
	"context"
	"errors"
	"fmt"
	"html"
	"log"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"safe-mode/internal/atomicfile"
	"safe-mode/internal/notify"
)

const (
	every = time.Minute
	// overdue: laporan datang tiap 7 hari dan dicoba ulang tiap hari, jadi lebih dari ini berarti macet.
	overdue = 9 * 24 * time.Hour
)

// First adalah waktu laporan pertama: dua minggu setelah data uji dimulai.
var First = time.Date(2027, 1, 15, 1, 0, 0, 0, time.UTC)

type candidate struct {
	Nama     string
	Hasil    float64 // persen sejak 1 Januari 2027
	Drawdown float64
}

type result struct {
	Waktu      int64
	Sampai     int64
	Minggu     int
	Galat      string
	Calon      []candidate
	Kesimpulan string
}

type state struct {
	Seen   int64  `json:"seen"`   // waktu hasil terakhir yang sudah diperiksa
	Good   int64  `json:"good"`   // waktu hasil terakhir yang berhasil
	Error  string `json:"error"`  // gangguan terakhir yang dikirim; kosong setelah pulih
	Warned int64  `json:"warned"` // Good saat peringatan macet dikirim; -1 = belum pernah
}

type Reporter struct {
	Dir   string
	Hours notify.Hours
	Zone  *time.Location
	Send  func(string)
	Now   func() time.Time
}

// Run memeriksa hasil baru sampai ctx selesai. Pesannya menunggu jam pengiriman.
func (r Reporter) Run(ctx context.Context) {
	path := filepath.Join(r.Dir, "maju", "terkirim.json")
	st := state{Warned: -1}
	err := atomicfile.ReadJSON(path, &st)
	started := errors.Is(err, os.ErrNotExist)
	if err != nil && !started {
		log.Printf("uji berjalan: catatan kiriman tidak terbaca: %v", err)
		st = state{Warned: -1}
	}
	for {
		if !r.Hours.Quiet(r.Now()) {
			before := st
			msg := r.next(&st)
			if started && msg == "" {
				msg = r.hello()
			}
			if started || st != before {
				// Disimpan dulu: pesan yang hilang lebih baik daripada terkirim berulang.
				err := os.MkdirAll(filepath.Dir(path), 0o700)
				if err == nil {
					err = atomicfile.WriteJSON(path, st)
				}
				if err != nil {
					log.Printf("uji berjalan: %v", err)
				}
				started = false
			}
			if msg != "" {
				r.Send(msg)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(every):
		}
	}
}

func (r Reporter) hello() string {
	return fmt.Sprintf("🧪 <b>Uji berjalan 2027 aktif</b>\nServer akan menilai kandidat penguatan agen tiap Jumat pada data baru, tanpa mengubah cara bot "+
		"membeli atau menjual.\nLaporan pertama: %s.", r.date(First))
}

var months = [...]string{"Januari", "Februari", "Maret", "April", "Mei", "Juni", "Juli", "Agustus", "September", "Oktober", "November", "Desember"}

func (r Reporter) date(t time.Time) string {
	t = t.In(r.Zone)
	return fmt.Sprintf("%d %s %d sekitar %s", t.Day(), months[t.Month()-1], t.Year(), t.Format("15.04 MST"))
}

// next mengembalikan pesan untuk hasil yang belum dikirim, atau kosong.
func (r Reporter) next(st *state) string {
	var v result
	if err := atomicfile.ReadJSON(filepath.Join(r.Dir, "maju", "terkini.json"), &v); err != nil && !errors.Is(err, os.ErrNotExist) {
		v = result{} // file rusak ditangani sebagai laporan yang tidak datang
	}
	if v.Waktu > st.Seen {
		st.Seen = v.Waktu
		if v.Galat != "" {
			if st.Error == v.Galat {
				return "" // gangguan yang sama sudah diberitahukan kemarin
			}
			st.Error = v.Galat
			return "⚠️ <b>Uji berjalan belum berhasil</b>\n" + html.EscapeString(notify.Clip(v.Galat, 200)) + "\nDicoba lagi besok. Bot tetap berjalan seperti biasa."
		}
		st.Good, st.Error = v.Waktu, ""
		return r.report(v)
	}
	due := First.Add(24 * time.Hour)
	if st.Good > 0 {
		due = time.Unix(st.Good, 0).Add(overdue)
	}
	if r.Now().After(due) && st.Warned != st.Good && st.Error == "" {
		st.Warned = st.Good
		return "⚠️ <b>Laporan uji berjalan tidak datang</b>\nProses ujinya mungkin terhenti di server. Bot tetap berjalan seperti biasa."
	}
	return ""
}

func (r Reporter) report(v result) string {
	var b strings.Builder
	until := time.Unix(v.Sampai, 0).In(r.Zone)
	fmt.Fprintf(&b, "🧪 <b>Uji berjalan 2027, minggu ke-%d</b>\n<i>Simulasi sejak 1 Januari sampai %d %s</i>\n\n", v.Minggu, until.Day(), months[until.Month()-1])
	best := math.Inf(-1)
	for _, c := range v.Calon {
		best = math.Max(best, c.Hasil)
	}
	for _, c := range v.Calon {
		mark := "▫️"
		if c.Hasil == best && best > 0 {
			mark = "🏆"
		}
		fmt.Fprintf(&b, "%s %s\n      <b>%s%%</b>, penurunan terdalam %s%%\n", mark, html.EscapeString(c.Nama), number(c.Hasil, true), number(c.Drawdown, false))
	}
	if v.Kesimpulan != "" {
		b.WriteString("\n" + html.EscapeString(v.Kesimpulan))
	}
	return strings.TrimSpace(b.String())
}

func number(v float64, sign bool) string {
	f := "%.1f"
	if sign {
		f = "%+.1f"
	}
	s := fmt.Sprintf(f, v)
	if s == "-0.0" || s == "+0.0" {
		s = "0.0"
	}
	return strings.Replace(s, ".", ",", 1)
}
