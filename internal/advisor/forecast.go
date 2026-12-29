package advisor

import (
	"context"
	"errors"
	"math"
	"net/http"
	"net/url"
	"strings"
)

// Chance adalah peluang satu koin dalam satu jangka waktu; ketiganya berjumlah 1.
type Chance struct {
	Horizon string  `json:"horizon"`
	Gain    float64 `json:"gain"`  // naik melebihi biaya beli dan jual
	Flat    float64 `json:"flat"`  // bergerak lebih kecil dari biaya
	Loss    float64 `json:"loss"`  // turun melebihi biaya
	Trust   float64 `json:"trust"` // 0 = hanya rata-rata kejadian, 1 = sepenuhnya perkiraan model
}

// Record adalah rapor satu jangka waktu, dari perkiraan yang diucapkan sebelum kejadiannya.
type Record struct {
	Horizon   string  `json:"horizon"`
	Samples   int     `json:"samples"`
	Skill     float64 `json:"skill"`     // persen lebih baik dari menebak rata-rata; negatif = lebih buruk
	Direction float64 `json:"direction"` // kemampuan membedakan naik dan turun; 0,5 = tebakan acak
	Said      float64 `json:"said"`      // sepersepuluh peluang untung tertinggi: rata-rata yang diucapkan, persen
	Happened  float64 `json:"happened"`  // dan yang benar-benar terjadi, persen
	Proven    bool    `json:"proven"`
}

// CoinChances adalah perkiraan satu koin, dari jangka waktu terpendek.
type CoinChances struct {
	Pair    string   `json:"pair"`
	Outlook []Chance `json:"outlook"`
}

// Forecast adalah jawaban layanan untuk sekumpulan koin.
type Forecast struct {
	Coins    []CoinChances `json:"coins"`
	Horizons []Record      `json:"horizons"`
	Lessons  int           `json:"lessons"`
	Cost     float64       `json:"cost"` // persen
	Error    string        `json:"error"`
}

// Forecast meminta peluang koin. Koin yang datanya kurang atau basi tidak ikut dijawab.
func (a *Agent) Forecast(ctx context.Context, pairs []string) (Forecast, error) {
	var f Forecast
	if err := a.call(ctx, http.MethodGet, "/v1/forecast?pairs="+url.QueryEscape(strings.Join(pairs, ",")), nil, &f); err != nil {
		return Forecast{}, err
	}
	for _, c := range f.Coins {
		for _, o := range c.Outlook {
			if min(o.Gain, o.Flat, o.Loss) < 0 || math.Abs(o.Gain+o.Flat+o.Loss-1) > 0.01 {
				return Forecast{}, errors.New("perkiraan peluang tidak wajar")
			}
		}
	}
	return f, nil
}
