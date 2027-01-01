"""Kondisi pasar di luar harga koin itu sendiri, sebagai fitur tambahan untuk percobaan agen.

Setiap nilai baru dipakai setelah benar-benar terbit, bukan sejak tanggal datanya. Nilai yang belum ada menjadi 0.

  python world.py ../data    # mengunduh ke ../data/dunia
"""

import csv
import io
import json
import os
import sys
import time
import urllib.error
import urllib.request
import zipfile
from concurrent.futures import ThreadPoolExecutor

import numpy as np

import agent as A

DAY = 86400
# Hari sejak tanggal data sampai pasti sudah terbit di FRED.
FRED = {"nasdaq": ("NASDAQCOM", 2), "vix": ("VIXCLS", 2), "euro": ("DEXUSEU", 8)}
VISION = "https://data.binance.vision/data/"


def get(url):
    # Tanpa User-Agent buatan: FRED menggantungkan permintaan yang mengaku sebagai browser.
    with urllib.request.urlopen(url, timeout=60) as r:
        return r.read()


def write(folder, name, rows):
    if len(rows) < 100:
        raise ValueError(f"{name}: datanya terlalu sedikit")
    path = os.path.join(folder, name + ".csv")
    with open(path + ".tmp", "w", newline="") as f:
        csv.writer(f).writerows(rows)
    os.replace(path + ".tmp", path)


def months(first, now):
    y, m = first
    while (y, m) < time.gmtime(now)[:2]:
        yield f"{y}-{m:02}"
        y, m = (y, m + 1) if m < 12 else (y + 1, 1)


def archive(path, first, pick, now):
    """Arsip bulanan resmi Binance; bulan terakhir bisa belum terbit."""
    def one(month):
        try:
            with zipfile.ZipFile(io.BytesIO(get(VISION + path.format(month)))) as z:
                text = z.read(z.namelist()[0]).decode()
        except urllib.error.HTTPError as e:
            if e.code == 404:
                return None
            raise
        return [pick(r) for r in csv.reader(io.StringIO(text)) if r and r[0].isdigit()]

    with ThreadPoolExecutor(6) as pool:
        parts = list(pool.map(one, months(first, now)))
    if any(p is None for p in parts[:-1]):
        raise ValueError(f"{path}: ada bulan yang hilang")
    return [r for p in parts if p for r in p]


def seconds(v):
    """Waktu arsip Binance: milidetik, atau mikrodetik sejak 2025."""
    v = int(v)
    return v // 1_000_000 if v > 10**14 else v // 1000


def download(data, now=None, names=(*FRED, "takut", "funding", "btcusdt")):
    now, folder = now or time.time(), os.path.join(data, "dunia")
    os.makedirs(folder, exist_ok=True)
    for name, (code, _) in FRED.items():
        if name not in names:
            continue
        text = get(f"https://fred.stlouisfed.org/graph/fredgraph.csv?id={code}&cosd=2018-01-01").decode()
        rows = [(int(np.datetime64(d, "s").astype(int)), float(v)) for d, v in list(csv.reader(io.StringIO(text)))[1:] if v not in ("", ".")]
        write(folder, name, rows)
    if "takut" in names:
        fear = json.loads(get("https://api.alternative.me/fng/?limit=0&format=json"))["data"]
        write(folder, "takut", sorted((int(r["timestamp"]), float(r["value"])) for r in fear))
    if "funding" in names:
        write(folder, "funding", archive("futures/um/monthly/fundingRate/BTCUSDT/BTCUSDT-fundingRate-{}.zip", (2020, 1),
                                         lambda r: (seconds(r[0]), float(r[2])), now))
    if "btcusdt" in names:
        write(folder, "btcusdt", archive("spot/monthly/klines/BTCUSDT/4h/BTCUSDT-4h-{}.zip", (2018, 1),
                                         lambda r: (seconds(r[0]), float(r[4])), now))


def series(data, name):
    with open(os.path.join(data, "dunia", name + ".csv"), newline="") as f:
        t, v = np.array([(float(a), float(b)) for a, b in csv.reader(f)]).T
    if (np.diff(t) <= 0).any():
        raise ValueError(f"{name}: urutan waktu salah")
    return t, v


