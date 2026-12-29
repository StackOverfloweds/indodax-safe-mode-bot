package engine

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"safe-mode/internal/exchange"
	"safe-mode/internal/strategy"
)

// maxTrace menampung sekitar empat menit kerja pada 10 pair.
const maxTrace = 600

// Step adalah satu langkah yang dikerjakan bot, untuk ditampilkan langsung di dashboard.
type Step struct {
	Seq     int64     `json:"seq"`
	Time    time.Time `json:"time"`
	Pair    string    `json:"pair"`  // kosong bila menyangkut seluruh bot
	Stage   string    `json:"stage"` // price, candle, order, guard, model, decide, balance, cycle, error
	Message string    `json:"message"`
}

// Trace memuat langkah baru sejak nomor yang diminta.
type Trace struct {
	Last  int64  `json:"last"`
	Steps []Step `json:"steps"` // terlama lebih dulu
}

// Cycle menjelaskan putaran pemeriksaan terakhir.
type Cycle struct {
	Count      int64     `json:"count"`
	FinishedAt time.Time `json:"finished_at"`
	DurationMS int64     `json:"duration_ms"`
	IntervalMS int64     `json:"interval_ms"`
}

// Asset adalah saldo satu aset di akun.
type Asset struct {
	Asset string  `json:"asset"`
	Free  float64 `json:"free"`
	Held  float64 `json:"held"`  // tertahan order terbuka
	Bot   float64 `json:"bot"`   // bagian yang dibeli bot
	Price float64 `json:"price"` // 0 bila bot tidak memantau koin ini
}

func (e *Engine) trace(stage, pair, format string, args ...any) {
	e.snapMu.Lock()
	defer e.snapMu.Unlock()
	e.seq++
	e.steps = push(e.steps, Step{e.seq, e.now(), pair, stage, fmt.Sprintf(format, args...)}, maxTrace)
}

// Trace mengembalikan langkah setelah nomor after. Nomor yang lebih besar dari milik bot
// berarti bot baru dimulai ulang, sehingga semuanya dikirim.
func (e *Engine) Trace(after int64) Trace {
	e.snapMu.RLock()
	defer e.snapMu.RUnlock()
	t := Trace{Last: e.seq, Steps: e.steps}
	if after <= e.seq {
		i, _ := slices.BinarySearchFunc(t.Steps, after+1, func(s Step, n int64) int { return int(s.Seq - n) })
		t.Steps = t.Steps[i:]
	}
	return t
}

func percent(v float64) string {
	return strings.Replace(fmt.Sprintf("%.1f%%", math.Abs(v)), ".", ",", 1)
}

// traceDecision menjelaskan kesimpulan untuk satu pair setelah semua pemeriksaan.
func (e *Engine) traceDecision(pair string) {
	p, m := e.st.Pairs[pair], e.mem[pair]
	s, last := m.signal, m.ticker.Last
	switch pos := p.Position; {
	case p.Exit != nil:
		e.trace("decide", pair, "Jual: menunggu order jual selesai")
	case pos != nil:
		if m.by == byAgent {
			e.trace("decide", pair, "Tahan: agen memilih tetap memegang, stop loss Rp%s", price(pos.Stop))
			return
		}
		level := max(pos.Stop, s.ExitLevel)
		e.trace("decide", pair, "Tahan: dijual bila turun %s ke Rp%s", percent((1-level/last)*100), price(level))
	case len(p.Entries) > 0:
		e.trace("decide", pair, "Beli: menunggu order beli terisi")
	case !s.Ready:
		e.trace("decide", pair, "Tunggu: candle belum cukup untuk menilai")
	case m.note != "":
		e.trace("decide", pair, "Tunggu: sinyal beli dilewati, %s", m.note)
	case m.by == byPending:
		e.trace("decide", pair, "Tunggu: menunggu keputusan agen")
	case m.by == byAgent:
		e.trace("decide", pair, "Tunggu: agen belum melihat keuntungan yang cukup")
	default:
		level := max(s.Breakout, s.Trend)
		if last > level {
			e.trace("decide", pair, "Tunggu: di atas batas beli, menunggu candle tutup")
			return
		}
		e.trace("decide", pair, "Tunggu: perlu naik %s ke batas beli Rp%s", percent((level/last-1)*100), price(level))
	}
}

// wallet menyusun saldo: IDR dulu, lalu koin menurut nilainya.
func (e *Engine) wallet(bal map[string]exchange.Balance) []Asset {
	out := []Asset{}
	for name, b := range bal {
		a := Asset{Asset: name, Free: b.Free, Held: b.Held}
		if name == "idr" {
			a.Price = 1
		} else if m := e.mem[name+"_idr"]; m != nil {
			a.Price = m.lastBid
			if pos := e.st.Pairs[name+"_idr"].Position; pos != nil {
				a.Bot = min(pos.Qty, b.Total())
			}
		}
		if b.Total() > 0 || name == "idr" {
			out = append(out, a)
		}
	}
	slices.SortFunc(out, func(a, b Asset) int {
		if (a.Asset == "idr") != (b.Asset == "idr") {
			if a.Asset == "idr" {
				return -1
			}
			return 1
		}
		if va, vb := (a.Free+a.Held)*a.Price, (b.Free+b.Held)*b.Price; va != vb {
			if va > vb {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Asset, b.Asset)
	})
	return out
}

// slot adalah modal terbesar yang boleh masuk ke satu koin.
func (e *Engine) slot(idr float64) float64 {
	v := e.cfg.Policy.Modal
	if v <= 0 {
		v = e.equity(idr) / float64(max(1, e.cfg.Policy.Slots(e.equity(idr))))
	}
	return v * e.cfg.Policy.MaxPositionPct / 100
}

func (e *Engine) traceSignal(pair string, added int) {
	s := e.mem[pair].trend
	verdict := map[strategy.Action]string{strategy.Buy: "sinyal beli", strategy.Sell: "di bawah batas jual", strategy.Wait: "belum ada sinyal"}[s.Action]
	if !s.Ready {
		verdict = "belum cukup untuk menilai"
	}
	e.trace("candle", pair, "%d candle baru dibaca: %s", added, verdict)
}
