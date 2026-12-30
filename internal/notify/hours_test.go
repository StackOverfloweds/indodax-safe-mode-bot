package notify

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

var wita = time.FixedZone("WITA", 8*3600)

func TestHours(t *testing.T) {
	h := Hours{7, 20, wita}
	for clock, quiet := range map[string]bool{"06:59": true, "07:00": false, "19:59": false, "20:00": true, "23:30": true, "00:00": true} {
		at, _ := time.ParseInLocation("2006-01-02 15:04", "2026-12-30 "+clock, wita)
		if h.Quiet(at.UTC()) != quiet {
			t.Errorf("%s: senyap seharusnya %v", clock, quiet)
		}
	}
	if (Hours{}).Quiet(time.Now()) {
		t.Error("tanpa pengaturan seharusnya selalu mengirim")
	}
}

func TestHeldUntilMorning(t *testing.T) {
	sent := []string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m struct {
			Text string `json:"text"`
			Mode string `json:"parse_mode"`
		}
		_ = json.NewDecoder(r.Body).Decode(&m)
		if m.Mode == "HTML" && strings.Contains(m.Text, "rusak") {
			w.WriteHeader(400)
			_, _ = w.Write([]byte(`{"description":"Bad Request: can't parse entities: x"}`))
			return
		}
		sent = append(sent, m.Mode+":"+m.Text)
	}))
	defer srv.Close()
	dir, now := t.TempDir(), time.Date(2026, 12, 30, 23, 0, 0, 0, wita)
	b := NewTelegram(srv.URL, "x", "1").During(Hours{7, 20, wita}, NewNight(dir))
	b.now = func() time.Time { return now }
	b.Notify("<b>BELI</b>\nbtc")
	b.Urgent("<b>DARURAT</b>")
	if err := b.Send(context.Background(), "<b>BAHAYA</b> &lt;x&gt;"); err != nil {
		t.Fatal(err)
	}
	b.Close(context.Background())
	if len(sent) != 1 || sent[0] != "HTML:<b>DARURAT</b>" {
		t.Fatalf("terkirim malam hari: %q", sent)
	}
	sent = nil
	got := NewNight(dir).Take() // proses lain membaca catatan yang sama
	if len(got) != 3 || len(NewNight(dir).Take()) != 0 {
		t.Fatalf("%+v", got)
	}
	if s := List(got, wita); strings.Count(s, "\n") != 3 || !strings.Contains(s, "DARURAT") || !strings.Contains(s, "<b>23.00</b> BELI btc\n") || !strings.Contains(s, "BAHAYA &lt;x&gt;") {
		t.Errorf("%q", s)
	}
	now = now.Add(9 * time.Hour)
	if err := b.Send(context.Background(), "<b>rusak &amp; jelek"); err != nil {
		t.Fatal(err)
	}
	if len(sent) != 1 || sent[0] != ":rusak & jelek" {
		t.Errorf("pesan yang formatnya ditolak hilang: %q", sent)
	}
}

func TestListIsShort(t *testing.T) {
	var many []Event
	for range 40 {
		many = append(many, Event{time.Now(), strings.Repeat("panjang & ", 90)})
	}
	if s := plain(List(many, wita)); len([]rune(s)) > 2200 || !strings.Contains(s, "28 kejadian lebih awal") {
		t.Errorf("%d huruf", len([]rune(s)))
	}
}
