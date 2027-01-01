// Command bot menjalankan bot trading.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"html"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"safe-mode/internal/account"
	"safe-mode/internal/advisor"
	"safe-mode/internal/api"
	"safe-mode/internal/config"
	"safe-mode/internal/engine"
	"safe-mode/internal/exchange"
	"safe-mode/internal/exchange/indodax"
	"safe-mode/internal/exchange/paper"
	"safe-mode/internal/forward"
	"safe-mode/internal/hourly"
	"safe-mode/internal/mode"
	"safe-mode/internal/notify"
	"safe-mode/internal/outlook"
	"safe-mode/internal/ratelimit"
	"safe-mode/internal/risk"
	"safe-mode/internal/scan"
	"safe-mode/internal/store"
	"safe-mode/internal/watch"
	"safe-mode/internal/webclient"
)

func main() {
	log.SetFlags(log.Ldate | log.Ltime)
	test := flag.Bool("tes-notifikasi", false, "mengirim satu pesan percobaan ke Telegram, tanpa menjalankan bot")
	watching := flag.Bool("pantau", false, "memeriksa bot yang sedang berjalan sekali, lalu memberi tahu bila bermasalah")
	flag.Parse()
	if flag.NArg() > 0 {
		log.Fatalf("argumen tidak dikenal: %s", flag.Arg(0))
	}
	if *test || *watching {
		if err := alert(*test); err != nil {
			log.Fatalf("notifikasi: %v", err)
		}
		return
	}
	if err := run(); err != nil {
		log.Fatalf("bot berhenti: %v", err)
	}
}

// alert menjalankan -tes-notifikasi atau -pantau. Keduanya tidak menyentuh order maupun state bot.
func alert(test bool) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	tg := notify.NewTelegram(notify.API, cfg.TelegramToken, cfg.TelegramChatID)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Second)
	defer cancel()
	switch { // percobaan diminta pengguna, jadi dikirim kapan pun
	case test && tg == nil:
		return errors.New("TELEGRAM_BOT_TOKEN atau TELEGRAM_CHAT_ID belum diisi di .env")
	case test:
		if err := tg.Send(ctx, "🔔 <b>Percobaan berhasil</b>\nNotifikasi bot trading akan muncul di sini."); err != nil {
			return err
		}
		log.Print("pesan percobaan terkirim")
		return nil
	}
	// Detak berarti servernya hidup, jadi dikirim walau botnya bermasalah.
	if err := beat(ctx, cfg.HeartbeatURL); err != nil {
		log.Printf("detak ke pemantau luar gagal: %v", err)
	}
	if tg == nil || cfg.APIToken == "" {
		return nil
	}
	hours, night := notifyHours(cfg), notify.NewNight(cfg.DataDir)
	tg.During(hours, night)
	// Biasanya rekap malam ikut laporan pertama pagi. Bila botnya mati, dikirim dari sini.
	if now := time.Now(); !hours.Quiet(now) && now.Sub(hours.Opening(now)) > 15*time.Minute {
		if events := night.Take(); len(events) > 0 {
			if err := tg.Send(ctx, "🌙 <b>Kejadian semalam</b>\n"+notify.List(events, cfg.Zone)); err != nil {
				return errors.Join(err, night.Add(events...))
			}
		}
	}
	return watch.Watch{URL: "http://" + cfg.APIAddr, Token: cfg.APIToken, Dir: cfg.DataDir, Send: tg.Send,
		Tries: 3, Pause: 20 * time.Second, Now: time.Now, Boot: boot, Zone: cfg.Zone, Urgent: tg.SendUrgent}.Run(ctx)
}

func notifyHours(cfg *config.Config) notify.Hours {
	return notify.Hours{From: cfg.NotifyFrom, To: cfg.NotifyTo, Zone: cfg.Zone}
}

