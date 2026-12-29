// Command backtest menguji strategi pada candle historis Indodax. Tidak pernah memasang order.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"path/filepath"
	"time"

	"safe-mode/internal/advisor"
	"safe-mode/internal/backtest"
	"safe-mode/internal/config"
	"safe-mode/internal/exchange"
	"safe-mode/internal/exchange/indodax"
	"safe-mode/internal/history"
	"safe-mode/internal/ratelimit"
	"safe-mode/internal/risk"
	"safe-mode/internal/strategy"
)

func main() {
	log.SetFlags(0)
	days := flag.Int("days", 365, "jumlah hari terakhir yang diuji")
	from := flag.String("from", "", "tanggal mulai (YYYY-MM-DD), menggantikan -days")
	to := flag.String("to", "", "tanggal akhir, tidak termasuk (YYYY-MM-DD)")
	slip := flag.Float64("slippage", 0.1, "slippage beli dan jual dalam persen")
	dl := flag.String("dl", "", "URL layanan prediksi; ukuran posisi mengikuti prediksinya")
	download := flag.Bool("download", false, "hanya mengunduh candle")
	list := flag.Bool("trades", false, "tampilkan setiap trade")
	flag.Parse()
	if *days < 1 || *slip < 0 || *slip >= 100 {
		log.Fatal("-days harus positif dan -slippage 0-100")
	}
	start, end := time.Now().AddDate(0, 0, -*days), time.Now()
	parse := func(v string, t *time.Time) {
		if v != "" {
			d, err := time.Parse(time.DateOnly, v)
			if err != nil {
				log.Fatal(err)
			}
			*t = d
		}
	}
	parse(*from, &start)
	parse(*to, &end)
	if !start.Before(end) {
		log.Fatal("tanggal mulai harus sebelum tanggal akhir")
	}
	cfg, err := config.LoadPaper()
	if err != nil {
		log.Fatalf("konfigurasi: %v", err)
	}
	// Tanpa API key: hanya data publik yang bisa diakses.
	md := indodax.New(cfg.PublicURL)
	md.Gate = ratelimit.New(filepath.Join(cfg.DataDir, "ratelimit"))
	md.SellTax = cfg.SellTaxPct / 100
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute) // candle 15 menit perlu belasan menit
	defer cancel()

	if !*download {
		fmt.Printf("%s s/d %s, candle %d menit, modal Rp%.0f per pair\n", start.Format(time.DateOnly), end.Format(time.DateOnly), cfg.Timeframe, cfg.PaperBalance)
		fmt.Printf("%-10s %9s %12s %9s %7s %6s\n", "pair", "strategi", "beli-tahan", "drawdown", "trade", "untung")
	}
	var all []backtest.Result
	var hold float64
	for _, pair := range cfg.Pairs {
		rules, err := md.Rules(ctx, pair)
		if err != nil {
			log.Fatal(err)
		}
		warm := time.Duration(cfg.Timeframe*(advisor.Candles+1)) * time.Minute
		cs, err := history.Load(ctx, md, cfg.DataDir, pair, cfg.Timeframe, start.Add(-warm))
		if err != nil {
			log.Fatal(err)
		}
		if *download {
			fmt.Printf("%-10s %d candle\n", pair, len(cs))
			continue
		}
		for len(cs) > 0 && !cs[len(cs)-1].Time.Before(end) {
			cs = cs[:len(cs)-1]
		}
		if len(cs) <= strategy.Window {
			fmt.Printf("%-10s dilewati, candle tidak cukup (%d)\n", pair, len(cs))
			continue
		}
		opts := backtest.Options{Cash: cfg.PaperBalance, SlippagePct: *slip, From: start}
		if *dl != "" {
			adv := advisor.New(*dl)
			opts.Scale = func(past []exchange.Candle) float64 {
				a, err := adv.Advise(ctx, past)
				if err != nil {
					log.Fatalf("%s: %v", pair, err)
				}
				return a.Scale
			}
		}
		r := backtest.Run(cs, risk.FromConfig(cfg), rules, opts)
		wins := 0
		for _, t := range r.Trades {
			if t.PnL > 0 {
				wins++
			}
		}
		fmt.Printf("%-10s %+8.1f%% %+11.1f%% %8.1f%% %7d %6d\n", pair, (r.End()/r.Start-1)*100, r.HoldPct, backtest.Drawdown(r.Curve), len(r.Trades), wins)
		if *list {
			for _, t := range r.Trades {
				fmt.Printf("    %s -> %s  %.6g -> %.6g  Rp%+.0f  %s\n", t.Opened.Format(time.DateOnly), t.Closed.Format(time.DateOnly), t.Entry, t.Exit, t.PnL, t.Reason)
			}
		}
		all = append(all, r)
		hold += r.HoldPct
	}
	if len(all) == 0 {
		return
	}
	curve := backtest.Combine(all)
	total := cfg.PaperBalance * float64(len(all))
	fmt.Printf("%-10s %+8.1f%% %+11.1f%% %8.1f%%   Sharpe %.2f\n", "GABUNGAN", (curve[len(curve)-1].Equity/total-1)*100,
		hold/float64(len(all)), backtest.Drawdown(curve), backtest.Sharpe(curve))
}
