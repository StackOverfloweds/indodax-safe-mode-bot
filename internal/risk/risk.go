// Package risk berisi aturan ukuran posisi, exit, dan batas rugi sebagai fungsi murni.
package risk

import (
	"time"

	"safe-mode/internal/config"
	"safe-mode/internal/exchange"
	"safe-mode/internal/strategy"
)

const (
	// entryCap: harga beli paling jauh di atas ask. Order limit setinggi ini langsung
	// terisi, tetapi tidak mengejar harga bila antrean jual tipis.
	entryCap = 0.003
	// chaseATR: harga tidak dibeli lagi bila sudah lari sejauh ini dari candle sinyal.
	chaseATR = 0.5
	// maxStop: koin yang butuh stop lebih jauh dari ini terlalu bergejolak untuk dibeli.
	maxStop = 0.5
	// raiseStop: posisi boleh dinaikkan ke MinModal hanya bila stop-nya sedekat ini, karena
	// ruginya menjadi lebih besar dari RiskPct.
	raiseStop = 0.15
)

type Policy struct {
	TakeProfitPct             float64 // 0 = nonaktif
	StopATR                   float64
	RiskPct                   float64
	MaxDailyLossPct           float64
	MaxLossStreak             int     // 0 = nonaktif
	MaxDrawdownPct            float64 // 0 = nonaktif
	LossPause                 time.Duration
	MaxSpreadPct              float64 // 0 = nonaktif
	Modal, MaxPositionPct     float64
	MinModal                  float64
	MaxPositions              int
	BuyCooldown, SellCooldown time.Duration
	EntryTTL                  time.Duration
}

func FromConfig(c *config.Config) Policy {
	return Policy{
		TakeProfitPct: c.TakeProfitPct, StopATR: c.StopATR, RiskPct: c.RiskPct, MaxDailyLossPct: c.MaxDailyLoss,
		Modal: c.Modal, MaxPositionPct: c.MaxPositionPct, MinModal: c.MinModal, MaxPositions: c.MaxPositions,
		MaxLossStreak: c.MaxLossStreak, MaxDrawdownPct: c.MaxDrawdown, LossPause: c.LossPause, MaxSpreadPct: c.MaxSpread,
		BuyCooldown: c.BuyCooldown, SellCooldown: c.SellCooldown, EntryTTL: c.EntryTTL,
	}
}

type Reason string

const (
	None       Reason = ""
	TakeProfit Reason = "take_profit"
	StopLoss   Reason = "stop_loss"
	TrendExit  Reason = "trend_exit"
)

// Target mengembalikan harga take profit, atau 0 bila nonaktif.
func (p Policy) Target(entry float64) float64 {
	if p.TakeProfitPct <= 0 {
		return 0
	}
	return entry * (1 + p.TakeProfitPct/100)
}

// Exit memutuskan apakah posisi harus dijual pada harga bid. Cooldown sengaja
// tidak berlaku di sini: stop loss tidak boleh tertunda.
func (p Policy) Exit(entry, stop, bid float64, s strategy.Signal) Reason {
	if !exchange.Positive(entry) || !exchange.Positive(bid) {
		return None
	}
	tp := p.Target(entry)
	switch {
	case bid <= stop:
		return StopLoss
	case tp > 0 && bid >= tp:
		return TakeProfit
	case s.Ready && s.Action == strategy.Sell:
		return TrendExit
	}
	return None
}

// Order adalah rencana satu pembelian.
type Order struct {
	Price, Qty, Stop float64
}

// Plan menghitung pembelian sehingga kerugian bila stop kena sekitar RiskPct dari jatah
// modal pair. scale (0-1) mengecilkan posisi. Alasan diisi bila tidak ada yang dibeli.
func (p Policy) Plan(share, free float64, t exchange.Ticker, s strategy.Signal, scale float64, r exchange.Rules) (Order, string) {
	if !exchange.Positive(t.Ask) || !exchange.Positive(s.ATR) || !(scale > 0) {
		return Order{}, "data harga atau ukuran posisi tidak valid"
	}
	if t.Ask > s.Close+chaseATR*s.ATR {
		return Order{}, "harga sudah terlalu jauh dari titik sinyal"
	}
	dist := p.StopATR * s.ATR / t.Ask
	if dist >= maxStop {
		return Order{}, "koin terlalu bergejolak"
	}
	budget := share
	if p.Modal > 0 {
		budget = p.Modal
	}
	limit := budget * p.MaxPositionPct / 100
	budget = limit * min(1, p.RiskPct/100/dist) * min(1, scale)
	if budget < p.MinModal && limit >= p.MinModal && dist <= raiseStop {
		budget = p.MinModal
	}
	budget = min(budget, free)
	price := r.FloorPrice(t.Ask * (1 + entryCap))
	if price < t.Ask {
		price = t.Ask // kelipatan harga lebih besar dari entryCap
	}
	qty := r.FloorQty(budget / price)
	if budget < max(p.MinModal, r.MinNotional) || qty < r.MinQty || qty*price < r.MinNotional {
		return Order{}, "ukuran posisi di bawah minimum"
	}
	return Order{Price: price, Qty: qty, Stop: t.Ask * (1 - dist)}, ""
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

// Guard mencatat hasil trading yang melampaui satu hari. Yang dihitung hanya untung dan rugi dari
// trading, sehingga menarik atau menyetor uang tidak dikira rugi atau untung.
type Guard struct {
	Losses int       `json:"losses"` // rugi beruntun
	Sum    float64   `json:"sum"`    // hasil sejak catatan dimulai
	Peak   float64   `json:"peak"`   // Sum tertinggi
	Until  time.Time `json:"until"`  // pembelian dijeda sampai saat ini
}

// Record mencatat satu penjualan. closed berarti posisinya habis. Bila batas tercapai pembelian
// dijeda dan catatan dimulai dari nol, sehingga bot selalu bisa kembali membeli setelah jeda.
func (p Policy) Record(g Guard, pnl, equity float64, closed bool, now time.Time) Guard {
	if now.Before(g.Until) {
		return g // posisi yang dibeli sebelum jeda
	}
	g.Sum += pnl
	g.Peak = max(g.Peak, g.Sum)
	if closed && pnl < 0 {
		g.Losses++
	} else if closed {
		g.Losses = 0
	}
	streak := p.MaxLossStreak > 0 && g.Losses >= p.MaxLossStreak
	deep := p.MaxDrawdownPct > 0 && equity > 0 && g.Peak-g.Sum >= equity*p.MaxDrawdownPct/100
	if streak || deep {
		return Guard{Until: now.Add(p.LossPause)}
	}
	return g
}

// Resting bernilai true selama pembelian dijeda karena rugi. Mematikan kedua batas mengakhiri jeda.
func (p Policy) Resting(g Guard, now time.Time) bool {
	return (p.MaxLossStreak > 0 || p.MaxDrawdownPct > 0) && now.Before(g.Until)
}

// Wide bernilai true bila selisih harga beli dan jual melebihi batas.
func (p Policy) Wide(t exchange.Ticker) bool {
	return p.MaxSpreadPct > 0 && (!exchange.Positive(t.Bid) || (t.Ask/t.Bid-1)*100 > p.MaxSpreadPct)
}

// Slots adalah jumlah koin yang boleh dipegang sekaligus. Modal kecil dibagi ke lebih
// sedikit koin agar setiap pembelian mencapai MinModal; 0 bila satu pun belum cukup.
func (p Policy) Slots(equity float64) int {
	return max(0, min(p.MaxPositions, int(equity/max(p.MinModal, p.Modal))))
}
