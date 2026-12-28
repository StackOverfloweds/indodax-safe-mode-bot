// Package backtest memutar ulang candle historis dengan strategi dan aturan risiko
// yang sama dengan bot.
//
// Sinyal dinilai saat candle tutup dan dieksekusi pada pembukaan candle berikutnya.
// Bila stop dan take profit tersentuh dalam satu candle, stop yang dihitung.
package backtest

import (
	"math"
	"time"

	"safe-mode/internal/exchange"
	"safe-mode/internal/risk"
	"safe-mode/internal/strategy"
)

type Options struct {
	Cash        float64
	SlippagePct float64 // untuk beli dan jual
	From        time.Time
	Scale       func(cs []exchange.Candle) float64 // nil = selalu 1; menerima semua candle sebelumnya
}

type Trade struct {
	Opened, Closed time.Time
	Entry, Exit    float64
	Qty            float64
	PnL            float64 // IDR, setelah biaya dan pajak
	Reason         risk.Reason
}

type Point struct {
	Time   time.Time
	Equity float64
}

type Result struct {
	Start        float64
	Curve        []Point // nilai saat candle tutup, posisi dinilai seolah dijual
	OpenPosition bool
	HoldPct      float64 // beli di awal, jual di akhir, setelah biaya
	Costs        float64
	Trades       []Trade
}

func (r Result) End() float64 {
	if len(r.Curve) == 0 {
		return r.Start
	}
	return r.Curve[len(r.Curve)-1].Equity
}

// Drawdown mengembalikan penurunan terdalam dari puncak, dalam persen.
func Drawdown(curve []Point) (worst float64) {
	peak := 0.0
	for _, p := range curve {
		peak = max(peak, p.Equity)
		worst = max(worst, (1-p.Equity/peak)*100)
	}
	return worst
}

// Combine menjumlahkan kurva beberapa pair yang dijalankan dengan modal terpisah.
func Combine(rs []Result) []Point {
	next := make([]int, len(rs))
	value := make([]float64, len(rs))
	for i, r := range rs {
		value[i] = r.Start
	}
	var out []Point
	for {
		var t time.Time
		for i, r := range rs {
			if next[i] < len(r.Curve) && (t.IsZero() || r.Curve[next[i]].Time.Before(t)) {
				t = r.Curve[next[i]].Time
			}
		}
		if t.IsZero() {
			return out
		}
		sum := 0.0
		for i, r := range rs {
			if next[i] < len(r.Curve) && r.Curve[next[i]].Time.Equal(t) {
				value[i] = r.Curve[next[i]].Equity
				next[i]++
			}
			sum += value[i]
		}
		out = append(out, Point{t, sum})
	}
}

// Run memutar ulang candle berurutan. Keputusan hanya memakai candle sebelumnya.
func Run(cs []exchange.Candle, p risk.Policy, r exchange.Rules, o Options) Result {
	res := Result{Start: o.Cash}
	slip := o.SlippagePct / 100
	cash, qty, cost, stop, entry := o.Cash, 0.0, 0.0, 0.0, 0.0
	var opened time.Time
	value := func(price float64) float64 { return qty * price * (1 - slip) * (1 - r.SellCost()) }
	sell := func(at time.Time, price float64, why risk.Reason) {
		got := value(price)
		res.Costs += qty*price - got
		res.Trades = append(res.Trades, Trade{opened, at, entry, price * (1 - slip), qty, got - cost, why})
		cash += got
		qty = 0
	}
	firstOpen := 0.0
	for i := strategy.Window; i < len(cs); i++ {
		c := cs[i]
		if c.Time.Before(o.From) {
			continue
		}
		if firstOpen == 0 {
			firstOpen = c.Open
		}
		past := cs[i-strategy.Window : i]
		sig := strategy.Evaluate(past)
		if qty > 0 {
			if why := p.Exit(entry, stop, c.Open, sig); why != risk.None {
				sell(c.Time, c.Open, why)
			}
		} else if sig.Action == strategy.Buy {
			scale := 1.0
			if o.Scale != nil {
				scale = o.Scale(cs[:i])
			}
			tick := exchange.Ticker{Bid: c.Open, Ask: c.Open}
			if plan, _ := p.Plan(cash, cash, tick, sig, scale, r); plan.Qty > 0 {
				entry, stop, opened = c.Open*(1+slip), plan.Stop, c.Time
				cost = plan.Qty * entry
				cash -= cost
				qty = plan.Qty * (1 - r.TakerFee)
				res.Costs += plan.Qty*c.Open*slip + cost*r.TakerFee
			}
		}
		if qty > 0 {
			tp := p.Target(entry)
			switch {
			case c.Low <= stop:
				sell(c.Time, min(stop, c.Open), risk.StopLoss)
			case tp > 0 && c.High >= tp:
				sell(c.Time, max(tp, c.Open), risk.TakeProfit)
			}
		}
		res.Curve = append(res.Curve, Point{c.Time, cash + value(c.Close)})
	}
	res.OpenPosition = qty > 0
	if firstOpen > 0 {
		res.HoldPct = (cs[len(cs)-1].Close*(1-slip)*(1-r.SellCost())*(1-r.TakerFee)/(firstOpen*(1+slip)) - 1) * 100
	}
	return res
}

// Sharpe menghitung rasio tahunan dari kurva, disampel sekali per hari.
func Sharpe(curve []Point) float64 {
	var xs []float64
	var last Point
	for _, p := range curve {
		if last.Equity == 0 {
			last = p
			continue
		}
		if p.Time.Sub(last.Time) >= 24*time.Hour {
			xs = append(xs, math.Log(p.Equity/last.Equity))
			last = p
		}
	}
	var mean, variance float64
	for _, x := range xs {
		mean += x / float64(len(xs))
	}
	for _, x := range xs {
		variance += (x - mean) * (x - mean) / float64(len(xs))
	}
	if variance == 0 {
		return 0
	}
	return mean / math.Sqrt(variance) * math.Sqrt(365)
}
