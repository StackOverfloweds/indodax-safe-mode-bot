// Package strategy menerjemahkan candle yang sudah tutup menjadi sinyal.
package strategy

import (
	"safe-mode/internal/exchange"
	"safe-mode/internal/indicator"
)

const (
	// Window adalah jumlah candle yang dihitung. Nilainya tetap agar hasil bot dan
	// backtest sama persis untuk candle yang sama.
	Window = 200
	// MinCandles memberi waktu EMA 26 untuk lepas dari nilai awalnya.
	MinCandles = 100

	emaFast, emaSlow, rsiPeriod = 5, 10, 6
)

type Action string

const (
	Wait       Action = "wait"
	StrongBuy  Action = "strong_buy"
	WeakBuy    Action = "weak_buy"
	StrongSell Action = "strong_sell"
	WeakSell   Action = "weak_sell"
)

type Signal struct {
	Action   Action  `json:"action"`
	Ready    bool    `json:"ready"` // false bila candle belum cukup
	EMAFast  float64 `json:"ema_fast"`
	EMASlow  float64 `json:"ema_slow"`
	MACDHist float64 `json:"macd_hist"`
	RSI      float64 `json:"rsi"`
}

// Evaluate menghitung sinyal. Pemanggil wajib membuang candle yang masih berjalan
// lewat exchange.ClosedCandles.
func Evaluate(cs []exchange.Candle) Signal {
	if len(cs) < MinCandles {
		return Signal{Action: Wait, RSI: 50}
	}
	if len(cs) > Window {
		cs = cs[len(cs)-Window:]
	}
	closes := make([]float64, len(cs))
	for i, c := range cs {
		closes[i] = c.Close
	}
	last := len(closes) - 1
	hist := indicator.MACDHist(closes)
	s := Signal{
		Ready:    true,
		EMAFast:  indicator.EMA(closes, emaFast)[last],
		EMASlow:  indicator.EMA(closes, emaSlow)[last],
		MACDHist: hist[last],
		RSI:      indicator.RSI(closes, rsiPeriod),
	}
	s.Action = classify(s, hist[last] > hist[last-1])
	return s
}

func classify(s Signal, histRising bool) Action {
	switch {
	case s.EMAFast > s.EMASlow:
		if s.MACDHist > 0 && s.RSI < 70 {
			return StrongBuy
		}
		// Momentum mulai membaik tetapi MACD belum mengonfirmasi.
		if s.MACDHist <= 0 && histRising && s.RSI < 70 {
			return WeakBuy
		}
	case s.EMAFast < s.EMASlow:
		if s.MACDHist < 0 && s.RSI > 30 {
			return StrongSell
		}
		return WeakSell
	}
	return Wait
}

// WantEntry menentukan apakah sinyal layak dibeli. Weak buy hanya diterima bila
// harga di bawah titik tengah rentang 24 jam.
func WantEntry(s Signal, price, high24, low24 float64) bool {
	return s.Action == StrongBuy || (s.Action == WeakBuy && price < (high24+low24)/2)
}
