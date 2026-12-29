package exchange

import (
	"errors"
	"testing"
	"time"
)

func TestFloorAndFormat(t *testing.T) {
	btc := Rules{PriceTick: 1000, QtyStep: 1e-8}
	if got := btc.FloorPrice(894108996); got != 894108000 {
		t.Errorf("FloorPrice = %v", got)
	}
	if got := btc.FloorQty(0.000190989); got != 0.00019098 {
		t.Errorf("FloorQty = %v", got)
	}
	if got := FormatStep(0.00019098, 1e-8); got != "0.00019098" {
		t.Errorf("FormatStep = %q", got)
	}
	if got := FormatStep(894108000, 1000); got != "894108000" {
		t.Errorf("FormatStep = %q", got)
	}
	small := Rules{PriceTick: 0.1, QtyStep: 1}
	if got := small.FloorPrice(0.3); got != 0.3 {
		t.Errorf("harga yang sudah pas berubah: %v", got)
	}
	// Hasil pembulatan harus stabil bila dibulatkan lagi.
	for i := 1; i < 20000; i++ {
		q := btc.FloorQty(float64(i) * 1.37e-7)
		if btc.FloorQty(q) != q || !aligned(q, btc.QtyStep) {
			t.Fatalf("pembulatan tidak stabil pada %v", q)
		}
	}
}

func TestValidate(t *testing.T) {
	r := Rules{Pair: "btc_idr", PriceTick: 1000, QtyStep: 1e-8, MinNotional: 10000, MinQty: 1e-5, Tradable: true}
	ok := OrderRequest{ClientID: "a-1", Pair: "btc_idr", Side: Buy, Type: Limit, Price: 900000000, Qty: 0.0001}
	if err := r.Validate(ok); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*OrderRequest){
		"harga bukan kelipatan": func(q *OrderRequest) { q.Price = 900000500 },
		"jumlah terlalu kecil":  func(q *OrderRequest) { q.Qty = 1e-6 },
		"nilai terlalu kecil":   func(q *OrderRequest) { q.Qty = 1.1e-5 },
		"market buy":            func(q *OrderRequest) { q.Type = Market },
		"client id kosong":      func(q *OrderRequest) { q.ClientID = "" },
		"pair lain":             func(q *OrderRequest) { q.Pair = "eth_idr" },
	} {
		q := ok
		change(&q)
		if err := r.Validate(q); !Rejected(err) {
			t.Errorf("%s: seharusnya ditolak, err=%v", name, err)
		}
	}
	r.Tradable = false
	if r.Validate(ok) == nil {
		t.Error("pasar yang dihentikan harus ditolak")
	}
}

func TestRejected(t *testing.T) {
	if Rejected(errors.New("timeout")) || Rejected(ErrDuplicateID) || !Rejected(&APIError{Message: "x"}) {
		t.Error("klasifikasi error salah")
	}
}

func TestClosedCandles(t *testing.T) {
	t0 := time.Unix(1798450200, 0)
	cs := []Candle{{Time: t0}, {Time: t0.Add(15 * time.Minute)}}
	if n := len(ClosedCandles(cs, 15, t0.Add(20*time.Minute))); n != 1 {
		t.Errorf("candle berjalan ikut terhitung: %d", n)
	}
	if n := len(ClosedCandles(cs, 15, t0.Add(30*time.Minute))); n != 2 {
		t.Errorf("candle selesai terbuang: %d", n)
	}
}

func TestNotFound(t *testing.T) {
	for msg, want := range map[string]bool{"Order not found": true, "order does not exist": true,
		"Invalid credentials. API not found or session has expired.": false, "Too many requests": false, "": false} {
		if got := NotFound(&APIError{Message: msg}); got != want {
			t.Errorf("%q: %v", msg, got)
		}
	}
	if NotFound(errors.New("order not found")) {
		t.Error("hanya jawaban bursa yang dihitung")
	}
}
