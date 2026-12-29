package strategy

import (
	"math"
	"testing"
	"time"

	"safe-mode/internal/exchange"
)

// flat membuat candle datar di 100 dengan rentang 99-101.
func flat(n int) []exchange.Candle {
	cs := make([]exchange.Candle, n)
	for i := range cs {
		cs[i] = exchange.Candle{Time: time.Unix(int64(i)*14400, 0), Open: 100, High: 101, Low: 99, Close: 100}
	}
	return cs
}

func TestSignals(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(cs []exchange.Candle)
		want   Action
	}{
		"datar":                  {func([]exchange.Candle) {}, Wait},
		"tepat di batas":         {func(c []exchange.Candle) { c[Window-1].Close = 101 }, Wait},
		"tembus ke atas":         {func(c []exchange.Candle) { c[Window-1].Close = 101.5 }, Buy},
		"tembus ke bawah":        {func(c []exchange.Candle) { c[Window-1].Close = 98.5 }, Sell},
		"puncak lama diabaikan":  {func(c []exchange.Candle) { c[Window-2-BreakoutPeriod].High = 200; c[Window-1].Close = 101.5 }, Buy},
		"puncak baru menghalang": {func(c []exchange.Candle) { c[Window-1-BreakoutPeriod].High = 200; c[Window-1].Close = 101.5 }, Wait},
		"melawan tren panjang": {func(c []exchange.Candle) {
			for i := range Window / 2 {
				c[i].Close = 300
			}
			c[Window-1].Close = 101.5
		}, Wait},
	} {
		cs := flat(Window)
		tc.change(cs)
		if s := Evaluate(cs); !s.Ready || s.Action != tc.want {
			t.Errorf("%s: %+v, mau %s", name, s, tc.want)
		}
	}
	if s := Evaluate(flat(Window - 1)); s.Ready || s.Action != Wait {
		t.Errorf("candle kurang: %+v", s)
	}
}

func TestATRAndWindow(t *testing.T) {
	if s := Evaluate(flat(Window)); math.Abs(s.ATR-2) > 1e-9 || math.Abs(s.Trend-100) > 1e-9 {
		t.Errorf("%+v", s)
	}
	long := flat(Window + 50)
	for i := range 50 {
		long[i].High, long[i].Close = 999, 900
	}
	if Evaluate(long) != Evaluate(long[50:]) {
		t.Error("candle di luar Window mengubah sinyal")
	}
}
