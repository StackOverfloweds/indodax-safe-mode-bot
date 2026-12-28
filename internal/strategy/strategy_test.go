package strategy

import (
	"testing"

	"safe-mode/internal/exchange"
)

func candles(n int, f func(i int) float64) []exchange.Candle {
	cs := make([]exchange.Candle, n)
	for i := range cs {
		cs[i].Close = f(i)
	}
	return cs
}

func TestNotReady(t *testing.T) {
	if s := Evaluate(candles(MinCandles-1, func(i int) float64 { return float64(i + 1) })); s.Ready || s.Action != Wait {
		t.Errorf("%+v", s)
	}
}

func TestClassify(t *testing.T) {
	for name, tc := range map[string]struct {
		s      Signal
		rising bool
		want   Action
	}{
		"strong buy":         {Signal{EMAFast: 2, EMASlow: 1, MACDHist: 1, RSI: 60}, true, StrongBuy},
		"jenuh beli":         {Signal{EMAFast: 2, EMASlow: 1, MACDHist: 1, RSI: 75}, true, Wait},
		"weak buy":           {Signal{EMAFast: 2, EMASlow: 1, MACDHist: -1, RSI: 60}, true, WeakBuy},
		"momentum memburuk":  {Signal{EMAFast: 2, EMASlow: 1, MACDHist: -1, RSI: 60}, false, Wait},
		"strong sell":        {Signal{EMAFast: 1, EMASlow: 2, MACDHist: -1, RSI: 40}, false, StrongSell},
		"jenuh jual":         {Signal{EMAFast: 1, EMASlow: 2, MACDHist: -1, RSI: 20}, false, WeakSell},
		"MACD belum negatif": {Signal{EMAFast: 1, EMASlow: 2, MACDHist: 1, RSI: 40}, false, WeakSell},
		"datar":              {Signal{EMAFast: 1, EMASlow: 1, RSI: 50}, false, Wait},
	} {
		if got := classify(tc.s, tc.rising); got != tc.want {
			t.Errorf("%s: %s, mau %s", name, got, tc.want)
		}
	}
}

func TestOnlyWindowMatters(t *testing.T) {
	f := func(i int) float64 { return 100 + float64(i*7%13) }
	long := candles(Window+80, f)
	if Evaluate(long) != Evaluate(long[80:]) {
		t.Error("candle di luar Window mengubah sinyal")
	}
}

func TestWantEntry(t *testing.T) {
	if !WantEntry(Signal{Action: StrongBuy}, 109, 110, 90) {
		t.Error("strong buy tidak bergantung pada rentang 24 jam")
	}
	if WantEntry(Signal{Action: WeakBuy}, 101, 110, 90) || !WantEntry(Signal{Action: WeakBuy}, 99, 110, 90) {
		t.Error("weak buy hanya di bawah titik tengah 24 jam")
	}
	if WantEntry(Signal{Action: Wait}, 1, 110, 90) {
		t.Error("wait tidak boleh beli")
	}
}
