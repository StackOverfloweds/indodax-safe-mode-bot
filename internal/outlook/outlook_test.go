package outlook

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"safe-mode/internal/advisor"
	"safe-mode/internal/exchange"
	"safe-mode/internal/scan"
)

type fakeModel struct {
	scores map[string]float64
	asked  []string
	err    error
}

func (f *fakeModel) Forecast(_ context.Context, pairs []string) (advisor.Forecast, error) {
	f.asked = pairs
	var out advisor.Forecast
	for _, p := range pairs {
		if s, ok := f.scores[p]; ok {
			out.Coins = append(out.Coins, advisor.CoinChances{Pair: p, Outlook: []advisor.Chance{{Horizon: "4 jam", Flat: 1}, {Horizon: ranked, Gain: 0.4 + s, Loss: 0.4, Flat: 0.2 - s}}})
		}
	}
	return out, f.err
}

type fakeSource struct{ asked []string }

func (f *fakeSource) Candles(_ context.Context, pair string, _, _ int) ([]exchange.Candle, error) {
	f.asked = append(f.asked, pair)
	return nil, nil
}

func TestOrder(t *testing.T) {
	m := &fakeModel{scores: map[string]float64{"b_idr": 0.1, "c_idr": 0.05, "x_idr": 0.2, "y_idr": -0.1}}
	coins := func() scan.Result {
		return scan.Result{Coins: []scan.Coin{{Pair: "y_idr", Eligible: true}, {Pair: "sepi_idr"}, {Pair: "x_idr", Eligible: true}, {Pair: "a_idr", Eligible: true}}}
	}
	r := New(m, nil, "", []string{"a_idr", "b_idr", "c_idr"}, coins)
	now := time.Unix(1e9, 0)
	r.now = func() time.Time { return now }
	in := []string{"a_idr", "c_idr", "b_idr", "y_idr", "x_idr"}
	if got := r.Order(in); !slices.Equal(got, in) {
		t.Errorf("tanpa peringkat urutan berubah: %v", got)
	}
	if err := r.refresh(context.Background(), r.watch()); err != nil {
		t.Fatal(err)
	}
	if want := []string{"a_idr", "b_idr", "c_idr", "y_idr", "x_idr"}; !slices.Equal(m.asked, want) {
		t.Errorf("koin yang dinilai %v", m.asked)
	}
	want := []string{"b_idr", "c_idr", "a_idr", "x_idr", "y_idr"}
	if got := r.Order(in); !slices.Equal(got, want) || in[0] != "a_idr" || in[1] != "c_idr" {
		t.Errorf("urutan %v, masukan %v", got, in)
	}
	if b := r.Board(); b.Coins[0].Pair != "x_idr" || b.Coins[0].Core || !b.Coins[1].Core {
		t.Errorf("%+v", b.Coins)
	}
	// Layanan mati: peringkat lama dipakai sebentar, lalu diabaikan.
	m.err = errors.New("mati")
	r.refresh(context.Background(), in)
	if b := r.Board(); b.Error == "" || len(b.Coins) != 4 || !slices.Equal(r.Order(in), want) {
		t.Errorf("%+v", b)
	}
	now = now.Add(freshFor + time.Second)
	if got := r.Order(in); !slices.Equal(got, in) {
		t.Errorf("peringkat basi dipakai: %v", got)
	}
}

func TestDownloadOncePerCandle(t *testing.T) {
	src := &fakeSource{}
	r := New(&fakeModel{}, src, t.TempDir(), nil, nil)
	now := time.Unix(900*1e6+400, 0)
	r.now = func() time.Time { return now }
	pairs := []string{"a_idr", "b_idr"}
	run := func() {
		for {
			busy, err := r.download(context.Background(), pairs)
			if err != nil {
				t.Fatal(err)
			}
			if !busy {
				return
			}
		}
	}
	run()
	run()
	if len(src.asked) != 2 {
		t.Errorf("diminta %v", src.asked)
	}
	now = now.Add(500*time.Second + settle)
	if run(); len(src.asked) != 4 {
		t.Errorf("candle baru tidak diminta: %v", src.asked)
	}
}
