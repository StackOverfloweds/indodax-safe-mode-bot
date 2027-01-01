// Package config memuat dan memvalidasi konfigurasi bot dari environment.
package config

import (
	"errors"
	"fmt"
	"math"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // server minimal bisa tidak punya data zona waktu

	"github.com/joho/godotenv"

	"safe-mode/internal/exchange"
)

// LiveConfirmation harus diisi pada LIVE_CONFIRM bila bot langsung dimulai dengan DRY_RUN=false.
// Dari dashboard, izinnya adalah kalimat yang diketik pengguna (mode.Phrase).
const LiveConfirmation = "SAYA_PAHAM_RISIKONYA"

// DefaultPairs adalah sepuluh koin likuid yang dipakai saat menguji strategi.
const DefaultPairs = "btc_idr,eth_idr,xrp_idr,doge_idr,bnb_idr,ada_idr,ltc_idr,sol_idr,trx_idr,link_idr"

const minTokenLength = 24

// Config berisi seluruh pengaturan bot.
type Config struct {
	DryRun    bool
	PaperOnly bool // make paper: tidak bisa diganti ke uang sungguhan
	Watch     bool // hanya memantau; diatur saat berjalan
	LiveOK    bool // LIVE_CONFIRM diisi benar
	APIKey    string
	APISecret string
	PublicURL string
	APIURL    string // Trade API v2, untuk saldo dan order
	DataDir   string

	Pairs        []string
	Timeframe    int     // menit per candle
	ScanMode     string  // trade, watch, off
	ScanVolume   float64 // rupiah per hari agar koin di luar Pairs boleh dibeli
	PollInterval time.Duration

	TakeProfitPct  float64 // 0 = nonaktif
	StopATR        float64 // jarak stop dalam kelipatan ATR
	RiskPct        float64 // persen jatah modal yang hilang bila stop kena
	MaxDailyLoss   float64 // persen dari modal, 0 = nonaktif
	MaxLossStreak  int     // rugi beruntun sebelum pembelian dijeda, 0 = nonaktif
	MaxDrawdown    float64 // persen modal yang hilang dari puncak hasil trading, 0 = nonaktif
	LossPause      time.Duration
	MaxSpread      float64 // persen, 0 = nonaktif
	Modal          float64 // jatah IDR per pair, 0 = ekuitas dibagi rata
	MaxPositionPct float64 // persen modal yang boleh dipakai per entry
	MinModal       float64 // nilai beli terkecil
	MaxPositions   int     // koin yang dipegang sekaligus
	SellTaxPct     float64 // PPh final atas nilai jual
	BuyCooldown    time.Duration
	SellCooldown   time.Duration
	EntryTTL       time.Duration
	PaperBalance   float64

	DLURL    string // layanan prediksi, kosong = nonaktif
	DLSizing bool   // prediksi boleh mengecilkan posisi
	RLMode   string // agen: decide, watch, off
	// RLConsent: pembelian wajib disetujui agen. Hanya berlaku bila RLMode decide.
	RLConsent bool

	TelegramToken, TelegramChatID string // kosong = tanpa notifikasi
	HourlyReport                  bool
	NotifyFrom, NotifyTo          int            // jam pesan boleh dikirim
	Zone                          *time.Location // zona waktu di pesan
	HeartbeatURL                  string         // pemantau di luar server; kosong = nonaktif

	APIAddr     string
	APIToken    string
	CORSOrigins []string
}

// Load membaca .env (bila ada) lalu environment.
func Load() (*Config, error) {
	if err := loadDotenv(".env"); err != nil {
		return nil, err
	}
	return FromEnv(os.Getenv)
}

// LoadPaper seperti Load tetapi selalu mode simulasi dan tanpa kredensial, apa pun
// isi .env. Dipakai alat yang tidak boleh memasang order.
func LoadPaper() (*Config, error) {
	if err := loadDotenv(".env"); err != nil {
		return nil, err
	}
	return FromEnv(paperEnv(os.Getenv))
}

