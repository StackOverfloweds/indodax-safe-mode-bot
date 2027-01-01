package engine

import (
	"context"
	"fmt"
	"log"
	"math"
	"slices"
	"strings"
	"time"

	"safe-mode/internal/advisor"
	"safe-mode/internal/exchange"
	"safe-mode/internal/strategy"
)

// Decider menilai kapan memegang koin. Stop loss, ukuran posisi, dan batas rugi tidak
// pernah ditentukan olehnya.
type Decider interface {
	Decide(ctx context.Context, cs []exchange.Candle) (advisor.Decision, error)
}

// agentGrace: selama ini setelah candle tutup bot menunggu keputusan agen. Setelahnya bot
// kembali ke strategi tren, agar posisi tidak tanpa aturan jual saat layanan mati.
const agentGrace = 10 * time.Minute

// Siapa yang menentukan sinyal pair saat ini.
const (
	byTrend   = "trend"
	byAgent   = "agent"
	byPending = "pending" // menunggu jawaban agen untuk candle terbaru
)

// decide menyusun m.signal dari strategi tren atau keputusan agen.
func (e *Engine) decide(ctx context.Context, pair string) {
	p, m := e.st.Pairs[pair], e.mem[pair]
	m.signal, m.by = m.trend, byTrend
	// Agen hanya dilatih dan diuji pada koin utama.
	if e.cfg.Agent == nil || !m.trend.Ready || !slices.Contains(e.cfg.Pairs, pair) {
		return
	}
	at := m.trend.CandleTime
	if m.decision == nil || !m.decision.CandleTime.Equal(at) {
		m.decision = nil
		e.askAgent(ctx, pair)
	}
	d := m.decision
	switch {
	case d == nil:
		closed := at.Add(time.Duration(e.cfg.Timeframe) * time.Minute)
		if e.cfg.AgentDecides && e.now().Before(closed.Add(agentGrace)) {
			m.signal.Action, m.by = strategy.Wait, byPending
		}
	case e.cfg.AgentDecides && (d.Approved || e.cfg.Mode == "paper"):
		m.by = byAgent
		p.TrendOver = false // sinyal jual tren yang terlewat tidak berlaku lagi
		switch {
		case d.Enter:
			m.signal.Action = strategy.Buy
		case !d.Stay:
			m.signal.Action = strategy.Sell
		default:
			m.signal.Action = strategy.Wait
		}
	}
}

// refusal adalah alasan agen belum menyetujui pembelian; kosong bila boleh membeli. Agen yang
// tidak menjawab dianggap menolak. Aman dipanggil dari goroutine lain.
func (e *Engine) refusal(pair string, s strategy.Signal, d *advisor.Decision) string {
	switch {
	case !e.cfg.AgentConsent:
		return ""
	case !slices.Contains(e.cfg.Pairs, pair):
		return "koin ini belum dipelajari agen"
	case d == nil || !d.CandleTime.Equal(s.CandleTime):
		return "agen belum menjawab"
	case !d.Enter:
		return fmt.Sprintf("agen belum setuju, perkiraan keuntungan %s, butuh di atas %s", signed(d.Edge), signed(d.BuyAbove))
	}
	return ""
}

func (e *Engine) askAgent(ctx context.Context, pair string) {
	m := e.mem[pair]
	if e.now().Before(e.agentAt) {
		return
	}
	c, cancel := context.WithTimeout(ctx, adviseTimeout)
	defer cancel()
	d, err := e.cfg.Agent.Decide(c, m.candles)
	if err != nil {
		e.agentAt = e.now().Add(adviseRetry)
		if !e.agentDown {
			outage := "Agen tidak menjawab; setelah 10 menit bot memakai strategi tren"
			if e.cfg.AgentConsent {
				outage = "Agen tidak menjawab; bot tidak membeli sampai agen kembali, penjualan tetap berjalan"
			}
			log.Printf("[%s] agen tidak menjawab: %v", pair, err)
			e.trace("error", pair, outage)
		}
		e.agentDown = true
		return
	}
	if e.agentDown {
		log.Print("agen kembali menjawab")
	}
	e.agentDown = false
	m.decision = &d
	e.trace("model", pair, "Agen: %s", explain(d))
}

func signed(v float64) string {
	sign := "+"
	if v < 0 {
		sign = "-"
	}
	return sign + strings.Replace(fmt.Sprintf("%.2f%%", math.Abs(v)), ".", ",", 1)
}

// explain merangkum keputusan agen beserta alasannya.
func explain(d advisor.Decision) string {
	verdict := "tahan bila punya, belum layak dibeli"
	switch {
	case d.Enter:
		verdict = "beli"
	case !d.Stay:
		verdict = "hindari, jual bila punya"
	}
	s := fmt.Sprintf("%s. Perkiraan keuntungan memegang %s, beli bila di atas %s", verdict, signed(d.Edge), signed(d.BuyAbove))
	var why []string
	for _, f := range d.Factors {
		why = append(why, fmt.Sprintf("%s (%s)", f.Name, signed(f.Effect)))
	}
	if len(why) > 0 {
		s += ". Paling berpengaruh: " + strings.Join(why, ", ")
	}
	return s
}
