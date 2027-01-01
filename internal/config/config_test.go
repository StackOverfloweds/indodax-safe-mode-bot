package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestDefaultsAreSafe(t *testing.T) {
	c, err := FromEnv(env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if !c.DryRun || c.Mode() != "paper" {
		t.Fatal("default harus simulasi")
	}
	if !strings.HasPrefix(c.APIAddr, "127.0.0.1:") {
		t.Fatalf("API harus bind ke localhost, dapat %s", c.APIAddr)
	}
}

func TestLiveNeedsConfirmation(t *testing.T) {
	m := map[string]string{"DRY_RUN": "false", "API_KEY": "k", "API_SECRET": "s"}
	if _, err := FromEnv(env(m)); err == nil || !strings.Contains(err.Error(), "LIVE_CONFIRM") {
		t.Fatalf("live tanpa konfirmasi harus ditolak, err=%v", err)
	}
	m["LIVE_CONFIRM"] = LiveConfirmation
	c, err := FromEnv(env(m))
	if err != nil || c.Mode() != "live" {
		t.Fatalf("live dengan konfirmasi harus diterima, err=%v", err)
	}
}

func TestInvalidValuesAreRejected(t *testing.T) {
	for key, val := range map[string]string{
		"DRY_RUN":              "fals",
		"STOP_ATR":             "lima",
		"TAKE_PROFIT_PERCENT":  "NaN",
		"TRADING_PAIRS":        "btc_idr,btc_idr",
		"TIMEFRAME_MINUTES":    "7",
		"SELL_TAX_PERCENT":     "-1",
		"MAX_POSITION_PERCENT": "150",
		"MAX_LOSS_STREAK":      "-1",
		"MAX_DRAWDOWN_PERCENT": "101",
		"LOSS_PAUSE_HOURS":     "0",
		"MAX_SPREAD_PERCENT":   "-1",
		"API_TOKEN":            "pendek",
		"CORS_ORIGINS":         "*",
	} {
		if _, err := FromEnv(env(map[string]string{key: val})); err == nil {
			t.Errorf("%s=%s seharusnya ditolak", key, val)
		}
	}
}

func TestPaperEnvNeverLive(t *testing.T) {
	c, err := FromEnv(paperEnv(env(map[string]string{"DRY_RUN": "false", "LIVE_CONFIRM": LiveConfirmation, "API_KEY": "k", "API_SECRET": "s", "STOP_ATR": "3"})))
	if err != nil || !c.DryRun || c.APIKey != "" || c.APISecret != "" || c.StopATR != 3 {
		t.Fatalf("%+v %v", c, err)
	}
}

func TestDotenvErrorHidesContent(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".env")
	if err := loadDotenv(path); err != nil {
		t.Errorf("file yang tidak ada bukan error: %v", err)
	}
	const secret = "RAHASIA123"
	if err := os.WriteFile(path, []byte("API_SECRET "+secret+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := loadDotenv(path); err == nil || strings.Contains(err.Error(), secret) {
		t.Errorf("err=%v", err)
	}
}

func TestDLSettings(t *testing.T) {
	for _, tc := range []struct {
		url, sizing string
		ok          bool
	}{{"", "", true}, {"http://127.0.0.1:8000", "true", true}, {"127.0.0.1:8000", "", false}, {"", "true", false}} {
		_, err := FromEnv(func(k string) string {
			return map[string]string{"DL_URL": tc.url, "DL_SIZING": tc.sizing}[k]
		})
		if (err == nil) != tc.ok {
			t.Errorf("DL_URL=%q DL_SIZING=%q: %v", tc.url, tc.sizing, err)
		}
	}
}

func TestLiveBlock(t *testing.T) {
	for want, m := range map[string]map[string]string{"API_KEY": {}, "": {"API_KEY": "k", "API_SECRET": "s"}} {
		c, err := FromEnv(env(m))
		if err != nil || (want == "") != (c.LiveBlock() == "") || !strings.Contains(c.LiveBlock(), want) {
			t.Errorf("mau %q: %v", want, err)
		}
	}
	// make paper tetap berjalan walau .env meminta live tanpa izin lengkap.
	if c, err := FromEnv(env(map[string]string{"DRY_RUN": "false", "PAPER_ONLY": "true"})); err != nil || !c.PaperOnly {
		t.Errorf("%v", err)
	}
}