func paperEnv(getenv func(string) string) func(string) string {
	return func(k string) string {
		switch k {
		case "DRY_RUN":
			return "true"
		case "API_KEY", "API_SECRET":
			return ""
		}
		return getenv(k)
	}
}

// loadDotenv tidak meneruskan error parser karena pesannya memuat potongan isi file.
func loadDotenv(path string) error {
	err := godotenv.Load(path)
	if err == nil || errors.Is(err, os.ErrNotExist) {
		return nil
	}
	var pathErr *os.PathError
	if errors.As(err, &pathErr) {
		return fmt.Errorf("membaca .env: %w", pathErr)
	}
	return errors.New("membaca .env: format tidak valid (isi tidak ditampilkan karena bisa memuat rahasia)")
}

// FromEnv membangun Config dari fungsi pembaca variabel, sehingga mudah diuji.
func FromEnv(getenv func(string) string) (*Config, error) {
	r := &reader{getenv: getenv}
	cfg := &Config{
		DryRun:    r.boolean("DRY_RUN", true),
		PaperOnly: r.boolean("PAPER_ONLY", false),
		LiveOK:    getenv("LIVE_CONFIRM") == LiveConfirmation,
		APIKey:    r.str("API_KEY", ""),
		APISecret: r.str("API_SECRET", ""),
		PublicURL: strings.TrimRight(r.str("INDODAX_PUBLIC_URL", "https://indodax.com"), "/"),
		APIURL:    r.str("INDODAX_API_URL", "https://api.indodax.com"),
		DataDir:   r.str("DATA_DIR", "data"),

		Pairs:        r.list("TRADING_PAIRS", DefaultPairs),
		Timeframe:    r.integer("TIMEFRAME_MINUTES", 240),
		ScanMode:     r.str("SCAN_COINS", "trade"),
		ScanVolume:   r.float("SCAN_MIN_VOLUME_IDR", 500_000_000),
		PollInterval: r.seconds("POLL_DELAY_SECONDS", 10),

		TakeProfitPct:  r.float("TAKE_PROFIT_PERCENT", 0),
		StopATR:        r.float("STOP_ATR", 5),
		RiskPct:        r.float("RISK_PER_TRADE_PERCENT", 4),
		MaxDailyLoss:   r.float("MAX_DAILY_LOSS_PERCENT", 5),
		MaxLossStreak:  r.integer("MAX_LOSS_STREAK", 0),
		MaxDrawdown:    r.float("MAX_DRAWDOWN_PERCENT", 0),
		LossPause:      time.Duration(r.integer("LOSS_PAUSE_HOURS", 168)) * time.Hour,
		MaxSpread:      r.float("MAX_SPREAD_PERCENT", 0),
		Modal:          r.float("MODAL_IDR", 0),
		MaxPositionPct: r.float("MAX_POSITION_PERCENT", 100),
		MinModal:       r.float("MIN_MODAL", 50000),
		MaxPositions:   r.integer("MAX_POSITIONS", 10),
		SellTaxPct:     r.float("SELL_TAX_PERCENT", 0.21),
		BuyCooldown:    r.seconds("BUY_COOLDOWN_SECONDS", 120),
		SellCooldown:   r.seconds("SELL_COOLDOWN_SECONDS", 120),
		EntryTTL:       r.seconds("ENTRY_TTL_SECONDS", 900),
		PaperBalance:   r.float("PAPER_BALANCE_IDR", 1000000),

		DLURL:     r.str("DL_URL", ""),
		DLSizing:  r.boolean("DL_SIZING", false),
		RLMode:    r.str("RL_MODE", "decide"),
		RLConsent: r.boolean("RL_CONSENT", true),

		TelegramToken:  r.str("TELEGRAM_BOT_TOKEN", ""),
		TelegramChatID: r.str("TELEGRAM_CHAT_ID", ""),
		HourlyReport:   r.boolean("HOURLY_REPORT", true),
		HeartbeatURL:   r.str("HEARTBEAT_URL", ""),

		APIAddr:     r.str("API_ADDR", "127.0.0.1:8080"),
		APIToken:    r.str("API_TOKEN", ""),
		CORSOrigins: r.list("CORS_ORIGINS", "http://localhost:5173,http://127.0.0.1:5173"),
	}
	var err error
	if cfg.Zone, err = time.LoadLocation(r.str("NOTIFY_TIMEZONE", "Asia/Jakarta")); err != nil {
		r.fail("NOTIFY_TIMEZONE tidak dikenal; contoh: Asia/Jakarta, Asia/Makassar, Asia/Jayapura")
	}
	hours := r.str("NOTIFY_HOURS", "7-22")
	if a, b, ok := strings.Cut(hours, "-"); ok {
		from, err1 := strconv.Atoi(strings.TrimSpace(a))
		to, err2 := strconv.Atoi(strings.TrimSpace(b))
		if err1 == nil && err2 == nil && from >= 0 && from < to && to <= 24 {
			cfg.NotifyFrom, cfg.NotifyTo = from, to
		}
	}
	if cfg.NotifyTo == 0 {
		r.fail("NOTIFY_HOURS: %q tidak valid; contoh: 7-22, atau 0-24 untuk selalu", hours)
	}
	if cfg.HeartbeatURL != "" && !strings.HasPrefix(cfg.HeartbeatURL, "https://") {
		r.fail("HEARTBEAT_URL harus diawali https://")
	}
	r.check(cfg)
	if !cfg.DryRun && !cfg.PaperOnly {
		if cfg.APIKey == "" || cfg.APISecret == "" {
			r.fail("mode live membutuhkan API_KEY dan API_SECRET")
		}
		if !cfg.LiveOK {
			r.fail("DRY_RUN=false memasang order dengan uang sungguhan; isi LIVE_CONFIRM=%s bila memang itu maksudnya, atau pakai DRY_RUN=true", LiveConfirmation)
		}
	}
	if len(r.errs) > 0 {
		return nil, errors.Join(r.errs...)
	}
	return cfg, nil
}