// beat menghubungi pemantau luar tanpa mengirim data apa pun.
func beat(ctx context.Context, address string) error {
	if address == "" {
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return errors.New("HEARTBEAT_URL tidak valid")
	}
	resp, err := webclient.New(10*time.Second, false).Do(req)
	if err != nil {
		// Siapa pun yang tahu alamatnya bisa memalsukan detak, jadi alamatnya tidak dicatat.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return nil
}

// boot mengembalikan id dan waktu server terakhir menyala.
func boot() (string, time.Time) {
	id, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return "", time.Time{}
	}
	var up float64
	if s, err := os.ReadFile("/proc/uptime"); err != nil {
		return "", time.Time{}
	} else if _, err := fmt.Sscan(string(s), &up); err != nil {
		return "", time.Time{}
	}
	return strings.TrimSpace(string(id)), time.Now().Add(-time.Duration(up * float64(time.Second)))
}

// farewell membedakan bot yang dihentikan sendiri dengan server yang sedang dimatikan.
func farewell() string {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, _ := exec.CommandContext(ctx, "systemctl", "is-system-running").Output() // kode keluarnya bukan 0 saat dimatikan
	if strings.TrimSpace(string(out)) == "stopping" {
		return "🔌 <b>Server sedang dimatikan atau restart</b>\n🛡 Stop loss tidak dijaga sampai server menyala lagi."
	}
	return "⏹ <b>Bot berhenti</b>\n🛡 Stop loss tidak dijaga sampai bot menyala lagi."
}

// summary adalah satu baris keadaan bot untuk laporan per jam.
func (s *shared) summary() string {
	eng := s.engine.Load()
	if eng == nil {
		return ""
	}
	st, held := eng.Status(), 0
	for _, p := range st.Pairs {
		if p.Position != nil {
			held++
		}
	}
	line := fmt.Sprintf("💼 <b>Rp%s</b> · %s · memegang %d koin", rupiah(st.Equity), modeNames[st.Mode], held)
	switch {
	case st.Paused:
		line += "\n⏸ Pembelian sedang dijeda"
	case st.Halted:
		line += "\n⛔ Batas rugi harian tercapai"
	}
	return line
}

var modeNames = map[string]string{mode.Watch: "pantau", mode.Paper: "simulasi", mode.Live: "uang sungguhan"}

func rupiah(v float64) string {
	s := fmt.Sprintf("%.0f", v)
	for i := len(s) - 3; i > 0 && s[i-1] != '-'; i -= 3 {
		s = s[:i] + "." + s[i:]
	}
	return s
}

var details = strings.NewReplacer(" @ ", "\n💵 Harga ", ", stop loss ", "\n🛡 Stop loss ", ". Hasil ", "\n📊 Hasil ", "terbeli ", "📦 Jumlah ", "terjual ", "📦 Jumlah ")

// message menyusun pesan Telegram; kosong berarti tidak perlu dikirim.
func message(m, kind, text string, urgent bool) string {
	coin := ""
	if pair, rest, ok := strings.Cut(text, ": "); ok && exchange.ValidPair(pair) {
		coin, text = " "+strings.ToUpper(strings.TrimSuffix(pair, "_idr")), rest
	}
	text = html.EscapeString(text)
	title := ""
	switch kind {
	case "buy":
		title, text = "🟢 <b>BELI"+coin+"</b>", details.Replace(text)
	case "sell":
		title = "💰 <b>JUAL" + coin + ", UNTUNG</b>"
		if strings.Contains(text, "(-") {
			title = "🔻 <b>JUAL" + coin + ", RUGI</b>"
		}
		text = details.Replace(text)
	case "warn":
		title = "⚠️ <b>PERHATIAN" + coin + "</b>"
		if urgent {
			title = "🚨 <b>BAHAYA" + coin + "</b>"
		}
	case "info":
		title = "ℹ️ <b>Info" + coin + "</b>"
	default: // order yang baru dipasang belum tentu terbeli
		return ""
	}
	return title + "\n" + text + "\n<i>Mode " + modeNames[m] + "</i>"
}

