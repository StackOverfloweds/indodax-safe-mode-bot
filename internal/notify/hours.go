package notify

import (
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Hours adalah jam pengiriman pesan, From sampai sebelum To. Nilai kosong berarti selalu.
type Hours struct {
	From, To int
	Zone     *time.Location
}

// Quiet melaporkan apakah t di luar jam pengiriman.
func (h Hours) Quiet(t time.Time) bool {
	if h.To == 0 {
		return false
	}
	n := t.In(h.Zone).Hour()
	return n < h.From || n >= h.To
}

// Opening adalah awal jam pengiriman pada hari t.
func (h Hours) Opening(t time.Time) time.Time {
	if h.To == 0 {
		return time.Time{}
	}
	t = t.In(h.Zone)
	return time.Date(t.Year(), t.Month(), t.Day(), h.From, 0, 0, 0, h.Zone)
}

// Event adalah pesan yang ditahan karena di luar jam pengiriman.
type Event struct {
	At   time.Time `json:"at"`
	Text string    `json:"text"` // HTML Telegram
}

// Night mencatat pesan yang ditahan di disk. Bot dan pemantaunya menulis ke file yang sama.
type Night struct{ path string }

func NewNight(dir string) Night { return Night{filepath.Join(dir, "pesan-malam.jsonl")} }

func (n Night) Add(events ...Event) error {
	f, err := os.OpenFile(n.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	for _, e := range events {
		line, _ := json.Marshal(e)
		if _, err = f.Write(append(line, '\n')); err != nil {
			break
		}
	}
	return errors.Join(err, f.Close())
}

// Take mengambil lalu menghapus catatan. File dipindahkan dulu agar tidak terkirim dua kali.
func (n Night) Take() []Event {
	tmp := fmt.Sprintf("%s.%d", n.path, os.Getpid())
	if os.Rename(n.path, tmp) != nil {
		return nil
	}
	defer os.Remove(tmp)
	data, _ := os.ReadFile(tmp)
	var out []Event
	for _, line := range strings.Split(string(data), "\n") {
		var e Event
		if json.Unmarshal([]byte(line), &e) == nil {
			out = append(out, e)
		}
	}
	return out
}

var tags = regexp.MustCompile(`<[^>]*>`)

// plain membuang format untuk pesan yang ditolak karena formatnya.
func plain(s string) string { return html.UnescapeString(tags.ReplaceAllString(s, "")) }

// Clip memotong teks tanpa memotong huruf.
func Clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

// List merangkum kejadian, satu baris masing-masing, yang terbaru di bawah.
func List(events []Event, zone *time.Location) string {
	const most = 12
	var b strings.Builder
	if extra := len(events) - most; extra > 0 {
		fmt.Fprintf(&b, "<i>%d kejadian lebih awal tidak ditampilkan</i>\n", extra)
		events = events[extra:]
	}
	for _, e := range events {
		text := Clip(strings.Join(strings.Fields(strings.ReplaceAll(plain(e.Text), "\n", " ")), " "), 150)
		fmt.Fprintf(&b, "<b>%s</b> %s\n", e.At.In(zone).Format("15.04"), html.EscapeString(text))
	}
	return b.String()
}
