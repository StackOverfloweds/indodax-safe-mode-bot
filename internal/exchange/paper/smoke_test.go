package paper

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"safe-mode/internal/exchange"
	"safe-mode/internal/exchange/indodax"
)

// Uji ke API publik Indodax tanpa API key; order hanya virtual.
// Jalankan: INDODAX_SMOKE=1 go test ./internal/exchange/paper -run Smoke -v
func TestSmokePublicAPI(t *testing.T) {
	if os.Getenv("INDODAX_SMOKE") == "" {
		t.Skip("set INDODAX_SMOKE=1 untuk menjalankan")
	}
	md := indodax.New("https://indodax.com", "http://127.0.0.1:1/tidak-dipakai", "", "")
	e, err := New(md, filepath.Join(t.TempDir(), "paper.json"), 1_000_000)
	if err != nil {
		t.Fatal(err)
	}
	for _, pair := range []string{"btc_idr", "doge_idr"} {
		r, err := e.Rules(ctx, pair)
		if err != nil {
			t.Fatal(err)
		}
		tk, err := e.Ticker(ctx, pair)
		if err != nil {
			t.Fatal(err)
		}
		cs, err := e.Candles(ctx, pair, 15, 200)
		if err != nil {
			t.Fatal(err)
		}
		closed := exchange.ClosedCandles(cs, 15, time.Now())
		if len(closed) < 150 {
			t.Errorf("%s: hanya %d candle", pair, len(closed))
		}
		q := exchange.OrderRequest{ClientID: "smoke-" + exchange.Coin(pair), Pair: pair, Side: exchange.Buy,
			Type: exchange.Limit, Price: r.FloorPrice(tk.Bid * 0.9)}
		q.Qty = r.FloorQty(100_000 / q.Price)
		if _, err := e.Place(ctx, q); err != nil {
			t.Fatal(err)
		}
		if err := e.Cancel(ctx, pair, q.ClientID); err != nil {
			t.Fatal(err)
		}
		t.Logf("%s rules=%+v bid=%v ask=%v candle=%d order=%v@%v", pair, r, tk.Bid, tk.Ask, len(closed), q.Qty, q.Price)
	}
}
