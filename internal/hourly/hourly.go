// Package hourly mengirim laporan tiap jam: perkembangan belajar model, perkiraan satu jam ke
// depan, dan apakah perkiraan sebelumnya benar. Laporan ini tidak memengaruhi beli atau jual.
package hourly

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"safe-mode/internal/advisor"
	"safe-mode/internal/atomicfile"
	"safe-mode/internal/history"
)

const (
	horizon = "1 jam"
	candle  = 15 * time.Minute
	early   = 90 * time.Second // candle terakhir baru diunduh semenit setelah tutup
	late    = 8 * time.Minute  // sesudah ini laporan dikirim dengan koin yang ada
	closed  = 12 * time.Minute // perkiraan yang dibuat lebih lambat sudah melihat sebagian hasilnya
	week    = 7 * 24 * time.Hour
)

type Model interface {
	Forecast(ctx context.Context, pairs []string) (advisor.Forecast, error)
	Status(ctx context.Context) (advisor.AgentStatus, error)
}

type Reporter struct {
	Model Model
	Dir   string
	Pairs []string
	Zone  *time.Location
	Send  func(string)
	Bot   func() string // satu baris keadaan bot; boleh kosong
	Now   func() time.Time
}

type guess struct {
	Pair  string  `json:"pair"`
	Price float64 `json:"price"`
	Lean  int     `json:"lean"` // 1 naik, -1 turun, 0 tidak condong
}

type tally struct {
	At    time.Time `json:"at"`
	Right int       `json:"right"`
	Wrong int       `json:"wrong"`
}

type state struct {
	Last    time.Time `json:"last"` // jam laporan terakhir
	Open    []guess   `json:"open"` // perkiraan yang dibuat pada Last
	Scores  []tally   `json:"scores"`
	Agent   int       `json:"agent_lessons"`
	Lessons int       `json:"forecast_lessons"`
}

// Run mengirim laporan sampai ctx selesai.
func (r Reporter) Run(ctx context.Context) {
	path := filepath.Join(r.Dir, "laporan-jam.json")
	var st state
	if err := atomicfile.ReadJSON(path, &st); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Printf("laporan per jam: catatan lama tidak terbaca, dimulai dari awal: %v", err)
		st = state{}
	}
	for {
		if msg := r.step(ctx, &st); msg != "" && ctx.Err() == nil {
			// Disimpan dulu: laporan yang hilang lebih baik daripada terkirim berulang.
			if err := atomicfile.WriteJSON(path, st); err != nil {
				log.Printf("laporan per jam: %v", err)
			}
			r.Send(msg)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(20 * time.Second):
		}
	}
}

// step mengembalikan laporan bila sudah waktunya dan datanya siap; selain itu kosong.
func (r Reporter) step(ctx context.Context, st *state) string {
	now := r.Now()
	hour := now.Truncate(time.Hour)
	age := now.Sub(hour)
	if !hour.After(st.Last) || age < early || age > closed {
		return ""
	}
	prices := r.prices(hour)
	if len(prices) < len(r.Pairs) && age < late {
		return ""
	}
	f, err := r.Model.Forecast(ctx, r.Pairs)
	if err != nil && age < late {
		return ""
	}
	agent, agentErr := r.Model.Status(ctx)

	var b strings.Builder
	fmt.Fprintf(&b, "Laporan %s\n", hour.In(r.Zone).Format("15.04 MST"))
	if r.Bot != nil {
		if s := r.Bot(); s != "" {
			b.WriteString(s + "\n")
		}
	}
	r.judge(&b, st, hour)
	open := r.predict(&b, f, err, prices, hour)
	learning(&b, st, f, err, agent, agentErr, r.Zone)

	st.Last, st.Open = hour, open
	return strings.TrimSpace(b.String())
}

// prices adalah harga tiap koin tepat pada t. Koin tanpa candle itu tidak ikut.
func (r Reporter) prices(t time.Time) map[string]float64 {
	out := map[string]float64{}
	for _, p := range r.Pairs {
		cs, err := history.Recent(r.Dir, p, int(candle/time.Minute))
		if err != nil {
			continue
		}
		for i := len(cs) - 1; i >= 0; i-- {
			if cs[i].Time.Equal(t.Add(-candle)) {
				out[p] = cs[i].Close
				break
			}
		}
	}
	return out
}

func (r Reporter) span(from time.Time) string {
	return from.In(r.Zone).Format("15.04") + "-" + from.Add(time.Hour).In(r.Zone).Format("15.04")
}

