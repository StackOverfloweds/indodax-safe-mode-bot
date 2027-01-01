package advisor

import (
	"context"
	"sync"
	"time"
)

// Monitor menyimpan rapor agen terakhir agar API dashboard tidak menunggu layanannya.
type Monitor struct {
	mode    string // decide, watch, off
	paper   bool
	consent bool // setiap pembelian butuh persetujuan agen
	agent   *Agent

	mu  sync.RWMutex
	now AgentStatus
}

func NewMonitor(mode string, paper, consent bool, a *Agent) *Monitor {
	m := &Monitor{mode: mode, paper: paper, consent: consent, agent: a}
	m.now = AgentStatus{Mode: mode, Consent: consent, Years: []Versus{}, Curve: []AgentPoint{}}
	return m
}

func (m *Monitor) Status() AgentStatus {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.now
}

func (m *Monitor) refresh(ctx context.Context) {
	c, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	s, err := m.agent.Status(c)
	if err != nil {
		s = m.Status()
		s.Error, s.Deciding = "Layanan agen tidak menjawab", false
	} else {
		s.Deciding = m.mode == "decide" && (m.paper || s.Approved)
	}
	s.Mode, s.Consent = m.mode, m.consent
	m.mu.Lock()
	m.now = s
	m.mu.Unlock()
}

// Run memperbarui rapor berkala sampai ctx selesai.
func (m *Monitor) Run(ctx context.Context) {
	if m.mode == "off" || m.agent == nil {
		return
	}
	for ctx.Err() == nil {
		m.refresh(ctx)
		wait := time.Minute
		// Rapor kosong selama layanan baru menyala dan masih membaca riwayat.
		if s := m.Status(); s.Error != "" || len(s.Curve) == 0 {
			wait = 10 * time.Second
		}
		select {
		case <-ctx.Done():
		case <-time.After(wait):
		}
	}
}