// hello memberi tahu bot menyala. Bot yang terus gagal dan dimulai ulang tidak boleh membanjiri chat.
func (s *shared) hello(m string) {
	if s.greeted {
		return
	}
	s.greeted = true
	path := filepath.Join(s.cfg.DataDir, "terakhir-menyala")
	if f, err := os.Stat(path); err == nil && time.Since(f.ModTime()) < 10*time.Minute {
		return
	}
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		log.Printf("notifikasi: %v", err)
	}
	s.tg.Notify("🚀 <b>Bot menyala</b>\nMode " + modeNames[m] + ", siap memantau pasar.")
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	lock, err := store.Lock(cfg.DataDir)
	if err != nil {
		return err
	}
	defer lock.Close()
	gate := ratelimit.New(filepath.Join(cfg.DataDir, "ratelimit"))
	market := indodax.New(cfg.PublicURL)
	market.SellTax, market.Gate = cfg.SellTaxPct/100, gate
	modes, err := mode.Open(mode.Options{Dir: cfg.DataDir, DryRun: cfg.DryRun, Forced: cfg.PaperOnly, LiveBlock: cfg.LiveBlock(),
		CheckLive: func(ctx context.Context) error {
			return canTrade(ctx, indodax.NewTrader(market, cfg.APIURL, cfg.APIKey, cfg.APISecret))
		}})
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// Pemindai dan peringkat tidak bergantung pada mode, jadi tidak diulang saat berganti.
	tg := notify.NewTelegram(notify.API, cfg.TelegramToken, cfg.TelegramChatID).During(notifyHours(cfg), notify.NewNight(cfg.DataDir))
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		tg.Close(ctx)
	}()
	sh := &shared{cfg: cfg, market: market, modes: modes, tg: tg, agent: advisor.NewAgent(cfg.DLURL), rl: cfg.RLMode}
	if cfg.DLURL == "" || cfg.Timeframe != 240 {
		sh.rl = "off"
	}
	sh.consent = cfg.RLConsent && sh.rl == "decide"
	if sh.consent && cfg.ScanMode == "trade" {
		cfg.ScanMode = "watch" // agen belum mempelajari koin di luar daftar utama
	}
	sh.scanner = scan.New(scan.Config{Mode: cfg.ScanMode, Dir: cfg.DataDir, Timeframe: cfg.Timeframe, StopATR: cfg.StopATR,
		MinVolume: cfg.ScanVolume, Core: cfg.Pairs}, market)
	var model outlook.Forecaster
	if cfg.DLURL != "" && cfg.Timeframe == 240 && cfg.ScanMode != "off" {
		model = sh.agent
	}
	sh.ranker = outlook.New(model, market, cfg.DataDir, cfg.Pairs, sh.scanner.Result)
	go sh.scanner.Run(ctx)
	go sh.ranker.Run(ctx)
	// Laporan memakai candle 15 menit yang diunduh ranker.
	if tg != nil && model != nil && cfg.HourlyReport {
		done := make(chan struct{})
		go func() {
			defer close(done)
			hourly.Reporter{Model: sh.agent, Dir: cfg.DataDir, Pairs: cfg.Pairs, Hours: notifyHours(cfg), Night: notify.NewNight(cfg.DataDir).Take,
				Zone: cfg.Zone, Send: tg.Silent, Bot: sh.summary, Now: time.Now}.Run(ctx)
		}()
		defer func() { stop(); <-done }() // sebelum antrean Telegram ditutup
	}

	if tg != nil {
		done := make(chan struct{})
		go func() {
			defer close(done)
			forward.Reporter{Dir: cfg.DataDir, Hours: notifyHours(cfg), Zone: cfg.Zone, Send: tg.Notify, Now: time.Now}.Run(ctx)
		}()
		defer func() { stop(); <-done }() // sebelum antrean Telegram ditutup
	}

	last := ""
	for {
		now := modes.Info().Mode
		left, began, err := sh.session(ctx, now)
		if err != nil {
			// Mode baru yang gagal dimulai tidak boleh mematikan bot.
			if began || last == "" || last == now || ctx.Err() != nil {
				return err
			}
			log.Printf("mode %s gagal dimulai, kembali ke %s: %v", now, last, err)
			modes.Revert(last, err)
			last = ""
			continue
		}
		next := modes.Finish(left)
		if ctx.Err() != nil || next == "" {
			break
		}
		log.Printf("mode diganti: %s -> %s", now, next)
		tg.Notify("🔀 <b>Mode bot diganti</b>\n" + modeNames[now] + " ➜ <b>" + modeNames[next] + "</b>")
		last = now
	}
	log.Print("bot berhenti dengan rapi")
	tg.Notify(farewell())
	return nil
}

