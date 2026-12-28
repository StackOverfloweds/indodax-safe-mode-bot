package paper

import (
	"context"
	"errors"
	"math"
	"path/filepath"
	"testing"

	"safe-mode/internal/exchange"
)

type market struct{ bid, ask float64 }

func (m *market) Ticker(context.Context, string) (exchange.Ticker, error) {
	return exchange.Ticker{Last: m.bid, Bid: m.bid, Ask: m.ask, High: m.ask, Low: m.bid}, nil
}
func (m *market) Candles(context.Context, string, int, int) ([]exchange.Candle, error) {
	return nil, nil
}
func (m *market) Rules(_ context.Context, pair string) (exchange.Rules, error) {
	return exchange.Rules{Pair: pair, PriceTick: 1, QtyStep: 0.01, MinNotional: 100, MinQty: 0.01,
		MakerFee: 0.001, TakerFee: 0.002, Tradable: true}, nil
}

var ctx = context.Background()

func setup(t *testing.T) (*Exchange, *market, string) {
	t.Helper()
	m, path := &market{100, 101}, filepath.Join(t.TempDir(), "paper.json")
	e, err := New(m, path, 1000)
	if err != nil {
		t.Fatal(err)
	}
	return e, m, path
}

func check(t *testing.T, e *Exchange, cur string, free, held float64) {
	t.Helper()
	b, _ := e.Balances(ctx)
	if math.Abs(b[cur].Free-free) > 1e-9 || math.Abs(b[cur].Held-held) > 1e-9 {
		t.Fatalf("%s = %+v, mau bebas %v tertahan %v", cur, b[cur], free, held)
	}
}

func buy(id string, price, qty float64) exchange.OrderRequest {
	return exchange.OrderRequest{ClientID: id, Pair: "btc_idr", Side: exchange.Buy, Type: exchange.Limit, Price: price, Qty: qty}
}

func TestBuyRestartSell(t *testing.T) {
	e, m, path := setup(t)
	if _, err := e.Place(ctx, buy("b1", 90, 5)); err != nil {
		t.Fatal(err)
	}
	check(t, e, "idr", 550, 450)

	// Restart tidak boleh menghilangkan order maupun dana tertahan.
	e, err := New(m, path, 999999)
	if err != nil {
		t.Fatal(err)
	}
	check(t, e, "idr", 550, 450)

	e.Ticker(ctx, "btc_idr") // ask 101, belum tersentuh
	check(t, e, "btc", 0, 0)
	m.bid, m.ask = 89, 90
	e.Ticker(ctx, "btc_idr")
	check(t, e, "idr", 550, 0)
	check(t, e, "btc", 5*0.999, 0)
	if o, err := e.OrderByClientID(ctx, "btc_idr", "b1"); err != nil || o.Status != exchange.Filled || o.FilledQty != 5 {
		t.Fatalf("%+v %v", o, err)
	}

	m.bid, m.ask = 110, 111
	if _, err := e.Place(ctx, exchange.OrderRequest{ClientID: "s1", Pair: "btc_idr", Side: exchange.Sell, Type: exchange.Market, Qty: 4.99}); err != nil {
		t.Fatal(err)
	}
	check(t, e, "idr", 550+110*4.99*0.998, 0)
}

func TestImmediateFillUsesAsk(t *testing.T) {
	e, _, _ := setup(t)
	if _, err := e.Place(ctx, buy("b1", 105, 1)); err != nil {
		t.Fatal(err)
	}
	check(t, e, "idr", 899, 0)
	check(t, e, "btc", 0.998, 0)
}

func TestCancelAndRejections(t *testing.T) {
	e, _, _ := setup(t)
	if _, err := e.Place(ctx, buy("b1", 90, 5)); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Place(ctx, buy("b1", 90, 5)); !errors.Is(err, exchange.ErrDuplicateID) {
		t.Errorf("duplikat: %v", err)
	}
	if _, err := e.Place(ctx, buy("b2", 90, 7)); !exchange.Rejected(err) {
		t.Errorf("saldo kurang: %v", err)
	}
	check(t, e, "idr", 550, 450)
	if err := e.Cancel(ctx, "btc_idr", "b1"); err != nil {
		t.Fatal(err)
	}
	check(t, e, "idr", 1000, 0)
	if err := e.Cancel(ctx, "btc_idr", "b1"); err == nil {
		t.Error("order yang sudah batal tidak bisa dibatalkan lagi")
	}
	if os, _ := e.OpenOrders(ctx, "btc_idr"); len(os) != 0 {
		t.Errorf("sisa order: %+v", os)
	}
}
