"""Mengubah candle menjadi input model. Dipakai bersama oleh pelatihan dan server."""

import csv

import numpy as np

STEPS = 60  # candle yang dilihat model (10 hari pada candle 4 jam)
HORIZON = 42  # candle ke depan yang diprediksi (7 hari)
WARMUP = 1200  # candle sebelum jendela, untuk rata-rata 200 hari
MIN_CANDLES = WARMUP + STEPS
NAMES = ["ret", "range", "close_pos", "volume", "dist60", "dist180", "dist1200", "range180", "vol_ratio"]


def _mean(x, n):
    """Rata-rata bergulir; NaN sampai datanya cukup."""
    out = np.full(len(x), np.nan)
    if len(x) >= n:
        c = np.cumsum(np.insert(x, 0, 0.0))
        out[n - 1:] = (c[n:] - c[:-n]) / n
    return out


def _std(x, n):
    return np.sqrt(np.maximum(_mean(x * x, n) - _mean(x, n) ** 2, 0))


def _extreme(x, n, fn):
    out = np.full(len(x), np.nan)
    if len(x) >= n:
        out[n - 1:] = fn(np.lib.stride_tricks.sliding_window_view(x, n), axis=1)
    return out


def returns(c):
    r = np.zeros(len(c))
    r[1:] = np.diff(np.log(c[:, 4]))
    return r


def build(c):
    """c: array [n, 6] berisi time, open, high, low, close, volume. Hasil: [n, fitur].

    Setiap baris hanya memakai candle sampai baris itu sendiri.
    """
    high, low, close, volume = c[:, 2], c[:, 3], c[:, 4], c[:, 5]
    r = returns(c)
    vol = np.maximum(_std(r, 180), 1e-5)
    log_close, log_volume = np.log(close), np.log1p(np.maximum(volume, 0) * close)
    hi, lo = _extreme(high, 180, np.max), _extreme(low, 180, np.min)
    out = np.stack([
        r / vol,
        np.log(high / low) / vol,
        (close - low) / np.maximum(high - low, 1e-12) - 0.5,
        (log_volume - _mean(log_volume, 180)) / np.maximum(_std(log_volume, 180), 0.1),
        (log_close - _mean(log_close, 60)) / (vol * np.sqrt(60)),
        (log_close - _mean(log_close, 180)) / (vol * np.sqrt(180)),
        (log_close - _mean(log_close, 1200)) / (vol * np.sqrt(1200)),
        (close - lo) / np.maximum(hi - lo, 1e-12) - 0.5,
        np.log(np.maximum(_std(r, 42), 1e-5) / vol),
    ], axis=1)
    return np.clip(out, -6, 6).astype(np.float32)


def recent_vol(c):
    """Volatilitas per candle dari HORIZON candle terakhir; pembanding untuk model."""
    return np.maximum(_std(returns(c), HORIZON), 1e-5)


def load_csv(path):
    with open(path, newline="") as f:
        rows = list(csv.reader(f))
    if not rows or rows[0][0] != "since":
        raise ValueError(f"{path}: format tidak dikenali")
    return np.array(rows[1:], dtype=np.float64)