// shared adalah bagian yang tetap hidup saat mode berganti.
type shared struct {
	cfg     *config.Config
	market  *indodax.Client
	modes   *mode.Switch
	tg      *notify.Telegram
	greeted bool
	engine  atomic.Pointer[engine.Engine]
	agent   *advisor.Agent
	rl      string
	consent bool // pembelian wajib disetujui agen
	scanner *scan.Scanner
	ranker  *outlook.Ranker
}

// session menjalankan bot dalam satu mode sampai mode diganti atau bot diminta berhenti.
// Hasilnya jumlah posisi dan order yang tersisa, dan apakah sesinya sempat berjalan.
func (s *shared) session(parent context.Context, m string) (left int, began bool, err error) {
	cfg := *s.cfg
	cfg.DryRun, cfg.Watch = m != mode.Live, m == mode.Watch
	db, state, err := store.Open(cfg.DataDir, cfg.Mode())
	if err != nil {
		return 0, false, err
	}
	var ex exchange.Exchange
	acct := account.Fixed(account.Live)
	if cfg.DryRun {
		// API key tidak diteruskan ke simulasi, sehingga mode simulasi mustahil mengirim order.
		ex, err = paper.New(s.market, filepath.Join(cfg.DataDir, "paper.json"), cfg.PaperBalance)
		if err != nil {
			return 0, false, err
		}
		acct = account.Fixed(account.Off)
		if cfg.APIKey != "" && cfg.APISecret != "" && cfg.APIToken != "" {
			// Hanya fungsi baca saldo yang keluar dari sini.
			acct = account.New(indodax.NewAccount(cfg.APIURL, cfg.APIKey, cfg.APISecret).Balances, s.market.Prices)
		}
	} else {
		trader := indodax.NewTrader(s.market, cfg.APIURL, cfg.APIKey, cfg.APISecret)
		if err := checkKey(trader); err != nil {
			return 0, false, err
		}
		ex = trader
	}

	ecfg := engine.Config{Mode: cfg.Mode(), Watch: cfg.Watch, Pairs: cfg.Pairs, Timeframe: cfg.Timeframe,
		Interval: cfg.PollInterval, Policy: risk.FromConfig(&cfg), Sizing: cfg.DLSizing,
		Candidates: s.scanner.Candidates, Order: s.ranker.Order,
		Notify: func(kind, text string, urgent bool) {
			switch msg := message(m, kind, text, urgent); {
			case msg == "":
			case urgent && m == mode.Live: // simulasi tidak memakai uang, jadi tidak pernah mendesak
				s.tg.Urgent(msg)
			default:
				s.tg.Notify(msg)
			}
		}}
	if cfg.DLURL != "" && cfg.Timeframe != 240 {
		log.Print("prediksi deep learning dimatikan: modelnya hanya untuk candle 240 menit")
	} else if cfg.DLURL != "" {
		ecfg.Advisor = advisor.New(cfg.DLURL)
		log.Printf("prediksi deep learning dari %s, mengatur ukuran posisi: %t", cfg.DLURL, cfg.DLSizing)
	}
	if s.rl != "off" {
		ecfg.Agent, ecfg.AgentDecides, ecfg.AgentConsent = s.agent, s.rl == "decide", s.consent
		if cfg.ScanMode == "off" {
			log.Print("PERHATIAN: SCAN_COINS=off, agen tidak mendapat candle baru untuk belajar")
		}
	}
	report := advisor.NewMonitor(s.rl, cfg.DryRun, s.consent, s.agent)
	log.Printf("agen reinforcement learning: %s, pembelian wajib disetujui agen: %t", s.rl, s.consent)
	eng, err := engine.New(ecfg, ex, db, state)
	if err != nil {
		return 0, false, err
	}

	ctx, stop := context.WithCancel(parent)
	defer stop()
	log.Printf("mode %s, pair %v, candle %d menit, stop %.1f ATR, risiko %.1f%% per posisi", m, cfg.Pairs, cfg.Timeframe, cfg.StopATR, cfg.RiskPct)
	log.Printf("pemindai semua koin: %s, nilai beli minimal Rp%.0f, paling banyak %d koin", cfg.ScanMode, cfg.MinModal, cfg.MaxPositions)
	if cfg.Timeframe != 240 {
		log.Print("PERHATIAN: strategi hanya diuji pada candle 240 menit")
	}
	if !cfg.DryRun {
		log.Print("PERHATIAN: mode live, order memakai uang sungguhan")
	}
	coins := func() scan.Result {
		r := s.scanner.Result()
		if cfg.Watch && r.Mode == "trade" {
			r.Mode = "watch"
		}
		return r
	}
	if cfg.APIToken == "" {
		log.Print("API dashboard nonaktif karena API_TOKEN kosong")
	} else {
		done, err := api.Serve(ctx, cfg.APIAddr, api.Handler(eng, acct.Snapshot, coins, report.Status, s.ranker.Board, s.modes, cfg.APIToken, cfg.CORSOrigins))
		if err != nil {
			return 0, false, err
		}
		defer func() { stop(); <-done }()
		log.Printf("API dashboard di http://%s", cfg.APIAddr)
	}
	// API tetap menjawab sampai siklus terakhir selesai.
	trading, halt := context.WithCancel(ctx)
	defer halt()
	if err := s.modes.Begin(eng.Open, halt); err != nil {
		return 0, false, fmt.Errorf("menyimpan mode: %w", err)
	}
	s.engine.Store(eng)
	s.hello(m)
	go acct.Run(ctx)
	go report.Run(ctx)
	eng.Run(trading)
	return eng.Open(), true, nil
}

