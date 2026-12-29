// Package strategy menerjemahkan candle yang sudah tutup menjadi sinyal pengikut tren.
//
// Beli saat harga tutup menembus harga tertinggi BreakoutPeriod candle sebelumnya dan berada
// di atas rata-rata TrendPeriod. Jual saat harga tutup menembus harga terendah ExitPeriod
// candle sebelumnya. Periode dipilih pada candle 4 jam; lihat docs/strategi.md.
package strategy

import (
	"time"

	"safe-mode/internal/exchange"
)

const (
	BreakoutPeriod = 180  // 30 hari
	ExitPeriod     = 60   // 10 hari
	TrendPeriod    = 1200 // 200 hari
	atrPeriod      = 14
	atrWindow      = 200 // cukup panjang agar nilai awal ATR tidak lagi berpengaruh

	// Window adalah jumlah candle yang dibutuhkan untuk satu sinyal.
	Window = TrendPeriod
)

type Action string

const (
	Wait Action = "wait"
	Buy  Action = "buy"
	Sell Action = "sell"
)

type Signal struct {
	Action     Action    `json:"action"`
	Ready      bool      `json:"ready"`       // false bila candle belum cukup atau basi
	CandleTime time.Time `json:"candle_time"` // awal candle terakhir yang dinilai
	Close      float64   `json:"close"`
	Breakout   float64   `json:"breakout"`   // tutup di atas ini = tembus ke atas
	ExitLevel  float64   `json:"exit_level"` // tutup di bawah ini = tren berakhir
	Trend      float64   `json:"trend"`      // rata-rata TrendPeriod candle
	ATR        float64   `json:"atr"`        // rentang gerak rata-rata per candle
}

// Evaluate menghitung sinyal dari candle terakhir. Pemanggil wajib membuang candle yang
// masih berjalan lewat exchange.ClosedCandles.
func Evaluate(cs []exchange.Candle) Signal {
	if len(cs) < Window {
		return Signal{Action: Wait}
	}
	cs = cs[len(cs)-Window:]
	last, prev := cs[len(cs)-1], cs[:len(cs)-1]
	s := Signal{Action: Wait, Ready: true, CandleTime: last.Time, Close: last.Close, ATR: atr(cs[len(cs)-atrWindow:])}
	for _, c := range prev[len(prev)-BreakoutPeriod:] {
		s.Breakout = max(s.Breakout, c.High)
	}
	s.ExitLevel = last.Close * 1e9
	for _, c := range prev[len(prev)-ExitPeriod:] {
		s.ExitLevel = min(s.ExitLevel, c.Low)
	}
	for _, c := range cs {
		s.Trend += c.Close / TrendPeriod
	}
	switch {
	case s.Close < s.ExitLevel:
		s.Action = Sell
	case s.Close > s.Breakout && s.Close > s.Trend:
		s.Action = Buy
	}
	return s
}

// atr adalah average true range dengan perataan Wilder.
func atr(cs []exchange.Candle) float64 {
	v := cs[0].High - cs[0].Low
	for i := 1; i < len(cs); i++ {
		tr := max(cs[i].High, cs[i-1].Close) - min(cs[i].Low, cs[i-1].Close)
		v += (tr - v) / atrPeriod
	}
	return v
}
