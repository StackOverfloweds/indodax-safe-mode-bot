"""Menjawab peluang tiap koin dan terus belajar dari perkiraan yang sudah terbukti benar atau salah."""

import logging
import os
import threading
import time

import numpy as np

import agent as A
import forecast as FC

CHECK_EVERY = 60  # detik
MAX_GAPS = 0.05  # koin yang jarang diperdagangkan tidak dinilai


def tail(path, n):
    """n candle terakhir dari CSV tanpa membaca seluruh file."""
    with open(path, "rb") as f:
        size = f.seek(0, os.SEEK_END)
        f.seek(max(0, size - n * 160))
        lines = f.read().decode().split("\n")
    rows = [r.split(",") for r in lines[1:] if r.count(",") == 5]  # baris pertama bisa terpotong
    return np.array(rows[-n:], np.float64).reshape(-1, 6)


class Oracle:
    def __init__(self, paths, data, now=time.time):
        self.paths, self.data, self.now = paths, data, now
        self.models = {k: FC.Forecaster.load(p) for k, p in paths.items()}  # diganti utuh setelah belajar
        self.reports, self.errors, self.cache = {}, {}, {}

    @classmethod
    def find(cls, folder, data):
        paths = {k: os.path.join(folder, f"forecast{k}.npz") for k in FC.FAMILIES}
        paths = {k: p for k, p in paths.items() if os.path.exists(p)}
        return cls(paths, data) if paths else None

    def start(self):
        threading.Thread(target=self.run, daemon=True).start()

    def run(self):
        while True:
            for k in self.models:
                self.refresh(k)
            time.sleep(CHECK_EVERY)

    def refresh(self, k):
        """Membaca riwayat lengkap hanya bila sudah waktunya belajar, karena filenya besar."""
        old = self.models[k]
        if k in self.reports and k not in self.errors and self.now() < old.next + (old.every + 1) * old.step + 120:
            return
        try:
            coins = A.load(self.data, old.pairs, old.step // 60)
            if set(coins) != set(old.pairs):
                raise ValueError("riwayat candle belum lengkap; jalankan: make data")
            m = A.Market(coins, old.step)
            if m.time[0] > old.start:
                raise ValueError("riwayat candle terpotong; jalankan: make data")
            if old.due(m):
                fresh, y = FC.Forecaster.load(self.paths[k]), None
                y = FC.outcomes(m, fresh.horizons)
                while fresh.due(m):
                    fresh.advance(m, y)
                report = fresh.report(m)
                fresh.save(self.paths[k])
                self.models[k] = fresh
                logging.info("model peluang %s menit selesai belajar, pelajaran ke-%d", k, fresh.lessons)
            else:
                report = self.reports.get(k) or old.report(m)
            self.reports[k] = report
            self.errors.pop(k, None)
        except Exception as e:  # model lama tetap menjawab
            if self.errors.get(k) != str(e):
                logging.warning("model peluang %s menit tidak bisa belajar: %s", k, e)
            self.errors[k] = str(e)

    def outlook(self, k, pair):
        f = self.models[k]
        path = os.path.join(self.data, "candles", f"{pair}_{f.step // 60}.csv")
        try:
            stamp = os.stat(path).st_mtime_ns
        except FileNotFoundError:
            return []
        key = (k, pair)
        if key not in self.cache or self.cache[key][0] != (stamp, f.lessons):
            c, rows, last = tail(path, A.MIN_CANDLES), [], 0
            if len(c) == A.MIN_CANDLES and (np.diff(c[:, 0]) != f.step).mean() <= MAX_GAPS:
                x = A.observe(c)[-1]
                if np.isfinite(x).all():
                    rows, last = f.predict(x), c[-1, 0]
            self.cache[key] = ((stamp, f.lessons), last, rows)
        _, last, rows = self.cache[key]
        return rows if self.now() - last < 4 * f.step else []  # perkiraan dari harga basi menyesatkan

    def board(self, pairs):
        coins = []
        for p in pairs:
            out = [r for k in sorted(self.models, key=int) for r in self.outlook(k, p)]
            if out:
                coins.append({"pair": p, "outlook": out})
        return {"coins": coins, "horizons": [r for k in sorted(self.reports, key=int) for r in self.reports[k]],
                "lessons": sum(f.lessons for f in self.models.values()), "cost": round(FC.COST * 100, 2),
                "error": "; ".join(dict.fromkeys(self.errors.values()))}
