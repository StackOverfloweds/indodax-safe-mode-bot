package history

import (
	"bytes"
	"context"
	"os"
	"testing"
	"time"

	"safe-mode/internal/exchange"
)

type source struct{ limits []int }

func (s *source) Candles(_ context.Context, _ string, minutes, limit int) ([]exchange.Candle, error) {
	s.limits = append(s.limits, limit)
	step := time.Duration(minutes) * time.Minute
	out := make([]exchange.Candle, limit)
	for i := range out {
		at := time.Now().Truncate(step).Add(-step * time.Duration(limit-1-i))
		out[i] = exchange.Candle{Time: at, Open: 1.5, High: 2, Low: 1, Close: float64(at.Unix() % 97), Volume: 0.1}
	}
	return out, nil
}

func TestLoadUsesCache(t *testing.T) {
	dir, src, ctx := t.TempDir(), &source{}, context.Background()
	from := time.Now().Add(-1000 * time.Hour)
	a, err := Load(ctx, src, dir, "btc_idr", 60, from)
	if err != nil || len(a) < 998 {
		t.Fatalf("%d candle, %v", len(a), err)
	}
	if last := a[len(a)-1].Time; last.Add(time.Hour).After(time.Now()) {
		t.Error("candle berjalan ikut tersimpan")
	}
	b, err := Load(ctx, src, dir, "btc_idr", 60, from)
	if err != nil || len(b) != len(a) || b[0] != a[0] || b[len(b)-1] != a[len(a)-1] {
		t.Errorf("hasil cache berbeda: %d vs %d, %v", len(b), len(a), err)
	}
	if len(src.limits) != 1 {
		t.Errorf("diunduh %d kali", len(src.limits))
	}
	if c, _ := Load(ctx, src, dir, "btc_idr", 60, from.Add(-500*time.Hour)); len(c) < 1498 {
		t.Errorf("rentang lebih awal hanya %d candle", len(c))
	}
	// Candle baru ditambahkan di akhir file; baris yang terpotong diunduh lagi.
	path := Path(dir, "btc_idr", 60)
	full, _ := os.ReadFile(path)
	lines := bytes.SplitAfter(full, []byte("\n"))
	for name, cut := range map[string][]byte{
		"tiga candle hilang": bytes.Join(lines[:len(lines)-4], nil),
		"baris terpotong":    full[:len(full)-9],
		"ekor berisi nol":    append(bytes.Clone(full[:len(full)-200]), make([]byte, 200)...),
		"tengah rusak":       append(append(bytes.Join(lines[:500], nil), "0,0\n"...), bytes.Join(lines[500:], nil)...),
		"baris ganda":        append(bytes.Clone(full), lines[len(lines)-2]...),
	} {
		os.WriteFile(path, cut, 0o600)
		c, err := Load(ctx, src, dir, "btc_idr", 60, from)
		now, _ := os.ReadFile(path)
		if err != nil || len(c) != len(a) || c[len(c)-1] != a[len(a)-1] || (name != "baris ganda" && !bytes.Equal(now, full)) {
			t.Errorf("%s: %d candle, %v", name, len(c), err)
		}
	}
	for _, head := range []string{"", "\x00\x00\x00\n", "1,2,3,4,5,6\n"} {
		os.WriteFile(path, []byte(head), 0o600)
		if _, err := Load(ctx, src, dir, "btc_idr", 60, from); err == nil {
			t.Errorf("baris pertama %q diterima", head)
		}
	}
}
