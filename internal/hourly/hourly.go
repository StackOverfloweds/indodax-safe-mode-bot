// Package hourly mengirim laporan tiap jam: perkembangan belajar model, perkiraan satu jam ke
// depan, dan apakah perkiraan sebelumnya benar. Di luar jam pengiriman perkiraan tetap dibuat dan
// dinilai, lalu dirangkum di laporan pertama pagi. Laporan ini tidak memengaruhi beli atau jual.
package hourly

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"html"
	"log"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"safe-mode/internal/advisor"
	"safe-mode/internal/atomicfile"
	"safe-mode/internal/history"
	"safe-mode/internal/notify"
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
	Hours notify.Hours
	Night func() []notify.Event // mengambil kejadian yang ditahan semalam; boleh nil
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
	Last    time.Time `json:"last"` // jam terakhir yang diproses
	Sent    time.Time `json:"sent"` // jam laporan terakhir yang dikirim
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
		if msg, done := r.step(ctx, &st); done && ctx.Err() == nil {
			// Disimpan dulu: laporan yang hilang lebih baik daripada terkirim berulang.
			if err := atomicfile.WriteJSON(path, st); err != nil {
				log.Printf("laporan per jam: %v", err)
			}
			if msg != "" {
				r.Send(msg)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(20 * time.Second):
		}
	}
}

// step memproses satu jam bila sudah waktunya dan datanya siap. Pesannya kosong di luar jam pengiriman.
func (r Reporter) step(ctx context.Context, st *state) (msg string, done bool) {
	now := r.Now()
	hour := now.Truncate(time.Hour)
	age := now.Sub(hour)
	if !hour.After(st.Last) || age < early || age > closed {
		return "", false
	}
	prices := r.prices(hour)
	if len(prices) < len(r.Pairs) && age < late {
		return "", false
	}
	f, err := r.Model.Forecast(ctx, r.Pairs)
	if err != nil && age < late {
		return "", false
	}
	agent, agentErr := r.Model.Status(ctx)

	if st.Sent.IsZero() {
		st.Sent = st.Last // catatan dari versi yang selalu mengirim
	}
	recap := !r.Hours.Quiet(now) && !st.Sent.IsZero() && st.Sent.Before(r.Hours.Opening(hour))
	from := st.Sent

	var b strings.Builder
	clock := hour.In(r.Zone)
	if recap {
		fmt.Fprintf(&b, "🌅 <b>Selamat pagi! Rekap semalam</b>\n<i>%s sampai %s</i>\n", from.In(r.Zone).Format("02/01 15.04"), clock.Format("02/01 15.04 MST"))
	} else {
		fmt.Fprintf(&b, "%s <b>Laporan %s</b>\n", sky(clock.Hour()), clock.Format("15.04 MST"))
	}
	if r.Bot != nil {
		if s := r.Bot(); s != "" {
			b.WriteString(s + "\n")
		}
	}
	last, lines := r.judge(st, hour)
	if recap {
		r.recap(&b, st, from, hour, prices)
	} else if last != nil {
		result(&b, *last, lines, r.span(last.At))
	}
	totals(&b, st, hour)
	open := r.predict(&b, f, err, prices, hour)
	st.Last, st.Open = hour, open
	if r.Hours.Quiet(now) {
		return "", true // perkembangan belajar dihitung sejak laporan yang terakhir dikirim
	}
	learning(&b, st, f, err, agent, agentErr, r.Zone)
	st.Sent = hour
	return strings.TrimSpace(b.String()), true
}

