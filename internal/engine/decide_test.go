package engine

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"safe-mode/internal/advisor"
	"safe-mode/internal/exchange"
	"safe-mode/internal/risk"
	"safe-mode/internal/strategy"
)

type fakeAgent struct {
	enter, stay, approved bool
	err                   error
	calls                 int
}

func (f *fakeAgent) Decide(_ context.Context, cs []exchange.Candle) (advisor.Decision, error) {
	f.calls++
	return advisor.Decision{CandleTime: cs[len(cs)-1].Time, Enter: f.enter, Stay: f.stay, Approved: f.approved}, f.err
}

func agentRig(t *testing.T, a *fakeAgent) *rig {
	r := newRig(t)
	r.action = strategy.Wait
	r.e.cfg.Agent, r.e.cfg.AgentDecides = a, true
	return r
}

func TestAgentBuysHoldsAndSells(t *testing.T) {
	a := &fakeAgent{enter: true, stay: true}
	r := agentRig(t, a)
	r.step(1_000_000)
	r.wantPosition(true)
	// Agen tetap memegang walau strategi tren menyuruh jual, juga dari candle yang terlewat.
	r.action = strategy.Sell
	a.enter = false
	r.nextCandle()
	r.step(1_000_000)
	r.wantPosition(true)
	if s := r.status(); s.Decider != "agent" || s.Signal.Action != strategy.Wait || r.e.st.Pairs[pair].TrendOver {
		t.Errorf("%+v", s)
	}
	a.stay = false
	r.nextCandle()
	r.step(1_000_000)
	r.wantPosition(false)
	r.wantTrade(risk.TrendExit)
}

func TestStopLossIgnoresAgent(t *testing.T) {
	a := &fakeAgent{enter: true, stay: true}
	r := agentRig(t, a)
	r.step(1_000_000)
	r.wantPosition(true)
	r.nextCandle()
	n := a.calls
	r.step(949_000)
	if len(r.e.Trades()) != 1 || r.e.Trades()[0].Reason != risk.StopLoss || a.calls != n {
		t.Errorf("trade %+v, agen ditanya %d kali", r.e.Trades(), a.calls-n)
	}
}

func TestUnapprovedAgentNeverDecidesLive(t *testing.T) {
	a := &fakeAgent{enter: true, stay: true}
	r := agentRig(t, a)
	r.e.cfg.Mode = "live"
	r.step(1_000_000)
	r.wantPosition(false)
	if s := r.status(); s.Decider != "trend" || s.Decision == nil {
		t.Errorf("%+v", s)
	}
	a.approved = true
	r.nextCandle()
	r.step(1_000_000)
	r.wantPosition(true)
}

func TestAgentDownFallsBackToTrend(t *testing.T) {
	a := &fakeAgent{err: errors.New("mati")}
	r := agentRig(t, a)
	r.action = strategy.Buy
	r.step(1_000_000) // candle uji baru saja tutup
	r.wantPosition(false)
	if s := r.status(); s.Decider != "pending" {
		t.Errorf("%+v", s)
	}
	r.now = r.now.Add(agentGrace + time.Minute)
	r.step(1_000_000)
	r.wantPosition(true)
	if s := r.status(); s.Decider != "trend" {
		t.Errorf("%+v", s)
	}
}

func TestAgentOnlyWatchesOrSkipsOtherCoins(t *testing.T) {
	a := &fakeAgent{enter: true, stay: true}
	r := agentRig(t, a)
	r.e.cfg.AgentDecides = false
	r.step(1_000_000)
	r.wantPosition(false)
	if a.calls != 1 || r.status().Decision == nil {
		t.Errorf("mode pantau: %d", a.calls)
	}
	b := &fakeAgent{enter: true, stay: true}
	r = agentRig(t, b)
	r.e.cfg.Pairs, r.e.cfg.Candidates = nil, func() []string { return []string{pair} }
	r.step(1_000_000)
	r.wantPosition(false)
	if b.calls != 0 {
		t.Error("agen dipakai pada koin yang tidak dipelajarinya")
	}
}

// consentRig: mode live dengan agen yang belum lulus dan sinyal beli dari strategi tren.
func consentRig(t *testing.T, a *fakeAgent) *rig {
	r := agentRig(t, a)
	r.e.cfg.Mode, r.e.cfg.AgentConsent, r.action = "live", true, strategy.Buy
	return r
}

func TestTrendBuyNeedsAgentConsent(t *testing.T) {
	a := &fakeAgent{stay: true}
	r := consentRig(t, a)
	r.step(1_000_000)
	r.wantPosition(false)
	if s := r.status(); s.Decider != "trend" || !strings.Contains(s.Note, "agen belum setuju") {
		t.Errorf("%+v", s)
	}
	a.enter = true
	r.nextCandle()
	r.step(1_000_000)
	r.wantPosition(true)
	// Agen hanya menjaga pembelian: jual mengikuti strategi tren walau agen ingin memegang.
	r.action = strategy.Sell
	r.nextCandle()
	r.step(1_000_000)
	r.wantPosition(false)
	r.wantTrade(risk.TrendExit)
}

func TestNoConsentWhileAgentDown(t *testing.T) {
	a := &fakeAgent{enter: true, stay: true}
	r := consentRig(t, a)
	r.step(1_000_000)
	r.wantPosition(true)
	a.err = errors.New("mati")
	r.step(949_000) // stop loss tetap jalan
	r.wantPosition(false)
	r.wantTrade(risk.StopLoss)
	r.nextCandle()
	r.now = r.now.Add(agentGrace + time.Minute)
	r.step(1_000_000)
	r.wantPosition(false)
	if s := r.status(); s.Note != "agen belum menjawab" {
		t.Errorf("%+v", s)
	}
}

func TestOldConsentDoesNotCarryOver(t *testing.T) {
	r := consentRig(t, &fakeAgent{})
	at := r.now
	d := &advisor.Decision{CandleTime: at, Enter: true}
	if why := r.e.refusal(pair, strategy.Signal{CandleTime: at}, d); why != "" {
		t.Error(why)
	}
	if r.e.refusal(pair, strategy.Signal{CandleTime: at.Add(time.Hour)}, d) == "" {
		t.Error("persetujuan candle lama dipakai untuk candle baru")
	}
}

func TestUnlearnedCoinIsHeldButNeverBought(t *testing.T) {
	a := &fakeAgent{enter: true, stay: true}
	r := consentRig(t, a)
	r.step(1_000_000)
	r.wantPosition(true)
	// Seperti koin yang dibeli pemindai sebelum aturan ini berlaku.
	r.e.cfg.Pairs, r.e.cfg.Candidates = nil, func() []string { return []string{pair} }
	r.step(949_000)
	r.wantTrade(risk.StopLoss)
	r.nextCandle()
	r.now = r.now.Add(time.Hour)
	r.step(1_000_000)
	r.wantPosition(false)
	if s := r.status(); s.Note != "koin ini belum dipelajari agen" {
		t.Errorf("%+v", s)
	}
}
