// Package backtest memutar ulang candle historis dengan strategi dan aturan risiko
// yang sama dengan bot.
//
// Candle tidak merekam urutan harga di dalamnya, jadi asumsinya dibuat pesimis:
// limit buy terisi hanya bila harga menembusnya, SL didahulukan dari TP, dan TP
// tidak dihitung pada candle tempat order beli terisi.
package backtest

import (
	"time"

	"safe-mode/internal/exchange"
	"safe-mode/internal/risk"
	"safe-mode/internal/strategy"
)

type Options struct {
	Cash        float64
	SlippagePct float64 // untuk market sell
	Minutes     int
}

type Trade struct {
	Opened, Closed time.Time
	Entry, Exit    float64
	Qty            float64
	PnL            float64 // IDR, setelah biaya
	Reason         risk.Reason
}

type Result struct {
	From, To      time.Time
	Candles       int // jumlah candle yang diperdagangkan, tanpa masa pemanasan
	StartEquity   float64
	EndEquity     float64 // posisi terbuka dinilai seolah dijual di akhir
	OpenPosition  bool
	ReturnPct     float64
	BuyHoldPct    float64 // beli di awal, jual di akhir, setelah biaya
	MaxDrawdown   float64 // persen, dari harga penutupan
	Fees          float64
	Orders, Fills int
	Trades        []Trade
}

type pending struct {
	risk.Leg
	expires time.Time
}

type sim struct {
	p        risk.Policy
	r        exchange.Rules
	slip     float64
	cash     float64
	qty      float64 // koin setelah biaya beli
	gross    float64 // koin sebelum biaya, penyebut harga rata-rata
	cost     float64
	opened   time.Time
	orders   []pending
	lastBuy  time.Time
	lastSell time.Time
	day      risk.Day
	res      Result
}

func (s *sim) entry() float64 { return s.cost / s.gross }

func (s *sim) net(price float64) float64 { return price * (1 - s.slip) * (1 - s.r.TakerFee) }

func (s *sim) equity(price float64) float64 { return s.cash + s.qty*s.net(price) }

func (s *sim) sell(at time.Time, price float64, why risk.Reason) {
	fill := price * (1 - s.slip)
	proceeds := s.qty * s.net(price)
	s.res.Fees += s.qty * fill * s.r.TakerFee
	s.res.Trades = append(s.res.Trades, Trade{Opened: s.opened, Closed: at, Entry: s.entry(), Exit: fill,
		Qty: s.qty, PnL: proceeds - s.cost, Reason: why})
	s.day.Realized += proceeds - s.cost
	s.cash += proceeds
	s.qty, s.gross, s.cost, s.orders, s.lastSell = 0, 0, 0, nil, at
}

func (s *sim) fillBuys(c exchange.Candle) bool {
	filled := false
	var left []pending
	for _, o := range s.orders {
		if c.Low >= o.Price {
			left = append(left, o)
			continue
		}
		if s.qty == 0 {
			s.opened = c.Time
		}
		idr := o.Price * o.Qty
		s.cash -= idr
		s.cost += idr
		s.gross += o.Qty
		s.qty += o.Qty * (1 - s.r.MakerFee)
		s.res.Fees += idr * s.r.MakerFee
		s.res.Fills++
		filled = true
	}
	s.orders = left
	return filled
}

// Run memutar ulang candle berurutan. Keputusan pada satu candle hanya memakai
// candle-candle sebelumnya.
func Run(cs []exchange.Candle, p risk.Policy, r exchange.Rules, o Options) Result {
	s := &sim{p: p, r: r, slip: o.SlippagePct / 100, cash: o.Cash}
	s.res.StartEquity, s.res.EndEquity = o.Cash, o.Cash
	if len(cs) <= strategy.MinCandles {
		return s.res
	}
	per24h := 24 * 60 / o.Minutes
	peak := o.Cash
	for i := strategy.MinCandles; i < len(cs); i++ {
		c := cs[i]
		sig := strategy.Evaluate(cs[max(0, i-strategy.Window):i])
		s.day = s.day.Roll(c.Time, s.equity(c.Open))

		// Saat candle dibuka: sinyal candle sebelumnya baru diketahui.
		if s.qty > 0 {
			if why := p.Exit(s.entry(), c.Open, sig); why != risk.None {
				s.sell(c.Time, c.Open, why)
			}
		}
		if sig.Action == strategy.StrongSell {
			s.orders = nil
		}
		keep := s.orders[:0]
		for _, q := range s.orders {
			if c.Time.Before(q.expires) {
				keep = append(keep, q)
			}
		}
		s.orders = keep
		if s.qty == 0 && len(s.orders) == 0 && !p.Halted(s.day) && p.CooledDown(c.Time, s.lastBuy, s.lastSell) {
			hi, lo := c.Open, c.Open
			for _, k := range cs[max(0, i-per24h):i] {
				hi, lo = max(hi, k.High), min(lo, k.Low)
			}
			if strategy.WantEntry(sig, c.Open, hi, lo) {
				for _, l := range p.Plan(s.cash, c.Open, r) {
					s.orders = append(s.orders, pending{l, c.Time.Add(p.EntryTTL)})
					s.res.Orders++
					s.lastBuy = c.Time
				}
			}
		}

		// Selama candle berjalan.
		filledNow := s.fillBuys(c)
		if s.qty > 0 {
			tp, sl := p.Levels(s.entry())
			switch {
			case c.Low <= sl:
				s.sell(c.Time, min(sl, max(c.Open, c.Low)), risk.StopLoss)
			case !filledNow && c.High >= tp:
				s.sell(c.Time, tp, risk.TakeProfit)
			}
		}

		eq := s.equity(c.Close)
		peak = max(peak, eq)
		s.res.MaxDrawdown = max(s.res.MaxDrawdown, (peak-eq)/peak*100)
	}
	first, last := cs[strategy.MinCandles], cs[len(cs)-1]
	s.res.From, s.res.To = first.Time, last.Time
	s.res.Candles = len(cs) - strategy.MinCandles
	s.res.EndEquity = s.equity(last.Close)
	s.res.OpenPosition = s.qty > 0
	s.res.ReturnPct = (s.res.EndEquity/o.Cash - 1) * 100
	s.res.BuyHoldPct = (s.net(last.Close)*(1-r.TakerFee)/(first.Open*(1+s.slip)) - 1) * 100
	return s.res
}
