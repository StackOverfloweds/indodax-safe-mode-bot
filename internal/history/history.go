// Package history menyimpan candle di disk agar backtest dan pelatihan model tidak
// mengunduh data yang sama berulang kali.
package history

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"safe-mode/internal/exchange"
)

// Source adalah bagian klien bursa yang dibutuhkan.
type Source interface {
	Candles(ctx context.Context, pair string, minutes, limit int) ([]exchange.Candle, error)
}

// Path mengembalikan lokasi file CSV: time,open,high,low,close,volume. Baris pertama
// berisi "since" dan waktu paling awal yang pernah diminta.
func Path(dir, pair string, minutes int) string {
	return filepath.Join(dir, "candles", fmt.Sprintf("%s_%d.csv", pair, minutes))
}

// Load mengembalikan candle tertutup sejak from, mengunduh hanya yang belum ada.
func Load(ctx context.Context, src Source, dir, pair string, minutes int, from time.Time) ([]exchange.Candle, error) {
	if !exchange.ValidPair(pair) {
		return nil, fmt.Errorf("nama pair tidak valid: %q", pair)
	}
	path := Path(dir, pair, minutes)
	since, cs, whole, err := read(path)
	if err != nil {
		return nil, fmt.Errorf("%s rusak, hapus file itu untuk mengunduh ulang: %w", path, err)
	}
	step, now := time.Duration(minutes)*time.Minute, time.Now()
	start, kept := from, 0
	if len(cs) > 0 && !from.Before(since) {
		start, kept = cs[len(cs)-1].Time, len(cs)
	} else {
		cs, since = nil, from
	}
	if len(cs) == 0 || !now.Before(start.Add(2*step)) {
		fresh, err := src.Candles(ctx, pair, minutes, int(now.Sub(start)/step)+2)
		if err != nil {
			return nil, err
		}
		for _, c := range exchange.ClosedCandles(fresh, minutes, now) {
			if len(cs) == 0 || c.Time.After(cs[len(cs)-1].Time) {
				cs = append(cs, c)
			}
		}
		// File 15 menit berisi puluhan ribu baris; menulis ulang semuanya tiap candle boros.
		if kept > 0 && whole {
			err = add(path, cs[kept:])
		} else {
			err = write(path, since, cs)
		}
		if err != nil {
			return nil, err
		}
	}
	for len(cs) > 0 && cs[0].Time.Before(from) {
		cs = cs[1:]
	}
	return cs, nil
}

// read juga melaporkan apakah file utuh. Baris terakhir yang terpotong karena komputer mati
// dibuang, lalu candle-nya diunduh lagi.
func read(path string) (time.Time, []exchange.Candle, bool, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return time.Time{}, nil, false, nil
	}
	if err != nil {
		return time.Time{}, nil, false, err
	}
	end := bytes.LastIndexByte(data, '\n') + 1
	whole := end == len(data)
	if end > 0 {
		data = data[:end]
	}
	r := csv.NewReader(bytes.NewReader(data))
	r.FieldsPerRecord = -1
	rows, err := r.ReadAll()
	if err != nil {
		return time.Time{}, nil, false, err
	}
	if len(rows) < 1 || len(rows[0]) != 2 || rows[0][0] != "since" {
		return time.Time{}, nil, false, errors.New("baris pertama tidak dikenali")
	}
	unix, err := strconv.ParseInt(rows[0][1], 10, 64)
	if err != nil {
		return time.Time{}, nil, false, err
	}
	cs := make([]exchange.Candle, 0, len(rows)-1)
	for i, row := range rows[1:] {
		if len(row) != 6 {
			return time.Time{}, nil, false, fmt.Errorf("baris %d: jumlah kolom salah", i+2)
		}
		var v [6]float64
		for j, s := range row {
			if v[j], err = strconv.ParseFloat(s, 64); err != nil {
				return time.Time{}, nil, false, fmt.Errorf("baris %d: %w", i+2, err)
			}
		}
		at := time.Unix(int64(v[0]), 0)
		if len(cs) > 0 && !at.After(cs[len(cs)-1].Time) {
			continue // ditambahkan dua kali oleh dua program
		}
		cs = append(cs, exchange.Candle{Time: at, Open: v[1], High: v[2], Low: v[3], Close: v[4], Volume: v[5]})
	}
	return time.Unix(unix, 0), cs, whole, nil
}

func encode(cs []exchange.Candle) []byte {
	var b bytes.Buffer
	f := func(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }
	for _, c := range cs {
		fmt.Fprintf(&b, "%d,%s,%s,%s,%s,%s\n", c.Time.Unix(), f(c.Open), f(c.High), f(c.Low), f(c.Close), f(c.Volume))
	}
	return b.Bytes()
}

func add(path string, cs []exchange.Candle) error {
	if len(cs) == 0 {
		return nil
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(encode(cs))
	return errors.Join(err, f.Close())
}

func write(path string, since time.Time, cs []exchange.Candle) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	b := append(fmt.Appendf(nil, "since,%d\n", since.Unix()), encode(cs)...)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