// Mode mengembalikan "paper" atau "live".
func (c *Config) Mode() string {
	if c.DryRun {
		return "paper"
	}
	return "live"
}

// LiveBlock menyebut syarat di .env yang belum dipenuhi untuk mode live; kosong bila lengkap.
func (c *Config) LiveBlock() string {
	if c.APIKey == "" || c.APISecret == "" {
		return "API_KEY dan API_SECRET belum diisi di .env"
	}
	return ""
}

func (r *reader) check(c *Config) {
	if len(c.Pairs) == 0 {
		r.fail("TRADING_PAIRS kosong")
	}
	seen := map[string]bool{}
	for _, p := range c.Pairs {
		if !exchange.ValidPair(p) {
			r.fail("TRADING_PAIRS: %q bukan pair IDR yang valid (contoh: btc_idr)", p)
		}
		if seen[p] {
			r.fail("TRADING_PAIRS: %q ditulis dua kali", p)
		}
		seen[p] = true
	}
	switch c.Timeframe {
	case 1, 15, 30, 60, 240:
	default:
		r.fail("TIMEFRAME_MINUTES harus 1, 15, 30, 60, atau 240")
	}
	if c.PollInterval < time.Second {
		r.fail("POLL_DELAY_SECONDS minimal 1")
	}
	if c.BuyCooldown < 0 || c.SellCooldown < 0 || c.EntryTTL <= 0 {
		r.fail("cooldown tidak boleh negatif dan ENTRY_TTL_SECONDS harus lebih dari 0")
	}
	if c.TakeProfitPct < 0 {
		r.fail("TAKE_PROFIT_PERCENT tidak boleh negatif (0 = nonaktif)")
	}
	if c.StopATR <= 0 || c.RiskPct <= 0 || c.RiskPct > 100 {
		r.fail("STOP_ATR harus lebih dari 0 dan RISK_PER_TRADE_PERCENT di antara 0 dan 100")
	}
	if c.SellTaxPct < 0 || c.SellTaxPct > 10 {
		r.fail("SELL_TAX_PERCENT harus 0 sampai 10")
	}
	if c.MaxDailyLoss < 0 || c.MaxDailyLoss > 100 {
		r.fail("MAX_DAILY_LOSS_PERCENT harus 0 sampai 100")
	}
	if c.MaxLossStreak < 0 || c.MaxDrawdown < 0 || c.MaxDrawdown > 100 || c.MaxSpread < 0 {
		r.fail("MAX_LOSS_STREAK, MAX_DRAWDOWN_PERCENT (0 sampai 100), dan MAX_SPREAD_PERCENT tidak boleh negatif (0 = nonaktif)")
	}
	if h := c.LossPause.Hours(); h < 1 || h > 24*90 {
		r.fail("LOSS_PAUSE_HOURS harus 1 sampai 2160")
	}
	if c.MaxPositionPct <= 0 || c.MaxPositionPct > 100 {
		r.fail("MAX_POSITION_PERCENT harus di atas 0 dan maksimal 100")
	}
	if c.Modal < 0 || c.MinModal <= 0 || c.PaperBalance <= 0 {
		r.fail("MODAL_IDR tidak boleh negatif; MIN_MODAL dan PAPER_BALANCE_IDR harus lebih dari 0")
	}
	if c.MaxPositions < 1 {
		r.fail("MAX_POSITIONS minimal 1")
	}
	switch c.ScanMode {
	case "trade", "watch", "off":
	default:
		r.fail("SCAN_COINS harus trade, watch, atau off")
	}
	if c.ScanVolume < 0 {
		r.fail("SCAN_MIN_VOLUME_IDR tidak boleh negatif")
	}
	if u, err := url.Parse(c.DLURL); c.DLURL != "" && (err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "") {
		r.fail("DL_URL harus berupa alamat http, misalnya http://127.0.0.1:8000")
	}
	switch c.RLMode {
	case "decide", "watch", "off":
	default:
		r.fail("RL_MODE harus decide, watch, atau off")
	}
	if c.DLSizing && c.DLURL == "" {
		r.fail("DL_SIZING=true membutuhkan DL_URL")
	}
	if c.APIToken != "" && len(c.APIToken) < minTokenLength {
		r.fail("API_TOKEN minimal %d karakter (contoh: openssl rand -hex 32)", minTokenLength)
	}
	for _, o := range c.CORSOrigins {
		if o == "*" {
			r.fail("CORS_ORIGINS tidak boleh *; tulis origin dashboard secara eksplisit")
		}
	}
}

