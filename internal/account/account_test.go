package account

import (
	"context"
	"errors"
	"testing"

	"safe-mode/internal/exchange"
)

func TestReader(t *testing.T) {
	ctx := context.Background()
	var balErr, priceErr error
	r := New(func(context.Context) (map[string]exchange.Balance, error) {
		return map[string]exchange.Balance{"idr": {Free: 50, Held: 5}, "ada": {Free: 1}, "btc": {Free: 1, Held: 1}, "aneh": {Free: 9}, "eth": {}}, balErr
	}, func(context.Context) (map[string]float64, error) {
		return map[string]float64{"btc": 100, "ada": 3}, priceErr
	})
	if s := r.Snapshot(); s.State != Loading || s.Assets == nil {
		t.Fatalf("%+v", s)
	}
	if d := r.read(ctx); d != every {
		t.Error(d)
	}
	want := []Asset{{"idr", 50, 5, 1}, {"btc", 1, 1, 100}, {"ada", 1, 0, 3}, {"aneh", 9, 0, 0}}
	check := func(state State) {
		t.Helper()
		s := r.Snapshot()
		if s.State != state || s.UpdatedAt.IsZero() || len(s.Assets) != len(want) {
			t.Fatalf("%+v", s)
		}
		for i := range want {
			if s.Assets[i] != want[i] {
				t.Errorf("%+v, mau %+v", s.Assets[i], want[i])
			}
		}
	}
	check(OK)
	priceErr = errors.New("diblokir")
	r.read(ctx)
	check(OK) // harga lama dipakai
	balErr = errors.New("putus")
	if d := r.read(ctx); d != every {
		t.Error(d)
	}
	check(Failed) // saldo terakhir tetap ada
	balErr = &exchange.APIError{Message: "Invalid credentials"}
	if d := r.read(ctx); d != rejectedEvery {
		t.Errorf("key yang ditolak dicoba lagi setelah %s", d)
	}
	balErr = &exchange.APIError{Code: "-1021"}
	if d := r.read(ctx); d != every {
		t.Errorf("jaringan lambat dianggap key salah: %s", d)
	}
	balErr = nil
	r.read(ctx)
	if s := r.Snapshot(); s.State != OK || s.Error != "" {
		t.Errorf("tidak pulih: %+v", s)
	}
}

func TestFixedNeverReads(t *testing.T) {
	r := Fixed(Off)
	r.Run(context.Background()) // langsung kembali
	if s := r.Snapshot(); s.State != Off || s.Assets == nil {
		t.Errorf("%+v", s)
	}
}
