package advisor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"safe-mode/internal/exchange"
)

// Factor adalah satu pengamatan yang memengaruhi keputusan agen.
type Factor struct {
	Name   string  `json:"name"`
	Effect float64 `json:"effect"` // positif = mendorong memegang koin, dalam persen
}

// Decision adalah keputusan agen reinforcement learning untuk satu candle.
type Decision struct {
	CandleTime time.Time `json:"candle_time"`
	Enter      bool      `json:"enter"`      // membeli bila belum punya
	Stay       bool      `json:"stay"`       // tetap memegang bila sudah punya
	Edge       float64   `json:"edge"`       // perkiraan kelebihan nilai memegang, persen
	BuyAbove   float64   `json:"buy_above"`  // dibeli bila edge di atas ini
	SellBelow  float64   `json:"sell_below"` // dijual bila edge di bawah ini
	Votes      float64   `json:"votes"`      // porsi anggota agen yang ingin membeli
	VotesStay  float64   `json:"votes_stay"` // porsi anggota agen yang ingin tetap memegang
	Factors    []Factor  `json:"factors"`    // yang paling berpengaruh
	Lessons    int       `json:"lessons"`    // jumlah pelajaran sejak pelatihan awal
	Approved   bool      `json:"approved"`   // lulus syarat mode live
}

// Score adalah hasil satu strategi dalam satu periode.
type Score struct {
	Return   float64 `json:"return"`   // persen
	Drawdown float64 `json:"drawdown"` // persen
	Sharpe   float64 `json:"sharpe"`
	Trades   int     `json:"trades"`
}

// Versus membandingkan agen dengan strategi tren pada periode yang sama.
type Versus struct {
	Year  string `json:"year"` // kosong untuk dua tahun terakhir
	Agent Score  `json:"agent"`
	Trend Score  `json:"trend"`
}

// AgentPoint adalah nilai modal 1 sejak awal catatan.
type AgentPoint struct {
	Time  int64   `json:"time"`
	Agent float64 `json:"agent"`
	Trend float64 `json:"trend"`
}

// AgentStatus adalah rapor agen. Semua angkanya dari keputusan yang dibuat sebelum
// candle-nya dipelajari.
type AgentStatus struct {
	Mode         string       `json:"mode"`              // decide, watch, off
	Deciding     bool         `json:"deciding"`          // keputusannya sedang dijalankan bot
	Consent      bool         `json:"consent,omitempty"` // setiap pembelian butuh persetujuannya
	Approved     bool         `json:"approved"`
	Lessons      int          `json:"lessons"`
	LearnedUntil time.Time    `json:"learned_until"`
	NextLesson   time.Time    `json:"next_lesson"`
	Error        string       `json:"error"`
	Years        []Versus     `json:"years"`
	Recent       *Versus      `json:"recent"` // dua tahun terakhir; null bila catatannya kurang
	Curve        []AgentPoint `json:"curve"`
}

// Agent berbicara dengan agen di prediction_service.
type Agent struct {
	url  string
	http *http.Client
}

func NewAgent(baseURL string) *Agent {
	return &Agent{url: strings.TrimRight(baseURL, "/"), http: &http.Client{Timeout: 5 * time.Second}}
}

func (a *Agent) call(ctx context.Context, method, path string, body []byte, out any) error {
	req, err := http.NewRequestWithContext(ctx, method, a.url+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		var e struct{ Error string }
		_ = json.Unmarshal(data, &e)
		return fmt.Errorf("agen: HTTP %d %s", resp.StatusCode, e.Error)
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("jawaban agen tidak dikenali: %w", err)
	}
	return nil
}

// Decide meminta keputusan untuk candle terakhir.
func (a *Agent) Decide(ctx context.Context, cs []exchange.Candle) (Decision, error) {
	if len(cs) < Candles {
		return Decision{}, fmt.Errorf("butuh %d candle, ada %d", Candles, len(cs))
	}
	cs = cs[len(cs)-Candles:]
	body, err := encode(cs)
	if err != nil {
		return Decision{}, err
	}
	var r struct {
		CandleTime int64    `json:"candle_time"`
		Enter      *bool    `json:"enter"`
		Stay       *bool    `json:"stay"`
		Edge       *float64 `json:"edge"`
		BuyAbove   float64  `json:"buy_above"`
		SellBelow  float64  `json:"sell_below"`
		Votes      float64  `json:"votes"`
		VotesStay  float64  `json:"votes_stay"`
		Factors    []Factor `json:"factors"`
		Lessons    int      `json:"lessons"`
		Approved   bool     `json:"approved"`
	}
	if err := a.call(ctx, http.MethodPost, "/v1/decide", body, &r); err != nil {
		return Decision{}, err
	}
	last := cs[len(cs)-1].Time
	// Jawaban yang tidak lengkap atau untuk candle lain tidak boleh menggerakkan uang.
	if r.Enter == nil || r.Stay == nil || r.Edge == nil || r.CandleTime != last.Unix() || (*r.Enter && !*r.Stay) {
		return Decision{}, errors.New("keputusan agen tidak wajar")
	}
	if r.Factors == nil {
		r.Factors = []Factor{}
	}
	return Decision{CandleTime: last, Enter: *r.Enter, Stay: *r.Stay, Edge: *r.Edge, BuyAbove: r.BuyAbove, SellBelow: r.SellBelow,
		Votes: r.Votes, VotesStay: r.VotesStay, Factors: r.Factors, Lessons: r.Lessons, Approved: r.Approved}, nil
}

// Status membaca rapor agen.
func (a *Agent) Status(ctx context.Context) (AgentStatus, error) {
	type score struct {
		Hasil, Drawdown, Sharpe float64
		Trade                   int
	}
	type versus struct {
		Year         string
		Agent, Trend score
	}
	var r struct {
		Lessons      int
		LearnedUntil int64 `json:"learned_until"`
		NextLesson   int64 `json:"next_lesson"`
		Approved     bool
		Error        string
		Years        []versus
		Recent       *versus
		Curve        [][3]float64
	}
	if err := a.call(ctx, http.MethodGet, "/v1/agent", nil, &r); err != nil {
		return AgentStatus{}, err
	}
	conv := func(v versus) Versus {
		f := func(s score) Score { return Score{s.Hasil, s.Drawdown, s.Sharpe, s.Trade} }
		return Versus{v.Year, f(v.Agent), f(v.Trend)}
	}
	out := AgentStatus{Approved: r.Approved, Lessons: r.Lessons, LearnedUntil: time.Unix(r.LearnedUntil, 0),
		NextLesson: time.Unix(r.NextLesson, 0), Error: r.Error, Years: []Versus{}, Curve: []AgentPoint{}}
	for _, y := range r.Years {
		out.Years = append(out.Years, conv(y))
	}
	if r.Recent != nil {
		v := conv(*r.Recent)
		out.Recent = &v
	}
	for _, p := range r.Curve {
		out.Curve = append(out.Curve, AgentPoint{int64(p[0]), p[1], p[2]})
	}
	return out, nil
}
