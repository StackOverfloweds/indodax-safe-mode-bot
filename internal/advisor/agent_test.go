package advisor

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestDecide(t *testing.T) {
	at := int64(Candles+4) * 14400
	good := fmt.Sprintf(`{"candle_time":%d,"enter":true,"stay":true,"edge":1.2,"buy_above":0.3,"sell_below":-0.5,"votes":0.8,"votes_stay":1,"factors":[{"name":"x","effect":0.4}],"lessons":3,"approved":true}`, at)
	for name, tc := range map[string]struct {
		code int
		body string
		ok   bool
	}{
		"benar":            {200, good, true},
		"candle lain":      {200, `{"candle_time":1,"enter":true,"stay":true,"edge":1}`, false},
		"tanpa keputusan":  {200, fmt.Sprintf(`{"candle_time":%d,"edge":1}`, at), false},
		"beli tapi jual":   {200, fmt.Sprintf(`{"candle_time":%d,"enter":true,"stay":false,"edge":1}`, at), false},
		"bukan JSON":       {200, `<html>`, false},
		"belum dilatih":    {404, `{"error":"agen belum dilatih"}`, false},
		"error, isi benar": {500, good, false},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.code)
			io.WriteString(w, tc.body)
		}))
		d, err := NewAgent(srv.URL+"/").Decide(context.Background(), candles(Candles+5))
		srv.Close()
		if (err == nil) != tc.ok || d.Enter != tc.ok {
			t.Errorf("%s: %+v %v", name, d, err)
		}
	}
}

func TestForecast(t *testing.T) {
	for body, ok := range map[string]bool{
		`{"coins":[{"pair":"a_idr","outlook":[{"horizon":"1 hari","gain":0.4,"flat":0.3,"loss":0.3,"trust":0.9}]}],"horizons":[],"lessons":2,"cost":0.81,"error":""}`: true,
		`{"coins":[{"pair":"a_idr","outlook":[{"horizon":"1 hari","gain":0.9,"flat":0.3,"loss":0.3}]}]}`:                                                              false,
		`{"coins":[{"pair":"a_idr","outlook":[{"horizon":"1 hari","gain":1.4,"flat":-0.4,"loss":0}]}]}`:                                                               false,
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("pairs") != "a_idr,b_idr" {
				t.Errorf("permintaan %s", r.URL)
			}
			io.WriteString(w, body)
		}))
		f, err := NewAgent(srv.URL).Forecast(context.Background(), []string{"a_idr", "b_idr"})
		srv.Close()
		if (err == nil) != ok || (len(f.Coins) == 1) != ok {
			t.Errorf("%s: %+v %v", body, f, err)
		}
	}
}

func TestMonitor(t *testing.T) {
	approved, down := false, false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if down {
			w.WriteHeader(500)
			return
		}
		fmt.Fprintf(w, `{"lessons":7,"learned_until":100,"next_lesson":200,"approved":%t,"error":"",
			"years":[{"year":"2025","agent":{"hasil":-1.7,"drawdown":10,"sharpe":-0.1,"trade":65},"trend":{"hasil":-1.9,"drawdown":6,"sharpe":-0.2,"trade":40}}],
			"recent":null,"curve":[[100,1.01,0.99]]}`, approved)
	}))
	defer srv.Close()
	live, paper := NewMonitor("decide", false, true, NewAgent(srv.URL)), NewMonitor("decide", true, false, NewAgent(srv.URL))
	live.refresh(context.Background())
	paper.refresh(context.Background())
	if s := paper.Status(); !s.Deciding || s.Lessons != 7 || s.Years[0].Agent.Return != -1.7 || s.Years[0].Trend.Trades != 40 || s.Curve[0] != (AgentPoint{100, 1.01, 0.99}) {
		t.Errorf("%+v", s)
	}
	if live.Status().Deciding {
		t.Error("agen yang belum lulus memutuskan di mode live")
	}
	approved = true
	if live.refresh(context.Background()); !live.Status().Deciding {
		t.Error("agen yang lulus tidak dipakai")
	}
	down = true
	if live.refresh(context.Background()); live.Status().Deciding || live.Status().Error == "" || live.Status().Lessons != 7 {
		t.Errorf("%+v", live.Status())
	}
}
