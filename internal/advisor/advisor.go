// Package advisor meminta prediksi dari layanan deep learning (prediction_service).
//
// Prediksi hanya boleh mengecilkan pembelian. Agen boleh memutuskan kapan membeli dan menjual,
// tetapi stop loss, ukuran posisi, dan batas rugi tetap ditentukan bot.
package advisor

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"time"

	"safe-mode/internal/exchange"
	"safe-mode/internal/strategy"
)

// Candles adalah jumlah candle yang dikirim; sama dengan MIN_CANDLES di features.py.
const Candles = strategy.Window + 60

// minScale: posisi tidak pernah dikecilkan di bawah separuhnya.
const minScale = 0.5

type Advice struct {
	CandleTime time.Time `json:"candle_time"`
	ProbUp     float64   `json:"prob_up"`    // peluang naik 7 hari; hanya informasi
	VolChange  float64   `json:"vol_change"` // perkiraan volatilitas 7 hari dibanding sekarang
	Scale      float64   `json:"scale"`      // pengali ukuran posisi, 0,5 sampai 1
	Version    string    `json:"version"`
}

type Client struct {
	url  string
	http *http.Client
}

func New(baseURL string) *Client {
	return &Client{url: strings.TrimRight(baseURL, "/") + "/v1/predict", http: &http.Client{Timeout: 5 * time.Second}}
}

func encode(cs []exchange.Candle) ([]byte, error) {
	rows := make([][6]float64, len(cs))
	for i, k := range cs {
		rows[i] = [6]float64{float64(k.Time.Unix()), k.Open, k.High, k.Low, k.Close, k.Volume}
	}
	return json.Marshal(map[string]any{"candles": rows})
}

func (c *Client) Advise(ctx context.Context, cs []exchange.Candle) (Advice, error) {
	if len(cs) < Candles {
		return Advice{}, fmt.Errorf("butuh %d candle, ada %d", Candles, len(cs))
	}
	cs = cs[len(cs)-Candles:]
	body, err := encode(cs)
	if err != nil {
		return Advice{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(body))
	if err != nil {
		return Advice{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return Advice{}, err
	}
	defer resp.Body.Close()
	var r struct {
		ProbUp       *float64 `json:"prob_up"`
		VolChange    *float64 `json:"vol_change"`
		VolatilityOK bool     `json:"volatility_ok"`
		Version      string   `json:"version"`
		Error        string   `json:"error"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&r); err != nil {
		return Advice{}, fmt.Errorf("jawaban layanan prediksi tidak dikenali (HTTP %d)", resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		return Advice{}, fmt.Errorf("layanan prediksi: HTTP %d %s", resp.StatusCode, r.Error)
	}
	if r.ProbUp == nil || r.VolChange == nil || !(*r.ProbUp >= 0 && *r.ProbUp <= 1) || !exchange.Positive(*r.VolChange) {
		return Advice{}, fmt.Errorf("nilai prediksi tidak wajar")
	}
	a := Advice{CandleTime: cs[len(cs)-1].Time, ProbUp: *r.ProbUp, VolChange: *r.VolChange, Scale: 1, Version: r.Version}
	// Model yang tidak lolos uji kelayakan hanya ditampilkan.
	if r.VolatilityOK {
		a.Scale = math.Max(minScale, math.Min(1, 1/a.VolChange))
	}
	return a, nil
}
