package hourly

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"safe-mode/internal/advisor"
	"safe-mode/internal/history"
	"safe-mode/internal/notify"
)

type fake struct {
	f   advisor.Forecast
	a   advisor.AgentStatus
	err error
}

func (m *fake) Forecast(context.Context, []string) (advisor.Forecast, error) { return m.f, m.err }
func (m *fake) Status(context.Context) (advisor.AgentStatus, error)          { return m.a, m.err }

var ten = time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)

func chance(pair string, gain, loss float64) advisor.CoinChances {
	return advisor.CoinChances{Pair: pair, Outlook: []advisor.Chance{{Horizon: "15 menit", Gain: 1},
		{Horizon: "1 jam", Gain: gain, Flat: 1 - gain - loss, Loss: loss}}}
}

// put menulis harga penutupan pada setiap jam mulai pukul sepuluh.
func put(t *testing.T, dir, pair string, prices ...float64) {
	t.Helper()
	s := "since,0\n"
	for i, p := range prices {
		s += fmt.Sprintf("%d,1,1,1,%g,1\n", ten.Add(time.Duration(i)*time.Hour-candle).Unix(), p)
	}
	path := history.Path(dir, pair, 15)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestReport(t *testing.T) {
	dir, now := t.TempDir(), ten.Add(2*time.Minute)
	m := &fake{f: advisor.Forecast{Cost: 0.81, Lessons: 846, Coins: []advisor.CoinChances{
		chance("btc_idr", 0.1, 0.08), chance("eth_idr", 0.09, 0.12), chance("trx_idr", 0.05, 0.05)},
		Horizons: []advisor.Record{{Horizon: "1 jam", Direction: 0.495}}},
		a: advisor.AgentStatus{Lessons: 208, NextLesson: ten.Add(100 * time.Hour)}}
	r := Reporter{Model: m, Dir: dir, Pairs: []string{"btc_idr", "eth_idr", "trx_idr"}, Zone: time.FixedZone("WITA", 8*3600),
		Bot: func() string { return "Bot: aman" }, Now: func() time.Time { return now }}
	st := &state{}
	step := func() string { msg, _ := r.step(context.Background(), st); return msg }
	has := func(msg string, want ...string) {
		t.Helper()
		for _, w := range want {
			if !strings.Contains(msg, w) {
				t.Errorf("tidak memuat %q:\n%s", w, msg)
			}
		}
	}

	put(t, dir, "btc_idr", 100)
	put(t, dir, "eth_idr", 100)
	if msg := step(); msg != "" {
		t.Fatalf("dikirim sebelum semua koin siap:\n%s", msg)
	}
	put(t, dir, "trx_idr", 100)
	first := step()
	has(first, "🌙 <b>Laporan 18.00 WITA</b>\nBot: aman", "Perkiraan 18.00-19.00", "Terbagi: 1 condong naik, 1 condong turun", "BTC    naik    10%  82%   8%", "ETH    turun ",
		"TRX    - ", "bergerak besar: <b>ETH</b> (21%)", "<b>208</b> pelajaran, berikutnya", "Belum lulus", "0,495 (acak 0,5), belum lebih baik")
	if strings.Contains(first, "Hasil ") {
		t.Errorf("menilai perkiraan yang belum ada:\n%s", first)
	}
	if step() != "" {
		t.Error("laporan jam yang sama terkirim dua kali")
	}

	put(t, dir, "btc_idr", 100, 101.5)
	put(t, dir, "eth_idr", 100, 100.2)
	put(t, dir, "trx_idr", 100, 99)
	now, m.f.Lessons = now.Add(time.Hour), 847
	has(step(), "Hasil 18.00-19.00</b>\n⚖️ Seimbang: 1 benar, 1 salah", "✅ BTC    naik  ➜ ▲ 1,50%", "❌ ETH    turun ➜ ▲ 0,20%",
		"➖ TRX    -     ➜ ▼ 1,00%", "▰▰▰▰▰▱▱▱▱▱ 24 jam: 50% dari 2", "Perkiraan 19.00-20.00", "<b>847</b> pelajaran (+1 🆕)")

	// Bot mati dua jam: perkiraan lama tetap dinilai pada jam yang dijanjikan, bukan harga sekarang.
	put(t, dir, "btc_idr", 100, 100, 90, 200, 200)
	put(t, dir, "eth_idr", 100, 100, 90, 200, 200)
	now = ten.Add(4*time.Hour + 30*time.Minute)
	if step() != "" {
		t.Error("membuat perkiraan setelah jamnya berjalan lama")
	}
	now = ten.Add(4*time.Hour + 9*time.Minute) // TRX tidak punya candle: tidak ditunggu selamanya
	msg := step()
	has(msg, "Hasil 19.00-20.00", "1 benar, 1 salah", "❌ BTC    naik  ➜ ▼ 11,", "Perkiraan 22.00-23.00")
	if strings.Contains(msg, "TRX") {
		t.Errorf("koin tanpa harga ikut dilaporkan:\n%s", msg)
	}

	m.err, now = errors.New("mati"), ten.Add(5*time.Hour+3*time.Minute)
	if step() != "" {
		t.Error("tidak menunggu layanan yang belum menjawab")
	}
	now = ten.Add(5*time.Hour + 9*time.Minute)
	has(step(), "Layanan model tidak menjawab", "Agen beli/jual tidak menjawab", "Belum bisa dinilai")
	if len(st.Open) != 0 {
		t.Error("menyimpan perkiraan yang tidak ada")
	}
}

func TestNightIsSilentThenRecapped(t *testing.T) {
	wita := time.FixedZone("WITA", 8*3600)
	dir, now := t.TempDir(), time.Time{}
	m := &fake{f: advisor.Forecast{Cost: 0.81, Lessons: 846, Coins: []advisor.CoinChances{chance("btc_idr", 0.1, 0.08), chance("eth_idr", 0.09, 0.12)}},
		a: advisor.AgentStatus{Lessons: 208, NextLesson: ten.Add(100 * time.Hour), Error: "a < b"}}
	taken := 0
	r := Reporter{Model: m, Dir: dir, Pairs: []string{"btc_idr", "eth_idr"}, Zone: wita, Hours: notify.Hours{From: 7, To: 20, Zone: wita},
		Night: func() []notify.Event {
			taken++
			return []notify.Event{{At: ten.Add(5 * time.Hour), Text: "🟢 <b>BELI BTC</b>\n📦 Jumlah 1"}}
		}, Now: func() time.Time { return now }}
	up := []float64{} // naik 1% tiap jam: BTC selalu benar, ETH selalu salah
	for p := 100.0; len(up) < 20; p *= 1.01 {
		up = append(up, p)
	}
	put(t, dir, "btc_idr", up...)
	put(t, dir, "eth_idr", up...)
	st := &state{Last: ten.Add(-time.Hour)} // catatan versi lama, tanpa jam kirim
	sent := map[string]string{}
	for h := range 16 { // 18.00 sampai 09.00
		now = ten.Add(time.Duration(h)*time.Hour + 2*time.Minute)
		if h == 6 {
			m.f.Lessons = 847 // belajar tengah malam harus tetap tampak di rekap
		}
		msg, done := r.step(context.Background(), st)
		if !done {
			t.Fatalf("jam ke-%d dilewati", h)
		}
		if msg != "" {
			sent[now.In(wita).Format("15")] = msg
		}
	}
	if len(sent) != 5 || taken != 1 { // 18, 19, 07, 08, 09
		t.Fatalf("%d laporan, rekap %d kali", len(sent), taken)
	}
	morning := sent["07"]
	for _, w := range []string{"Rekap semalam", "30/12 19.00 sampai 31/12 07.00 WITA", "<b>23.00</b> 🟢 BELI BTC 📦 Jumlah 1", "12 dari 24 benar",
		"19.00-20.00   1 benar  1 salah", "06.00-07.00 ", "BTC    ▲ 12,68%", "Perkiraan 07.00-08.00", "(+1 🆕)", "a &lt; b"} {
		if !strings.Contains(morning, w) {
			t.Errorf("rekap tidak memuat %q:\n%s", w, morning)
		}
	}
	if strings.Contains(sent["08"], "Rekap") || !strings.Contains(sent["08"], "Hasil 07.00-08.00") || !strings.Contains(sent["18"], "Laporan") {
		t.Errorf("laporan biasa:\n%s", sent["08"])
	}
	if n := len([]rune(morning)); n > 2500 {
		t.Errorf("rekap %d huruf", n)
	}
}

func TestScoresExpire(t *testing.T) {
	st := &state{Scores: []tally{{At: ten.Add(-8 * 24 * time.Hour), Right: 9}, {At: ten.Add(-48 * time.Hour), Right: 1, Wrong: 3}, {At: ten.Add(-time.Hour), Right: 2}}}
	var b strings.Builder
	Reporter{Zone: time.UTC}.judge(st, ten)
	totals(&b, st, ten)
	if s := b.String(); !strings.Contains(s, "24 jam: 100% dari 2") || !strings.Contains(s, "7 hari: 50% dari 6") || len(st.Scores) != 2 {
		t.Errorf("%s", s)
	}
}