func (r Reporter) judge(b *strings.Builder, st *state, hour time.Time) {
	kept := st.Scores[:0]
	for _, t := range st.Scores {
		if hour.Sub(t.At) < week {
			kept = append(kept, t)
		}
	}
	st.Scores = kept
	if len(st.Open) > 0 {
		end := r.prices(st.Last.Add(time.Hour))
		t, lines := tally{At: st.Last}, []string{}
		for _, g := range st.Open {
			p, ok := end[g.Pair]
			if !ok || g.Price <= 0 {
				continue
			}
			move := (p/g.Price - 1) * 100
			mark, said := "➖", "tanpa arah"
			switch {
			case g.Lean == 0 || move == 0:
			case (move > 0) == (g.Lean > 0):
				mark = "✅"
				t.Right++
			default:
				mark = "❌"
				t.Wrong++
			}
			if g.Lean != 0 {
				said = "dikira " + word(g.Lean)
			}
			lines = append(lines, fmt.Sprintf("%s %s %s, hasilnya %s", mark, coin(g.Pair), said, change(move)))
		}
		fmt.Fprintf(b, "\nHASIL PERKIRAAN %s\n", r.span(st.Last))
		if len(lines) == 0 {
			b.WriteString("Belum bisa dinilai, harganya tidak lengkap.\n")
		} else {
			fmt.Fprintf(b, "%d benar, %d salah\n%s\n", t.Right, t.Wrong, strings.Join(lines, "\n"))
			st.Scores = append(st.Scores, t)
		}
	}
	for _, w := range []struct {
		name string
		span time.Duration
	}{{"24 jam", 24 * time.Hour}, {"7 hari", week}} {
		right, all := 0, 0
		for _, t := range st.Scores {
			if hour.Sub(t.At) <= w.span {
				right += t.Right
				all += t.Right + t.Wrong
			}
		}
		if all > 0 {
			fmt.Fprintf(b, "%s: %d dari %d benar (%.0f%%, tebakan acak 50%%)\n", w.name, right, all, 100*float64(right)/float64(all))
		}
	}
}

func (r Reporter) predict(b *strings.Builder, f advisor.Forecast, err error, prices map[string]float64, hour time.Time) []guess {
	fmt.Fprintf(b, "\nPERKIRAAN %s\n", r.span(hour))
	if err != nil {
		b.WriteString("Layanan model tidak menjawab.\n")
		return nil
	}
	var open []guess
	for _, c := range f.Coins {
		price, ok := prices[c.Pair]
		if !ok {
			continue // modelnya belum melihat candle terakhir koin ini
		}
		for _, o := range c.Outlook {
			if o.Horizon != horizon {
				continue
			}
			g := guess{Pair: c.Pair, Price: price}
			said := "tanpa arah"
			if o.Gain != o.Loss {
				g.Lean = 1
				if o.Loss > o.Gain {
					g.Lean = -1
				}
				said = "condong " + word(g.Lean)
			}
			open = append(open, g)
			fmt.Fprintf(b, "%s %s (naik %.0f%%, datar %.0f%%, turun %.0f%%)\n", coin(c.Pair), said, o.Gain*100, o.Flat*100, o.Loss*100)
		}
	}
	if len(open) == 0 {
		b.WriteString("Belum ada, data harga belum lengkap.\n")
	} else {
		fmt.Fprintf(b, "Datar = bergerak kurang dari %s%%, yaitu biaya beli dan jual.\n", comma(f.Cost, 2))
	}
	return open
}

func learning(b *strings.Builder, st *state, f advisor.Forecast, err error, a advisor.AgentStatus, agentErr error, zone *time.Location) {
	b.WriteString("\nBELAJAR\n")
	if agentErr != nil {
		b.WriteString("Agen beli/jual tidak menjawab.\n")
	} else {
		fmt.Fprintf(b, "Agen beli/jual: %d pelajaran%s, berikutnya %s. ", a.Lessons, since(a.Lessons, st.Agent), a.NextLesson.In(zone).Format("02/01 15.04"))
		if a.Approved {
			b.WriteString("Sudah lulus syarat uang sungguhan.\n")
		} else {
			b.WriteString("Belum lulus syarat uang sungguhan.\n")
		}
		if a.Error != "" {
			b.WriteString("Kendala agen: " + a.Error + "\n")
		}
		st.Agent = a.Lessons
	}
	if err != nil {
		return
	}
	fmt.Fprintf(b, "Model perkiraan: %d pelajaran%s.\n", f.Lessons, since(f.Lessons, st.Lessons))
	st.Lessons = f.Lessons
	if f.Error != "" {
		b.WriteString("Kendala model: " + f.Error + "\n")
	}
	for _, h := range f.Horizons {
		if h.Horizon != horizon {
			continue
		}
		verdict := "belum lebih baik dari tebakan acak"
		if h.Direction >= 0.52 {
			verdict = "sedikit lebih baik dari tebakan acak"
		}
		if h.Direction >= 0.55 {
			verdict = "lebih baik dari tebakan acak"
		}
		fmt.Fprintf(b, "Skor arah 1 jam: %s (acak 0,5), %s.\n", comma(h.Direction, 3), verdict)
	}
}

func since(now, before int) string {
	if before == 0 || now <= before {
		return ""
	}
	return fmt.Sprintf(" (+%d)", now-before)
}

func word(lean int) string {
	if lean > 0 {
		return "naik"
	}
	return "turun"
}

func change(p float64) string {
	switch s := comma(math.Abs(p), 2) + "%"; {
	case p > 0:
		return "naik " + s
	case p < 0:
		return "turun " + s
	}
	return "tetap"
}

func coin(pair string) string { return strings.ToUpper(strings.TrimSuffix(pair, "_idr")) }

func comma(v float64, digits int) string {
	return strings.Replace(fmt.Sprintf("%.*f", digits, v), ".", ",", 1)
}