func sky(hour int) string {
	switch {
	case hour < 11:
		return "☀️"
	case hour < 15:
		return "🌤"
	case hour < 18:
		return "🌇"
	}
	return "🌙"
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

// judge menilai perkiraan sebelumnya; nil bila tidak ada yang bisa dinilai.
func (r Reporter) judge(st *state, hour time.Time) (*tally, []string) {
	kept := st.Scores[:0]
	for _, t := range st.Scores {
		if hour.Sub(t.At) < week {
			kept = append(kept, t)
		}
	}
	st.Scores = kept
	if len(st.Open) == 0 {
		return nil, nil
	}
	end := r.prices(st.Last.Add(time.Hour))
	t, lines := tally{At: st.Last}, []string{}
	for _, g := range st.Open {
		p, ok := end[g.Pair]
		if !ok || g.Price <= 0 {
			continue
		}
		move := (p/g.Price - 1) * 100
		mark := "➖"
		switch {
		case g.Lean == 0 || move == 0:
		case (move > 0) == (g.Lean > 0):
			mark = "✅"
			t.Right++
		default:
			mark = "❌"
			t.Wrong++
		}
		lines = append(lines, fmt.Sprintf("%s %-6s %-5s ➜ %s", mark, coin(g.Pair), word(g.Lean), change(move)))
	}
	if len(lines) > 0 {
		st.Scores = append(st.Scores, t)
	}
	return &t, lines
}

func result(b *strings.Builder, t tally, lines []string, span string) {
	fmt.Fprintf(b, "\n🎯 <b>Hasil %s</b>\n", span)
	if len(lines) == 0 {
		b.WriteString("Belum bisa dinilai, harganya tidak lengkap.\n")
		return
	}
	if all := t.Right + t.Wrong; all > 0 {
		mood := "⚖️ Seimbang"
		switch share := float64(t.Right) / float64(all); {
		case t.Wrong == 0:
			mood = "🏆 Semua benar"
		case share >= 0.65:
			mood = "🔥 Banyak yang benar"
		case share <= 0.35:
			mood = "🥶 Banyak yang meleset"
		}
		fmt.Fprintf(b, "%s: %d benar, %d salah\n", mood, t.Right, t.Wrong)
	}
	fmt.Fprintf(b, "<pre>  Koin   Dikira  Hasilnya\n%s</pre>\n", strings.Join(lines, "\n"))
}

// recap merangkum semua yang terjadi sejak laporan terakhir yang dikirim.
func (r Reporter) recap(b *strings.Builder, st *state, from, hour time.Time, prices map[string]float64) {
	var events []notify.Event
	if r.Night != nil {
		events = r.Night()
	}
	b.WriteString("\n🔔 <b>Kejadian</b>\n")
	if len(events) == 0 {
		b.WriteString("Tenang, tidak ada transaksi atau masalah.\n")
	} else {
		b.WriteString(notify.List(events, r.Zone))
	}
	right, all, rows := 0, 0, []string{}
	for _, t := range st.Scores {
		if n := t.Right + t.Wrong; !t.At.Before(from) && n > 0 {
			right += t.Right
			all += n
			rows = append(rows, fmt.Sprintf("%s  %2d benar %2d salah", r.span(t.At), t.Right, t.Wrong))
		}
	}
	b.WriteString("\n🎯 <b>Perkiraan semalam</b>\n")
	if all == 0 {
		b.WriteString("Tidak ada yang bisa dinilai.\n")
	} else {
		if extra := len(rows) - 14; extra > 0 {
			rows = rows[extra:]
		}
		fmt.Fprintf(b, "%s %d dari %d benar\n<pre>%s</pre>\n", bar(right, all), right, all, strings.Join(rows, "\n"))
	}
	type mover struct {
		pair string
		move float64
	}
	var moves []mover
	before := r.prices(from)
	for _, p := range r.Pairs {
		if a, z := before[p], prices[p]; a > 0 && z > 0 {
			moves = append(moves, mover{p, (z/a - 1) * 100})
		}
	}
	if len(moves) == 0 {
		return
	}
	slices.SortStableFunc(moves, func(x, y mover) int { return cmp.Compare(y.move, x.move) })
	b.WriteString("\n💹 <b>Harga semalam</b>\n<pre>")
	for i, m := range moves {
		if i > 0 {
			b.WriteString("\n")
		}
		fmt.Fprintf(b, "%-6s %s", coin(m.pair), change(m.move))
	}
	b.WriteString("</pre>\n")
}

func totals(b *strings.Builder, st *state, hour time.Time) {
	var lines string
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
			lines += fmt.Sprintf("%s %s: %.0f%% dari %d\n", bar(right, all), w.name, 100*float64(right)/float64(all), all)
		}
	}
	if lines != "" {
		b.WriteString("\n📏 <b>Ketepatan arah</b> <i>(tebakan acak 50%)</i>\n" + lines)
	}
}

func bar(part, all int) string {
	n := (part*10 + all/2) / all
	return strings.Repeat("▰", n) + strings.Repeat("▱", 10-n)
}

