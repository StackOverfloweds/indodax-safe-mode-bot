package advisor

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"safe-mode/internal/exchange"
)

func candles(n int) []exchange.Candle {
	cs := make([]exchange.Candle, n)
	for i := range cs {
		cs[i] = exchange.Candle{Time: time.Unix(int64(i)*14400, 0), Open: 1, High: 2, Low: 1, Close: 1, Volume: 3}
	}
	return cs
}

func TestAdvise(t *testing.T) {
	for name, tc := range map[string]struct {
		code  int
		body  string
		scale float64 // 0 = harus error
	}{
		"gejolak naik":        {200, `{"prob_up":0.5,"vol_change":1.25,"volatility_ok":true}`, 0.8},
		"gejolak turun":       {200, `{"prob_up":0.5,"vol_change":0.5,"volatility_ok":true}`, 1},
		"batas bawah":         {200, `{"prob_up":0.5,"vol_change":9,"volatility_ok":true}`, 0.5},
		"model tidak layak":   {200, `{"prob_up":0.5,"vol_change":9,"volatility_ok":false}`, 1},
		"field hilang":        {200, `{"prob_up":0.5}`, 0},
		"peluang tidak wajar": {200, `{"prob_up":7,"vol_change":1}`, 0},
		"volatilitas nol":     {200, `{"prob_up":0.5,"vol_change":0}`, 0},
		"bukan JSON":          {200, `<html>`, 0},
		"error server":        {500, `{"error":"x"}`, 0},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var in struct{ Candles [][]float64 }
			json.NewDecoder(r.Body).Decode(&in)
			if len(in.Candles) != Candles || len(in.Candles[0]) != 6 || r.URL.Path != "/v1/predict" {
				t.Errorf("permintaan salah: %d candle", len(in.Candles))
			}
			w.WriteHeader(tc.code)
			io.WriteString(w, tc.body)
		}))
		a, err := New(srv.URL).Advise(context.Background(), candles(Candles+5))
		srv.Close()
		if (err != nil) != (tc.scale == 0) || a.Scale != tc.scale {
			t.Errorf("%s: %+v %v", name, a, err)
		}
	}
	if _, err := New("http://127.0.0.1:1").Advise(context.Background(), candles(Candles-1)); err == nil {
		t.Error("candle kurang harus error")
	}
}
