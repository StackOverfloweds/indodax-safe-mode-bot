// Command bot menjalankan bot trading.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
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
	"safe-mode/internal/mode"
	"safe-mode/internal/notify"
	"safe-mode/internal/outlook"
	"safe-mode/internal/ratelimit"
	"safe-mode/internal/risk"
	"safe-mode/internal/scan"
	"safe-mode/internal/store"
	"safe-mode/internal/watch"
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
	switch {
	case test && tg == nil:
		return errors.New("TELEGRAM_BOT_TOKEN atau TELEGRAM_CHAT_ID belum diisi di .env")
	case test:
		if err := tg.Send(ctx, "Percobaan berhasil. Notifikasi bot trading akan muncul di sini."); err != nil {
			return err
		}
		log.Print("pesan percobaan terkirim")
		return nil
	case tg == nil || cfg.APIToken == "":
		return nil
	}
	return watch.Watch{URL: "http://" + cfg.APIAddr, Token: cfg.APIToken, Dir: cfg.DataDir, Send: tg.Send,
		Tries: 3, Pause: 20 * time.Second, Now: time.Now}.Run(ctx)
}

var modeNames = map[string]string{mode.Watch: "pantau", mode.Paper: "simulasi", mode.Live: "uang sungguhan"}

// message menyusun pesan Telegram; kosong berarti tidak perlu dikirim.
func message(m, kind, text string) string {
	title := map[string]string{"buy": "Beli", "sell": "Jual", "warn": "Perhatian", "info": "Info"}[kind]
	if title == "" { // order yang baru dipasang belum tentu terbeli
		return ""
	}
	return title + " (" + modeNames[m] + ")\n" + text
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
	s.tg.Notify("Bot menyala\nMode " + modeNames[m] + ".")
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
	tg := notify.NewTelegram(notify.API, cfg.TelegramToken, cfg.TelegramChatID)
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		tg.Close(ctx)
	}()
	sh := &shared{cfg: cfg, market: market, modes: modes, tg: tg, agent: advisor.NewAgent(cfg.DLURL), rl: cfg.RLMode}
	if cfg.DLURL == "" || cfg.Timeframe != 240 {
		sh.rl = "off"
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
		tg.Notify("Mode bot diganti\nDari " + modeNames[now] + " ke " + modeNames[next] + ".")
		last = now
	}
	log.Print("bot berhenti dengan rapi")
	tg.Notify("Bot berhenti\nStop loss tidak dijaga sampai bot menyala lagi.")
	return nil
}

// shared adalah bagian yang tetap hidup saat mode berganti.
type shared struct {
	cfg     *config.Config
	market  *indodax.Client
	modes   *mode.Switch
	tg      *notify.Telegram
	greeted bool
	agent   *advisor.Agent
	rl      string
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
		Notify: func(kind, text string) {
			if msg := message(m, kind, text); msg != "" {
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
		ecfg.Agent, ecfg.AgentDecides = s.agent, s.rl == "decide"
		if cfg.ScanMode == "off" {
			log.Print("PERHATIAN: SCAN_COINS=off, agen tidak mendapat candle baru untuk belajar")
		}
	}
	report := advisor.NewMonitor(s.rl, cfg.DryRun, s.agent)
	log.Printf("agen reinforcement learning: %s", s.rl)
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
