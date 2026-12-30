package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"safe-mode/internal/mode"
)

func TestMessage(t *testing.T) {
	if m := message(mode.Live, "buy", "btc_idr: terbeli"); m != "Beli (uang sungguhan)\nbtc_idr: terbeli" {
		t.Errorf("%q", m)
	}
	for _, k := range []string{"order", "scan", ""} {
		if m := message(mode.Paper, k, "x"); m != "" {
			t.Errorf("%s ikut terkirim: %q", k, m)
		}
	}
}

func TestBeat(t *testing.T) {
	code, hits := 200, 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits++; w.WriteHeader(code) }))
	ctx := context.Background()
	if err := beat(ctx, srv.URL+"/rahasia"); err != nil || hits != 1 {
		t.Errorf("%v, %d panggilan", err, hits)
	}
	code = 404
	if err := beat(ctx, srv.URL); err == nil {
		t.Error("penolakan tidak dilaporkan")
	}
	srv.Close()
	if err := beat(ctx, srv.URL+"/rahasia"); err == nil || strings.Contains(err.Error(), "rahasia") {
		t.Errorf("%v", err)
	}
	if err := beat(ctx, ""); err != nil {
		t.Error("tanpa alamat seharusnya diam")
	}
}

func TestBoot(t *testing.T) {
	if id, up := boot(); id == "" || up.IsZero() || up.After(time.Now()) {
		t.Errorf("%q %v", id, up)
	}
	if !strings.HasPrefix(farewell(), "Bot berhenti") {
		t.Error("server yang berjalan dikira sedang dimatikan")
	}
}
