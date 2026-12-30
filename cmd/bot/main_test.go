package main

import (
	"testing"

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
