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
	for want, m := range map[string]string{
		"🟢 <b>BELI BTC</b>\n📦 Jumlah 0.001\n💵 Harga Rp900.000.000\n🛡 Stop loss Rp850.000.000\n<i>Mode uang sungguhan</i>": message(mode.Live, "buy", "btc_idr: terbeli 0.001 @ Rp900.000.000, stop loss Rp850.000.000", false),
		"🔻 <b>JUAL BTC, RUGI</b>\n📦 Jumlah 1\n💵 Harga Rp9 (stop loss)\n📊 Hasil Rp-100 (-1.00%)\n<i>Mode simulasi</i>":     message(mode.Paper, "sell", "btc_idr: terjual 1 @ Rp9 (stop loss). Hasil Rp-100 (-1.00%)", false),
		"⚠️ <b>PERHATIAN</b>\nHTTP &lt;502&gt;\n<i>Mode pantau</i>":                                                       message(mode.Watch, "warn", "HTTP <502>", false),
	} {
		if m != want {
			t.Errorf("%q, seharusnya %q", m, want)
		}
	}
	if m := message(mode.Paper, "sell", "btc_idr: terjual 1 @ Rp9 (tren). Hasil Rp100 (+1.00%)", false); !strings.Contains(m, "UNTUNG") {
		t.Error(m)
	}
	if m := message(mode.Live, "warn", "btc_idr: x", true); !strings.HasPrefix(m, "🚨 <b>BAHAYA BTC</b>") {
		t.Error(m)
	}
	if rupiah(101252) != "101.252" || rupiah(-1234567) != "-1.234.567" || rupiah(999) != "999" {
		t.Error("format rupiah")
	}
	for _, k := range []string{"order", "scan", ""} {
		if m := message(mode.Paper, k, "x", false); m != "" {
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
	if !strings.Contains(farewell(), "Bot berhenti") {
		t.Error("server yang berjalan dikira sedang dimatikan")
	}
}
