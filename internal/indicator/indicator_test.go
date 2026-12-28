package indicator

import (
	"math"
	"testing"
)

func near(t *testing.T, name string, got, want float64) {
	t.Helper()
	if math.Abs(got-want) > 1e-9 {
		t.Errorf("%s = %v, mau %v", name, got, want)
	}
}

func TestEMA(t *testing.T) {
	e := EMA([]float64{1, 2, 3}, 3) // k = 0.5
	near(t, "EMA[1]", e[1], 1.5)
	near(t, "EMA[2]", e[2], 2.25)
}

func TestRSI(t *testing.T) {
	near(t, "data kurang", RSI([]float64{1, 2}, 6), 50)
	near(t, "datar", RSI([]float64{5, 5, 5, 5}, 2), 50)
	near(t, "naik terus", RSI([]float64{1, 2, 3, 4}, 2), 100)
	near(t, "turun terus", RSI([]float64{4, 3, 2, 1}, 2), 0)
	// Awal: gain 1, loss 0.5. Lalu +1: gain 1, loss 0.25 -> 80.
	near(t, "Wilder", RSI([]float64{10, 12, 11, 12}, 2), 80)
}

func TestMACDHist(t *testing.T) {
	flat, up := make([]float64, 60), make([]float64, 60)
	for i := range up {
		flat[i] = 100
		up[i] = 100
		if i >= 50 {
			up[i] = 100 + float64(i-49)
		}
	}
	near(t, "datar", MACDHist(flat)[59], 0)
	if MACDHist(up)[59] <= 0 {
		t.Error("histogram harus positif saat harga mulai naik")
	}
}
