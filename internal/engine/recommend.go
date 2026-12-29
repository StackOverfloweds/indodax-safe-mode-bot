package engine

import (
	"fmt"
	"slices"
	"time"

	"safe-mode/internal/account"
	"safe-mode/internal/exchange"
	"safe-mode/internal/strategy"
)

// Suggestion adalah saran untuk satu koin.
type Suggestion struct {
	Pair   string `json:"pair"`
	Action string `json:"action"` // buy, sell, hold, wait
	Reason string `json:"reason"`
	// Amount adalah rupiah yang disarankan masuk. Untuk wait, nilainya bila sinyal beli
	// muncul pada harga sekarang; 0 bila tidak bisa dibeli.
	Amount float64 `json:"amount"`
	Qty    float64 `json:"qty"`
	Stop   float64 `json:"stop"`  // harga jual bila rugi; untuk hold, batas jual strategi
	Loss   float64 `json:"loss"`  // perkiraan rugi bila stop kena, termasuk biaya
	Owned  float64 `json:"owned"` // nilai koin yang sudah ada di akun
}

// Recommendation adalah saran untuk saldo akun sungguhan. Isinya hanya untuk ditampilkan.
type Recommendation struct {
	State      account.State `json:"state"`      // keadaan pembacaan saldo
	UpdatedAt  time.Time     `json:"updated_at"` // waktu saldo dibaca
	Capital    float64       `json:"capital"`    // seluruh rupiah di akun
	Free       float64       `json:"free"`
	Slot       float64       `json:"slot"`        // jatah per koin
	MinCapital float64       `json:"min_capital"` // agar semua koin bisa dibeli; 0 bila belum diketahui atau jatah diatur tetap
	Fits       int           `json:"fits"`        // jumlah koin terbanyak yang cocok untuk modal ini
	Items      []Suggestion  `json:"items"`
}

// Recommend menghitung saran dengan aturan yang sama seperti saat bot membeli sungguhan:
// modalnya hanya rupiah, karena koin pribadi tidak pernah dipakai bot.
func (e *Engine) Recommend(a account.Snapshot) Recommendation {
	r := Recommendation{State: a.State, UpdatedAt: a.UpdatedAt, Items: []Suggestion{}}
	if a.UpdatedAt.IsZero() {
		return r
	}
	owned := map[string]float64{}
	for _, x := range a.Assets {
		if x.Asset == "idr" {
			r.Capital, r.Free = x.Free+x.Held, x.Free
		}
		owned[x.Asset] = x.Free + x.Held
	}
	e.snapMu.RLock()
	pairs, rules := e.snap.Pairs, e.rules
	e.snapMu.RUnlock()

	p := e.cfg.Policy
	share := r.Capital / float64(len(e.cfg.Pairs))
	r.Slot = share * p.MaxPositionPct / 100
	if p.Modal > 0 {
		r.Slot = p.Modal * p.MaxPositionPct / 100
	}
	free := r.Free
	var needs []float64
	for _, s := range pairs {
		rule, ok := rules[s.Pair]
		out := Suggestion{Pair: s.Pair, Action: "wait", Reason: "Data harga belum lengkap", Owned: owned[exchange.Coin(s.Pair)] * s.Bid}
		if !ok || !s.Signal.Ready || s.Ask <= 0 || s.Bid <= 0 || s.Error != "" {
			r.Items = append(r.Items, out)
			continue
		}
		tick := exchange.Ticker{Last: s.Last, Bid: s.Bid, Ask: s.Ask}
		if need := p.MinShare(tick, s.Signal, rule); need > 0 {
			needs = append(needs, need)
		}
		scale := 1.0
		if e.cfg.Sizing && s.Advice != nil && s.Advice.CandleTime.Equal(s.Signal.CandleTime) {
			scale = s.Advice.Scale
		}
		size := func(sig strategy.Signal, cash float64) string {
			plan, why := p.Plan(share, cash, tick, sig, scale, rule)
			if why == "" {
				out.Qty, out.Stop, out.Amount = plan.Qty, plan.Stop, plan.Qty*tick.Ask
				out.Loss = out.Amount - plan.Qty*(1-rule.TakerFee)*plan.Stop*(1-rule.SellCost())
			}
			return why
		}
		level := max(s.Signal.Breakout, s.Signal.Trend)
		switch {
		case out.Owned >= rule.MinNotional && s.Signal.Action == strategy.Sell:
			out.Action, out.Amount = "sell", out.Owned
			out.Reason = "Tren turun: harga tutup di bawah terendah 10 hari"
		case out.Owned >= rule.MinNotional:
			out.Action, out.Stop = "hold", s.Signal.ExitLevel
			out.Reason = "Jual bila candle tutup di bawah Rp" + price(s.Signal.ExitLevel)
		case s.Signal.Action == strategy.Buy && !rule.Tradable:
			out.Reason = "Sinyal beli, tetapi pasar dihentikan bursa"
		case s.Signal.Action == strategy.Buy:
			if why := size(s.Signal, free); why != "" {
				out.Reason = "Sinyal beli, tetapi " + why
				break
			}
			out.Action, out.Reason = "buy", "Harga menembus tertinggi 30 hari dan tren naik"
			free -= out.Amount
		default:
			out.Reason = fmt.Sprintf("Perlu naik %s ke Rp%s", percent((level/s.Last-1)*100), price(level))
			if s.Last > level {
				out.Reason = "Di atas batas beli, menunggu candle tutup"
			}
			now := s.Signal
			now.Close = s.Ask // perkiraan seolah sinyal muncul pada harga sekarang
			size(now, r.Free)
		}
		r.Items = append(r.Items, out)
	}
	r.Fits, r.MinCapital = fit(needs, r.Capital, p.Modal)
	if len(needs) < len(e.cfg.Pairs) {
		r.MinCapital = 0
	}
	return r
}

// fit menghitung jumlah koin terbanyak yang jatahnya masih cukup, dan modal agar semuanya
// cukup. needs adalah jatah minimum tiap koin.
func fit(needs []float64, capital, fixed float64) (n int, all float64) {
	slices.Sort(needs)
	for i, need := range needs {
		share := capital / float64(i+1)
		if fixed > 0 {
			share = min(fixed, capital)
		}
		if share >= need {
			n = i + 1
		}
	}
	if len(needs) > 0 && fixed <= 0 {
		all = needs[len(needs)-1] * float64(len(needs))
	}
	return n, all
}
