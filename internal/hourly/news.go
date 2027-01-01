package hourly

import (
	"fmt"
	"html"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"safe-mode/internal/atomicfile"
	"safe-mode/internal/notify"
)

const (
	loud       = 0.5 // skor terendah agar berita ditampilkan
	newsMax    = 2   // per laporan
	newsStale  = 2 * time.Hour
	newsMemory = 40 // berita yang diingat agar tidak dikirim dua kali
)

// news menambahkan berita paling ramai yang belum pernah dikirim. Filenya ditulis
// prediction_service/berita.py; tanpa file itu laporan tetap berjalan.
func (r Reporter) news(b *strings.Builder, st *state, now time.Time) {
	var f struct {
		Waktu    int64
		Kejadian []struct {
			Skor   float64
			Judul  string
			Tautan string
			Sumber []string
		}
	}
	if err := atomicfile.ReadJSON(filepath.Join(r.Dir, "berita", "terkini.json"), &f); err != nil {
		if !os.IsNotExist(err) {
			log.Printf("laporan per jam: berita tidak terbaca: %v", err)
		}
		return
	}
	if now.Sub(time.Unix(f.Waktu, 0)) > newsStale {
		return
	}
	n := 0
	for _, e := range f.Kejadian {
		if n == newsMax || e.Skor < loud || e.Judul == "" || slices.Contains(st.News, e.Tautan) {
			continue
		}
		if n == 0 {
			b.WriteString("\n📰 <b>Berita ramai</b> <i>(tidak memengaruhi beli atau jual)</i>\n")
		}
		fmt.Fprintf(b, "• %s <i>%s</i>\n", html.EscapeString(notify.Clip(e.Judul, 140)), html.EscapeString(strings.Join(e.Sumber, ", ")))
		st.News = append(st.News, e.Tautan)
		n++
	}
	st.News = st.News[max(0, len(st.News)-newsMemory):]
}