def known(m, t, v, delay):
    """Nilai terakhir yang sudah terbit saat candle tutup; 0 sebelum ada atau bila sudah basi 10 hari."""
    at = m.time + A.STEP
    i = np.searchsorted(t + delay, at, side="right") - 1
    fresh = (i >= 0) & (at - (t + delay)[np.maximum(i, 0)] < 10 * DAY)
    return np.where(fresh, v[np.maximum(i, 0)], 0.0)


def change(v, n):
    out = np.zeros(len(v))
    out[n:] = np.log(v[n:] / v[:-n])
    return out


def mean(v, n):
    return np.array([v[max(0, i - n + 1):i + 1].mean() for i in range(len(v))])


def shared(m, data, name):
    """Fitur yang sama untuk semua koin: [waktu, fitur]."""
    if name == "premi":  # harga Bitcoin di Indodax dibanding dunia, terhadap kebiasaan 30 hari; kurs ikut terhapus
        t, v = series(data, "btcusdt")
        i = np.searchsorted(t, m.time)
        here = (i < len(t)) & (t[np.minimum(i, len(t) - 1)] == m.time)
        gap = np.log(m.px[:, m.pairs.index("btc_idr"), 3]) - np.where(here, np.log(v[np.minimum(i, len(t) - 1)]), np.nan)
        out = np.zeros(len(gap))
        for j in range(180, len(gap)):
            w = gap[j - 179:j + 1]
            if np.isfinite(gap[j]) and np.isfinite(w).sum() > 150:
                out[j] = (gap[j] - np.nanmean(w)) / 0.01
        return out[:, None]
    fake = int(name[5:]) if name in FAKES else 0
    name = "vix" if fake else name
    t, v = series(data, name)
    v = np.roll(v, 400 * fake)
    if name == "takut":
        cols, delay = [(v - 50) / 25, np.concatenate([np.zeros(7), v[7:] - v[:-7]]) / 20], DAY
    elif name == "funding":  # tiap 8 jam; 0,01% dianggap biasa
        cols, delay = [(mean(v, 21) * 1e4 - 1) / 2, (mean(v, 90) * 1e4 - 1) / 2], 0
    else:
        delay = FRED[name][1] * DAY
        cols = {"nasdaq": [change(v, 5) / 0.03, change(v, 60) / 0.1], "euro": [change(v, 20) / 0.02, change(v, 60) / 0.04],
                "vix": [np.log(v / 20) / 0.35, change(v, 5) / 0.2]}[name]
    return np.stack([known(m, t, c, delay) for c in cols], -1)


def neighbours(m):
    """Keadaan Bitcoin, rata-rata pasar, porsi koin yang naik, dan kekuatan koin ini dibanding yang lain."""
    n, seen = A.NAMES.index, m.seen[..., None]
    avg = (m.x * seen).sum(1) / np.maximum(seen.sum(1), 1)
    btc = m.x[:, m.pairs.index("btc_idr")]
    wide = ((m.x[..., n("dist1200")] > 0) & m.seen).sum(1) / np.maximum(m.seen.sum(1), 1) * 2 - 1
    same = np.stack([btc[:, n("mom42")], btc[:, n("mom180")], btc[:, n("dist1200")], avg[:, n("mom42")], avg[:, n("vol_ratio")], wide], -1)
    own = np.stack([m.x[..., n(c)] - avg[:, None, n(c)] for c in ("mom42", "mom180")], -1)
    return np.concatenate([np.repeat(same[:, None], len(m.pairs), 1), own], -1)


# VIX yang tanggalnya digeser sekitar 1,6 tahun per angka: bentuknya sama, informasinya tidak ada.
FAKES = ("palsu1", "palsu2", "palsu3")
SOURCES = ("tetangga", "nasdaq", "vix", "euro", "takut", "funding", "premi")


def add(m, data, names):
    """Menambahkan fitur ke pasar; fitur asli tetap di depan."""
    extra = [neighbours(m) if n == "tetangga" else np.repeat(shared(m, data, n)[:, None], len(m.pairs), 1) for n in names]
    m.x = np.concatenate([m.x, *(np.clip(e, -4, 4) for e in extra)], -1).astype(np.float32)
    if not np.isfinite(m.x[m.seen]).all():
        raise ValueError("ada fitur yang tidak berisi angka")
    return m


if __name__ == "__main__":
    download(sys.argv[1] if len(sys.argv) > 1 else "../data")
