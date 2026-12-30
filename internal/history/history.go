// Package history menyimpan candle di disk agar backtest dan pelatihan model tidak
// mengunduh data yang sama berulang kali.
package history

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"safe-mode/internal/atomicfile"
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

// read juga melaporkan apakah file utuh. Bila ada baris rusak karena komputer mati, baris itu
// dan semua sesudahnya dibuang, lalu candle-nya diunduh lagi.
func read(path string) (time.Time, []exchange.Candle, bool, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return time.Time{}, nil, false, nil
	}
	if err != nil {
		return time.Time{}, nil, false, err
	}
	head, rest, _ := strings.Cut(string(data), "\n")
	unix, err := strconv.ParseInt(strings.TrimPrefix(head, "since,"), 10, 64)
	if err != nil || !strings.HasPrefix(head, "since,") {
		return time.Time{}, nil, false, errors.New("baris pertama tidak dikenali")
	}
	cs := make([]exchange.Candle, 0, strings.Count(rest, "\n"))
	for rest != "" {
		line, next, ended := strings.Cut(rest, "\n")
		c, ok := parse(line)
		if !ended || !ok {
			return time.Unix(unix, 0), cs, false, nil
		}
		rest = next
		if len(cs) == 0 || c.Time.After(cs[len(cs)-1].Time) { // bisa ditambahkan dua kali oleh dua program
			cs = append(cs, c)
		}
	}
	return time.Unix(unix, 0), cs, true, nil
}

func parse(line string) (exchange.Candle, bool) {
	row := strings.Split(line, ",")
	if len(row) != 6 {
		return exchange.Candle{}, false
	}
	var v [6]float64
	for i, s := range row {
		var err error
		if v[i], err = strconv.ParseFloat(s, 64); err != nil {
			return exchange.Candle{}, false
		}
	}
	return exchange.Candle{Time: time.Unix(int64(v[0]), 0), Open: v[1], High: v[2], Low: v[3], Close: v[4], Volume: v[5]}, true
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
	return errors.Join(err, f.Sync(), f.Close())
}

func write(path string, since time.Time, cs []exchange.Candle) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	b := append(fmt.Appendf(nil, "since,%d\n", since.Unix()), encode(cs)...)
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err := errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	atomicfile.SyncDir(filepath.Dir(path))
	return nil
}

// Recent membaca candle terakhir (sekitar seribu) langsung dari disk, tanpa mengunduh dan tanpa
// membaca seluruh file. Baris yang belum selesai ditulis dilewati.
func Recent(dir, pair string, minutes int) ([]exchange.Candle, error) {
	f, err := os.Open(Path(dir, pair, minutes))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	size, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		return nil, err
	}
	if _, err := f.Seek(max(0, size-64<<10), io.SeekStart); err != nil {
		return nil, err
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return nil, err
	}
	_, rest, _ := strings.Cut(string(data), "\n") // baris pertama: "since" atau terpotong
	var cs []exchange.Candle
	for {
		line, next, ended := strings.Cut(rest, "\n")
		if !ended {
			return cs, nil
		}
		if c, ok := parse(line); ok {
			cs = append(cs, c)
		}
		rest = next
	}
}
