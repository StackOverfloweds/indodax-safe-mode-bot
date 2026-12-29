// Command bot menjalankan bot trading.
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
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
	"safe-mode/internal/notify"
	"safe-mode/internal/outlook"
	"safe-mode/internal/ratelimit"
	"safe-mode/internal/risk"
	"safe-mode/internal/scan"
	"safe-mode/internal/store"
)

func main() {
	log.SetFlags(log.Ldate | log.Ltime)
	if err := run(); err != nil {
		log.Fatalf("bot berhenti: %v", err)
	}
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
	db, state, err := store.Open(cfg.DataDir, cfg.Mode())
	if err != nil {
		return err
	}

	gate := ratelimit.New(filepath.Join(cfg.DataDir, "ratelimit"))
	tax := cfg.SellTaxPct / 100
	market := indodax.New(cfg.PublicURL)
	market.SellTax, market.Gate = tax, gate
	var ex exchange.Exchange
	acct := account.Fixed(account.Live)
	if cfg.DryRun {
		// API key tidak diteruskan ke simulasi, sehingga mode simulasi mustahil mengirim order.
		ex, err = paper.New(market, filepath.Join(cfg.DataDir, "paper.json"), cfg.PaperBalance)
		if err != nil {
			return err
		}
		acct = account.Fixed(account.Off)
		if cfg.APIKey != "" && cfg.APISecret != "" && cfg.APIToken != "" {
			// Hanya fungsi baca saldo yang keluar dari sini.
			acct = account.New(indodax.NewAccount(cfg.APIURL, cfg.APIKey, cfg.APISecret).Balances, market.Prices)
		}
	} else {
		trader := indodax.NewTrader(market, cfg.APIURL, cfg.APIKey, cfg.APISecret)
		if err := checkKey(trader); err != nil {
			return err
		}
		ex = trader
	}

	tg := notify.NewTelegram("https://api.telegram.org", cfg.TelegramToken, cfg.TelegramChatID)
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		tg.Close(ctx)
	}()
	ecfg := engine.Config{Mode: cfg.Mode(), Pairs: cfg.Pairs, Timeframe: cfg.Timeframe,
		Interval: cfg.PollInterval, Policy: risk.FromConfig(cfg), Sizing: cfg.DLSizing}
	if cfg.DLURL != "" && cfg.Timeframe != 240 {
		log.Print("prediksi deep learning dimatikan: modelnya hanya untuk candle 240 menit")
	} else if cfg.DLURL != "" {
		ecfg.Advisor = advisor.New(cfg.DLURL)
		log.Printf("prediksi deep learning dari %s, mengatur ukuran posisi: %t", cfg.DLURL, cfg.DLSizing)
	}
	rl := cfg.RLMode
	if cfg.DLURL == "" || cfg.Timeframe != 240 {
		rl = "off"
	}
	agent := advisor.NewAgent(cfg.DLURL)
	if rl != "off" {
		ecfg.Agent, ecfg.AgentDecides = agent, rl == "decide"
		if cfg.ScanMode == "off" {
			log.Print("PERHATIAN: SCAN_COINS=off, agen tidak mendapat candle baru untuk belajar")
		}
	}
	report := advisor.NewMonitor(rl, cfg.DryRun, agent)
	log.Printf("agen reinforcement learning: %s", rl)
	scanner := scan.New(scan.Config{Mode: cfg.ScanMode, Dir: cfg.DataDir, Timeframe: cfg.Timeframe, StopATR: cfg.StopATR,
		MinVolume: cfg.ScanVolume, Core: cfg.Pairs}, market)
	ecfg.Candidates = scanner.Candidates
	var model outlook.Forecaster
	if cfg.DLURL != "" && cfg.Timeframe == 240 && cfg.ScanMode != "off" {
		model = agent
	}
	ranker := outlook.New(model, market, cfg.DataDir, cfg.Pairs, scanner.Result)
	ecfg.Order = ranker.Order
	eng, err := engine.New(ecfg, ex, db, state, tg)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	log.Printf("mode %s, pair %v, candle %d menit, stop %.1f ATR, risiko %.1f%% per posisi", cfg.Mode(), cfg.Pairs, cfg.Timeframe, cfg.StopATR, cfg.RiskPct)
	log.Printf("pemindai semua koin: %s, nilai beli minimal Rp%.0f, paling banyak %d koin", cfg.ScanMode, cfg.MinModal, cfg.MaxPositions)
	if cfg.Timeframe != 240 {
		log.Print("PERHATIAN: strategi hanya diuji pada candle 240 menit")
	}
	if !cfg.DryRun {
		log.Print("PERHATIAN: mode live, order memakai uang sungguhan")
	}
	if cfg.APIToken == "" {
		log.Print("API dashboard nonaktif karena API_TOKEN kosong")
	} else {
		done, err := api.Serve(ctx, cfg.APIAddr, api.Handler(eng, acct.Snapshot, scanner.Result, report.Status, ranker.Board, cfg.APIToken, cfg.CORSOrigins))
		if err != nil {
			return err
		}
		defer func() { stop(); <-done }()
		log.Printf("API dashboard di http://%s", cfg.APIAddr)
	}
	go acct.Run(ctx)
	go scanner.Run(ctx)
	go report.Run(ctx)
	go ranker.Run(ctx)
	eng.Run(ctx)
	log.Print("bot berhenti dengan rapi")
	return nil
}

// checkKey menolak key yang tidak bisa trading sebelum bot berjalan. Gangguan jaringan
// tidak menghentikan bot, karena mungkin ada posisi yang harus dijaga stop loss.
func checkKey(t *indodax.Trader) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	p, err := t.Permissions(ctx)
	switch {
	case exchange.Rejected(err):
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