// canTrade memastikan API key bisa trading sebelum pindah ke mode live.
func canTrade(ctx context.Context, t *indodax.Trader) error {
	p, err := t.Permissions(ctx)
	switch {
	case exchange.Late(err):
		return errors.New("jaringan ke Indodax terlalu lambat, coba lagi")
	case exchange.Rejected(err):
		return errors.New("key ditolak Indodax")
	case err != nil:
		return errors.New("Indodax tidak menjawab, coba lagi")
	case !p.Trade:
		return errors.New("key tidak punya izin Spot Trading; aktifkan di https://indodax.com/trade_api")
	}
	return nil
}

// checkKey menolak key yang tidak bisa trading sebelum bot berjalan. Gangguan jaringan
// tidak menghentikan bot, karena mungkin ada posisi yang harus dijaga stop loss.
func checkKey(t *indodax.Trader) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	p, err := t.Permissions(ctx)
	switch {
	case exchange.Rejected(err) && !exchange.Late(err):
		return fmt.Errorf("API key ditolak: %w", err)
	case err != nil:
		log.Printf("izin API key belum bisa diperiksa: %v", err)
	case !p.Trade:
		return errors.New("API key tidak punya izin trading; aktifkan izin Spot Trading di https://indodax.com/trade_api")
	case p.Withdraw || p.WithdrawFiat:
		log.Print("PERHATIAN: API key ini bisa menarik dana. Bot tidak membutuhkannya; pakai key tanpa izin withdraw")
	}
	return nil
}
