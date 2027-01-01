package forward

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"safe-mode/internal/notify"
)

var wita = time.FixedZone("WITA", 8*3600)

func setup(t *testing.T) (*Reporter, *time.Time, func(string)) {
	now := First.Add(-48 * time.Hour)
	r := &Reporter{Dir: t.TempDir(), Zone: wita, Hours: notify.Hours{From: 7, To: 22, Zone: wita}, Now: func() time.Time { return now }}
	return r, &now, func(s string) {
		t.Helper()
		path := filepath.Join(r.Dir, "maju", "terkini.json")
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestReportOnce(t *testing.T) {
	r, now, put := setup(t)
	st := &state{Warned: -1}
	if got := r.next(st); got != "" {
		t.Fatalf("belum ada hasil: %s", got)
	}
	*now = First
	put(`{"waktu":1799974800,"sampai":1799971200,"minggu":2,"galat":"","kesimpulan":"Masih terlalu dini.",
		"calon":[{"nama":"Strategi tren","hasil":0,"drawdown":0},{"nama":"Agen <VIX>","hasil":1.26,"drawdown":2.5},{"nama":"Agen","hasil":-3,"drawdown":4}]}`)
	got := r.next(st)
	for _, w := range []string{"minggu ke-2", "sampai 15 Januari", "🏆 Agen &lt;VIX&gt;", "+1,3%", "penurunan terdalam 2,5%", "-3,0%", "<b>0,0%</b>", "Masih terlalu dini."} {
		if !strings.Contains(got, w) {
			t.Errorf("tidak memuat %q:\n%s", w, got)
		}
	}
	if again := r.next(st); again != "" {
		t.Errorf("terkirim dua kali: %s", again)
	}
}

func TestFailureIsToldOnceUntilRecovered(t *testing.T) {
	r, now, put := setup(t)
	st := &state{Warned: -1}
	*now = First
	put(`{"waktu":1,"galat":"VIX gagal diunduh"}`)
	if got := r.next(st); !strings.Contains(got, "VIX gagal diunduh") {
		t.Fatalf("gangguan tidak dikirim: %q", got)
	}
	*now = now.Add(48 * time.Hour)
	put(`{"waktu":2,"galat":"VIX gagal diunduh"}`)
	if got := r.next(st); got != "" {
		t.Errorf("gangguan yang sama dikirim lagi: %s", got)
	}
	put(`{"waktu":3,"minggu":3}`)
	if got := r.next(st); !strings.Contains(got, "minggu ke-3") {
		t.Errorf("hasil setelah pulih tidak dikirim: %q", got)
	}
	put(`{"waktu":4,"galat":"VIX gagal diunduh"}`)
	if got := r.next(st); got == "" {
		t.Error("gangguan baru setelah pulih harus dikirim")
	}
}

func TestSilentDeathIsNoticed(t *testing.T) {
	r, now, put := setup(t)
	st := &state{Warned: -1}
	*now = First.Add(23 * time.Hour)
	if got := r.next(st); got != "" {
		t.Fatalf("terlalu cepat: %s", got)
	}
	*now = First.Add(25 * time.Hour)
	if got := r.next(st); !strings.Contains(got, "tidak datang") {
		t.Fatalf("laporan pertama yang hilang tidak diberitahukan: %q", got)
	}
	if got := r.next(st); got != "" {
		t.Errorf("peringatan berulang: %s", got)
	}
	put(`{"waktu":1800061200,"minggu":2}`)
	r.next(st)
	*now = time.Unix(1800061200, 0).Add(8 * 24 * time.Hour)
	if got := r.next(st); got != "" {
		t.Errorf("seminggu lebih sehari masih wajar: %s", got)
	}
	*now = now.Add(48 * time.Hour)
	if got := r.next(st); !strings.Contains(got, "tidak datang") {
		t.Errorf("macet setelah laporan pertama tidak diberitahukan: %q", got)
	}
}

func TestRunGreetsOnceAndKeepsQuietHours(t *testing.T) {
	r, now, _ := setup(t)
	run := func() (got []string) {
		r.Send = func(s string) { got = append(got, s) }
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		r.Run(ctx) // satu putaran
		return got
	}
	*now = time.Date(2027, 1, 2, 3, 0, 0, 0, wita)
	if got := run(); len(got) != 0 {
		t.Fatalf("terkirim di jam tenang: %v", got)
	}
	*now = now.Add(5 * time.Hour)
	if got := run(); len(got) != 1 || !strings.Contains(got[0], "15 Januari 2027 sekitar 09.00 WITA") {
		t.Fatalf("salam pembuka: %v", got)
	}
	if got := run(); len(got) != 0 {
		t.Errorf("salam terkirim lagi setelah restart: %v", got)
	}
}