func (r Reporter) predict(b *strings.Builder, f advisor.Forecast, err error, prices map[string]float64, hour time.Time) []guess {
	fmt.Fprintf(b, "\n🔮 <b>Perkiraan %s</b>\n", r.span(hour))
	if err != nil {
		b.WriteString("Layanan model tidak menjawab.\n")
		return nil
	}
	var open []guess
	var rows []string
	up, down, wild, wildest := 0, 0, 0.0, ""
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
			switch {
			case o.Gain > o.Loss:
				g.Lean = 1
				up++
			case o.Loss > o.Gain:
				g.Lean = -1
				down++
			}
			if big := o.Gain + o.Loss; big > wild {
				wild, wildest = big, coin(c.Pair)
			}
			open = append(open, g)
			rows = append(rows, fmt.Sprintf("%-6s %-6s %3.0f%% %3.0f%% %3.0f%%", coin(c.Pair), word(g.Lean), o.Gain*100, o.Flat*100, o.Loss*100))
		}
	}
	if len(open) == 0 {
		b.WriteString("Belum ada, data harga belum lengkap.\n")
		return nil
	}
	mood := fmt.Sprintf("↕️ Terbagi: %d condong naik, %d condong turun", up, down)
	switch len(open) {
	case up:
		mood = "📈 Semua condong naik"
	case down:
		mood = "📉 Semua condong turun"
	}
	fmt.Fprintf(b, "%s\n", mood)
	if wildest != "" {
		fmt.Fprintf(b, "⚡ Paling mungkin bergerak besar: <b>%s</b> (%.0f%%)\n", wildest, wild*100)
	}
	fmt.Fprintf(b, "<pre>Koin   Arah   Naik Datar Turun\n%s</pre>\n<i>Datar = bergerak kurang dari %s%% (biaya beli dan jual)</i>\n",
		strings.Join(rows, "\n"), comma(f.Cost, 2))
	return open
}

func learning(b *strings.Builder, st *state, f advisor.Forecast, err error, a advisor.AgentStatus, agentErr error, zone *time.Location) {
	b.WriteString("\n🧠 <b>Belajar</b>\n")
	if agentErr != nil {
		b.WriteString("Agen beli/jual tidak menjawab.\n")
	} else {
		fmt.Fprintf(b, "• Agen beli/jual: <b>%d</b> pelajaran%s, berikutnya %s\n", a.Lessons, since(a.Lessons, st.Agent), a.NextLesson.In(zone).Format("02/01 15.04"))
		if a.Approved {
			b.WriteString("• ✅ Sudah lulus syarat uang sungguhan\n")
		} else {
			b.WriteString("• ⏳ Belum lulus syarat uang sungguhan\n")
		}
		if a.Error != "" {
			b.WriteString("• ⚠️ Kendala agen: " + trouble(a.Error) + "\n")
		}
		st.Agent = a.Lessons
	}
	if err != nil {
		return
	}
	fmt.Fprintf(b, "• Model perkiraan: <b>%d</b> pelajaran%s\n", f.Lessons, since(f.Lessons, st.Lessons))
	st.Lessons = f.Lessons
	if f.Error != "" {
		b.WriteString("• ⚠️ Kendala model: " + trouble(f.Error) + "\n")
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
		fmt.Fprintf(b, "• Skor arah 1 jam: %s (acak 0,5), %s\n", comma(h.Direction, 3), verdict)
	}
}

func trouble(s string) string { return html.EscapeString(notify.Clip(s, 200)) }

func since(now, before int) string {
	if before == 0 || now <= before {
		return ""
	}
	return fmt.Sprintf(" (+%d 🆕)", now-before)
}

func word(lean int) string {
	switch {
	case lean > 0:
		return "naik"
	case lean < 0:
		return "turun"
	}
	return "-"
}

func change(p float64) string {
	switch s := comma(math.Abs(p), 2) + "%"; {
	case p > 0:
		return "▲ " + s
	case p < 0:
		return "▼ " + s
	}
	return "• tetap"
}

func coin(pair string) string { return strings.ToUpper(strings.TrimSuffix(pair, "_idr")) }

func comma(v float64, digits int) string {
	return strings.Replace(fmt.Sprintf("%.*f", digits, v), ".", ",", 1)
}
