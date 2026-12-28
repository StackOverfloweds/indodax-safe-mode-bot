// Package risk berisi aturan ukuran posisi, exit, dan batas rugi sebagai fungsi murni.
package risk

import (
	"time"

	"safe-mode/internal/config"
	"safe-mode/internal/exchange"
	"safe-mode/internal/strategy"
)

// Jarak limit buy di bawah bid.
const (
	discountA = 0.001
	discountB = 0.003
)

type Policy struct {
	TakeProfitPct, StopLossPct float64
	MaxDailyLossPct            float64
	Modal, MaxPositionPct      float64
	MinModal                   float64
	SplitA, SplitB             float64
	BuyCooldown, SellCooldown  time.Duration
	EntryTTL                   time.Duration
}

func FromConfig(c *config.Config) Policy {
	return Policy{
		TakeProfitPct: c.TakeProfitPct, StopLossPct: c.StopLossPct, MaxDailyLossPct: c.MaxDailyLoss,
		Modal: c.Modal, MaxPositionPct: c.MaxPositionPct, MinModal: c.MinModal,
		SplitA: c.SplitA, SplitB: c.SplitB,
		BuyCooldown: c.BuyCooldown, SellCooldown: c.SellCooldown, EntryTTL: c.EntryTTL,
	}
}

type Reason string

const (
	None       Reason = ""
	TakeProfit Reason = "take_profit"
	StopLoss   Reason = "stop_loss"
	SmartExit  Reason = "smart_exit"
)

// Levels mengembalikan harga TP dan SL untuk harga beli rata-rata entry.
func (p Policy) Levels(entry float64) (tp, sl float64) {
	return entry * (1 + p.TakeProfitPct/100), entry * (1 - p.StopLossPct/100)
}

// Exit memutuskan apakah posisi harus dijual pada harga bid. Cooldown sengaja
// tidak berlaku di sini: stop loss tidak boleh tertunda.
func (p Policy) Exit(entry, bid float64, s strategy.Signal) Reason {
	if !exchange.Positive(entry) || !exchange.Positive(bid) {
		return None
	}
	tp, sl := p.Levels(entry)
	switch {
	case bid <= sl:
		return StopLoss
	case bid >= tp:
		return TakeProfit
	case s.Action == strategy.StrongSell && bid < entry:
		return SmartExit
	}
	return None
}

// Leg adalah satu limit buy.
type Leg struct {
	Price, Qty float64
}

// Plan membagi modal menjadi limit buy yang sah menurut aturan pair. Bagian B yang
// lebih kecil dari minimum digabung ke A. Hasil kosong berarti modal tidak cukup.
func (p Policy) Plan(freeIDR, bid float64, r exchange.Rules) []Leg {
	budget := freeIDR
	if p.Modal > 0 {
		budget = min(budget, p.Modal)
	}
	budget *= p.MaxPositionPct / 100
	minimum := max(p.MinModal, r.MinNotional)
	if !exchange.Positive(bid) || budget < minimum {
		return nil
	}
	a, b := budget*p.SplitA/100, budget*p.SplitB/100
	if a < minimum || b < minimum {
		a, b = budget, 0
	}
	var legs []Leg
	for _, l := range []struct{ idr, discount float64 }{{a, discountA}, {b, discountB}} {
		price := r.FloorPrice(bid * (1 - l.discount))
		if l.idr == 0 || price <= 0 {
			continue
		}
		qty := r.FloorQty(l.idr / price)
		if qty >= r.MinQty && qty*price >= r.MinNotional {
			legs = append(legs, Leg{price, qty})
		}
	}
	return legs
}

// CooledDown memeriksa jeda sejak beli dan jual terakhir. Hanya berlaku untuk entry.
func (p Policy) CooledDown(now, lastBuy, lastSell time.Time) bool {
	return now.Sub(lastBuy) >= p.BuyCooldown && now.Sub(lastSell) >= p.SellCooldown
}

// wib dipakai untuk pergantian hari; Indonesia Barat tidak mengenal DST.
var wib = time.FixedZone("WIB", 7*3600)

// Day mencatat hasil trading yang sudah terealisasi dalam satu hari WIB.
type Day struct {
	Date        string  `json:"date"`
	StartEquity float64 `json:"start_equity"`
	Realized    float64 `json:"realized"`
}

// Roll memulai catatan baru bila hari sudah berganti.
func (d Day) Roll(now time.Time, equity float64) Day {
	if date := now.In(wib).Format("2006-01-02"); date != d.Date {
		return Day{Date: date, StartEquity: equity}
	}
	return d
}

// Halted bernilai true bila rugi hari ini mencapai batas; entry baru harus berhenti.
func (p Policy) Halted(d Day) bool {
	return p.MaxDailyLossPct > 0 && d.StartEquity > 0 &&
		-d.Realized >= d.StartEquity*p.MaxDailyLossPct/100
}
