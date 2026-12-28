// Command bot menjalankan bot trading.
package main

import (
	"context"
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
	"safe-mode/internal/ratelimit"
	"safe-mode/internal/risk"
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
	var ex exchange.Exchange
	acct := account.Fixed(account.Live)
	if cfg.DryRun {
		// API key tidak diteruskan ke simulasi, sehingga mode simulasi mustahil mengirim order.
		public := indodax.New(cfg.PublicURL, cfg.TapiURL, "", "")
		public.SellTax, public.Gate = tax, gate
		ex, err = paper.New(public, filepath.Join(cfg.DataDir, "paper.json"), cfg.PaperBalance)
		if err != nil {
			return err
		}
		acct = account.Fixed(account.Off)
		if cfg.APIKey != "" && cfg.APISecret != "" && cfg.APIToken != "" {
			// Hanya fungsi baca saldo yang keluar dari sini.
			acct = account.New(indodax.New(cfg.PublicURL, cfg.TapiURL, cfg.APIKey, cfg.APISecret).Balances, public.Prices)
		}
	} else {
		private := indodax.New(cfg.PublicURL, cfg.TapiURL, cfg.APIKey, cfg.APISecret)
		private.SellTax, private.Gate = tax, gate
		ex = private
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
	eng, err := engine.New(ecfg, ex, db, state, tg)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	log.Printf("mode %s, pair %v, candle %d menit, stop %.1f ATR, risiko %.1f%% per posisi", cfg.Mode(), cfg.Pairs, cfg.Timeframe, cfg.StopATR, cfg.RiskPct)
	if cfg.Timeframe != 240 {
		log.Print("PERHATIAN: strategi hanya diuji pada candle 240 menit")
	}
	if !cfg.DryRun {
		log.Print("PERHATIAN: mode live, order memakai uang sungguhan")
	}
	if cfg.APIToken == "" {
		log.Print("API dashboard nonaktif karena API_TOKEN kosong")
	} else {
		done, err := api.Serve(ctx, cfg.APIAddr, api.Handler(eng, acct.Snapshot, cfg.APIToken, cfg.CORSOrigins))
		if err != nil {
			return err
		}
		defer func() { stop(); <-done }()
		log.Printf("API dashboard di http://%s", cfg.APIAddr)
	}
	go acct.Run(ctx)
	eng.Run(ctx)
	log.Print("bot berhenti dengan rapi")
	return nil
}