// reader mengumpulkan semua kesalahan agar pengguna memperbaikinya sekaligus.
type reader struct {
	getenv func(string) string
	errs   []error
}

func (r *reader) fail(format string, args ...any) {
	r.errs = append(r.errs, fmt.Errorf(format, args...))
}

func (r *reader) str(key, def string) string {
	if v := strings.TrimSpace(r.getenv(key)); v != "" {
		return v
	}
	return def
}

func (r *reader) list(key, def string) []string {
	var out []string
	for _, v := range strings.Split(r.str(key, def), ",") {
		if v = strings.ToLower(strings.TrimSpace(v)); v != "" {
			out = append(out, v)
		}
	}
	return out
}

func (r *reader) boolean(key string, def bool) bool {
	v := r.str(key, "")
	if v == "" {
		return def
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		r.fail("%s: %q bukan true/false", key, v)
		return def
	}
	return b
}

func (r *reader) integer(key string, def int) int {
	v := r.str(key, "")
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		r.fail("%s: %q bukan bilangan bulat", key, v)
		return def
	}
	return n
}

func (r *reader) float(key string, def float64) float64 {
	v := r.str(key, "")
	if v == "" {
		return def
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		r.fail("%s: %q bukan angka", key, v)
		return def
	}
	return f
}

func (r *reader) seconds(key string, def int) time.Duration {
	return time.Duration(r.integer(key, def)) * time.Second
}
