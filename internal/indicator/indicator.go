// Package indicator berisi perhitungan indikator teknikal dari harga penutupan candle.
package indicator

// EMA mengembalikan deret exponential moving average, dimulai dari harga pertama.
func EMA(prices []float64, period int) []float64 {
	out := make([]float64, len(prices))
	k := 2 / float64(period+1)
	for i, p := range prices {
		if i == 0 {
			out[0] = p
			continue
		}
		out[i] = p*k + out[i-1]*(1-k)
	}
	return out
}

// MACDHist mengembalikan deret histogram MACD (12, 26, 9).
func MACDHist(prices []float64) []float64 {
	fast, slow := EMA(prices, 12), EMA(prices, 26)
	line := make([]float64, len(prices))
	for i := range prices {
		line[i] = fast[i] - slow[i]
	}
	signal := EMA(line, 9)
	for i := range line {
		line[i] -= signal[i]
	}
	return line
}

// RSI mengembalikan nilai RSI terakhir dengan perataan Wilder; 50 bila data kurang atau harga datar.
func RSI(prices []float64, period int) float64 {
	if period < 1 || len(prices) <= period {
		return 50
	}
	var gain, loss float64
	n := float64(period)
	for i := 1; i < len(prices); i++ {
		up := max(prices[i]-prices[i-1], 0)
		down := max(prices[i-1]-prices[i], 0)
		if i <= period {
			gain += up / n
			loss += down / n
			continue
		}
		gain = (gain*(n-1) + up) / n
		loss = (loss*(n-1) + down) / n
	}
	if gain+loss == 0 {
		return 50
	}
	return 100 * gain / (gain + loss)
}
