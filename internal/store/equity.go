package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"time"
)

// equityKeep membatasi titik yang dimuat ke memori.
const equityKeep = 90 * 24 * time.Hour

type EquityPoint struct {
	Time   int64   `json:"time"` // detik Unix
	Equity float64 `json:"equity"`
}

// loadEquity melewati baris rusak: riwayat ini hanya untuk grafik.
func (s *Store) loadEquity() error {
	data, err := os.ReadFile(s.equityPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	oldest := time.Now().Add(-equityKeep).Unix()
	for _, line := range bytes.Split(data, []byte("\n")) {
		var p EquityPoint
		if json.Unmarshal(line, &p) == nil && p.Time >= oldest && p.Equity > 0 {
			s.equity = append(s.equity, p)
		}
	}
	return nil
}

// AddEquity menyimpan titik bila yang terakhir sudah lebih lama dari every.
func (s *Store) AddEquity(p EquityPoint, every time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if n := len(s.equity); n > 0 && p.Time-s.equity[n-1].Time < int64(every.Seconds()) {
		return nil
	}
	s.equity = append(s.equity, p)
	line, err := json.Marshal(p)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(s.equityPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	// Newline di depan memisahkan dari baris yang mungkin terpotong saat proses mati.
	_, err = f.Write(append([]byte("\n"), line...))
	return errors.Join(err, f.Close())
}

func (s *Store) Equity() []EquityPoint {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.equity)
}
