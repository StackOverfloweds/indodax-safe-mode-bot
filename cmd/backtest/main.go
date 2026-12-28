// Command backtest menguji strategi pada candle historis Indodax. Tidak pernah memasang order.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"time"

	"safe-mode/internal/backtest"
	"safe-mode/internal/config"
	"safe-mode/internal/exchange/indodax"
	"safe-mode/internal/risk"
	"safe-mode/internal/strategy"
)

func main() {
	log.SetFlags(0)
	days := flag.Int("days", 90, "jumlah hari yang diuji")
	slip := flag.Float64("slippage", 0.05, "slippage market sell dalam persen")
	list := flag.Bool("trades", false, "tampilkan setiap trade")
	flag.Parse()
	if *days < 1 || *days > 1000 || *slip < 0 || *slip >= 100 {
		log.Fatal("-days harus 1-1000 dan -slippage 0-100")
	}
	cfg, err := config.LoadPaper()
	if err != nil {
		log.Fatalf("konfigurasi: %v", err)
	}
	// Tanpa API key: hanya data publik yang bisa diakses.
	md := indodax.New(cfg.PublicURL, cfg.TapiURL, "", "")
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	for _, pair := range cfg.Pairs {
		rules, err := md.Rules(ctx, pair)
		if err != nil {
			log.Fatal(err)
		}
		want := *days*24*60/cfg.Timeframe + strategy.MinCandles
		cs, err := md.Candles(ctx, pair, cfg.Timeframe, want)
		if err != nil {
			log.Fatal(err)
		}
		if len(cs) <= strategy.MinCandles {
			log.Fatalf("%s: candle tidak cukup (%d)", pair, len(cs))
		}
		if len(cs) < want*95/100 {
			fmt.Printf("Peringatan: %s hanya punya %d dari %d candle yang diminta\n", pair, len(cs), want)
		}
		show(pair, cfg.Timeframe, backtest.Run(cs, risk.FromConfig(cfg), rules,
			backtest.Options{Cash: cfg.PaperBalance, SlippagePct: *slip, Minutes: cfg.Timeframe}), *list)
	}
}

func show(pair string, tf int, r backtest.Result, list bool) {
	const day = "2006-01-02"
	var wins int
	var gain, loss float64
	why := map[risk.Reason]int{}
	for _, t := range r.Trades {
		why[t.Reason]++
		if t.PnL > 0 {
			wins++
			gain += t.PnL
		} else {
			loss -= t.PnL
		}
		if list {
			fmt.Printf("  %s -> %s  %.0f -> %.0f  Rp%+.0f  %s\n", t.Opened.Format("01-02 15:04"),
				t.Closed.Format("01-02 15:04"), t.Entry, t.Exit, t.PnL, t.Reason)
		}
	}
	fmt.Printf("%s %dm, %s s/d %s (%d candle)\n", pair, tf, r.From.Format(day), r.To.Format(day), r.Candles)
	fmt.Printf("  Hasil strategi   %+.2f%% (Rp%.0f -> Rp%.0f)\n", r.ReturnPct, r.StartEquity, r.EndEquity)
	fmt.Printf("  Beli dan tahan   %+.2f%%\n", r.BuyHoldPct)
	fmt.Printf("  Drawdown maks    %.2f%%\n", r.MaxDrawdown)
	fmt.Printf("  Trade            %d, menang %d; order %d, terisi %d\n", len(r.Trades), wins, r.Orders, r.Fills)
	fmt.Printf("  Untung/rugi      Rp%.0f / Rp%.0f; biaya Rp%.0f\n", gain, loss, r.Fees)
	fmt.Printf("  Exit             TP %d, SL %d, smart exit %d\n", why[risk.TakeProfit], why[risk.StopLoss], why[risk.SmartExit])
	if r.OpenPosition {
		fmt.Println("  Masih ada posisi terbuka di akhir, dinilai pada harga terakhir")
	}
}
