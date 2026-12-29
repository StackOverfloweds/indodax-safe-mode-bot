"""Menjalankan agen: menjawab keputusan sambil terus belajar dari candle baru di latar belakang."""

import logging
import os
import threading
import time

import numpy as np

import agent as A

CHECK_EVERY = 300  # detik
LABELS = {
    "mom6": "gerak 1 hari", "mom42": "gerak 7 hari", "mom180": "gerak 30 hari", "mom540": "gerak 90 hari",
    "dist60": "jarak dari rata-rata 10 hari", "dist360": "jarak dari rata-rata 60 hari",
    "dist1200": "jarak dari rata-rata 200 hari", "slope1200": "arah tren 200 hari",
    "range60": "posisi di rentang 10 hari", "range180": "posisi di rentang 30 hari", "range540": "posisi di rentang 90 hari",
    "vol_ratio": "gejolak 7 hari", "vol_long": "gejolak 30 hari", "volume": "volume transaksi",
    "close_pos": "posisi tutup candle", "atr": "besar gerak per candle",
}


class Learner:
    def __init__(self, path, data):
        self.path, self.data = path, data
        self.brain = A.Brain.load(path)  # diganti utuh setelah belajar, tidak pernah diubah saat dipakai
        self.report, self.error, self.learned_at, self.data_until = None, "", None, None

    def start(self):
        threading.Thread(target=self.run, daemon=True).start()

    def run(self):
        while True:
            self.refresh()
            time.sleep(CHECK_EVERY)

    def refresh(self):
        """Belajar bila sudah ada satu minggu candle baru. Kegagalan mempertahankan otak yang lama."""
        try:
            coins = A.load(self.data, self.brain.pairs)
            if set(coins) != set(self.brain.pairs):
                raise ValueError("riwayat candle belum lengkap; jalankan: make data")
            newest = int(max(c[-1, 0] for c in coins.values()))
            if self.report is not None and newest == self.data_until:
                return
            m = A.Market(coins)
            if m.time[0] > self.brain.start:
                raise ValueError("riwayat candle terpotong; jalankan: make data")
            if self.brain.due(m):
                fresh = A.Brain.load(self.path)
                while fresh.due(m):
                    fresh.advance(m)
                report = fresh.report(m)
                fresh.save(self.path)
                self.brain, self.learned_at = fresh, int(time.time())
                logging.info("agen selesai belajar, pelajaran ke-%d, layak: %s", fresh.lessons, report["layak"])
            else:
                report = self.report or self.brain.report(m)
            self.report, self.data_until, self.error = report, newest, ""
        except Exception as e:  # agen lama tetap menjawab
            if str(e) != self.error:
                logging.warning("agen tidak bisa belajar: %s", e)
            self.error = str(e)

    def approved(self):
        return bool(self.report and self.report["layak"] and not self.error)

    def decide(self, c):
        if len(c) < A.MIN_CANDLES:
            raise ValueError(f"butuh minimal {A.MIN_CANDLES} candle")
        if (np.diff(c[-A.MIN_CANDLES:, 0]) != A.STEP).mean() > 0.02:
            raise ValueError("terlalu banyak candle yang hilang")
        x = A.observe(c)[-1]
        vol = max(float(A.atr(c)[-1] / c[-1, 4]), 0.002)
        if not np.isfinite(x).all():
            raise ValueError("candle tidak cukup untuk menilai")
        brain = self.brain
        # Baris pertama keadaan asli; sisanya dengan satu pengamatan dinetralkan, untuk mencari alasan.
        tries = np.repeat(x[None], len(x) + 1, axis=0)
        tries[np.arange(1, len(x) + 1), np.arange(len(x))] = 0
        percent = brain.agent.edge(tries) / A.Agent.SCALE * vol * 100
        edge, buy, sell = percent[:, 0], A.BUY_COST * 100, -A.SELL_COST * 100
        effect = edge.mean() - percent[:, 1:].mean(0)
        top = np.argsort(-np.abs(effect))[:3]
        return {
            "candle_time": int(c[-1, 0]), "edge": round(float(edge.mean()), 3), "buy_above": buy, "sell_below": sell,
            "enter": bool(edge.mean() > buy), "stay": bool(edge.mean() > sell),
            "votes": round(float((edge > buy).mean()), 2), "votes_stay": round(float((edge > sell).mean()), 2),
            "factors": [{"name": LABELS[A.NAMES[i]], "effect": round(float(effect[i]), 3)} for i in top],
            "lessons": brain.lessons, "approved": self.approved(),
        }

    def status(self):
        b, r = self.brain, self.report or {}
        return {"lessons": b.lessons, "learned_until": b.next, "next_lesson": b.next + (A.LEARN_EVERY + 1) * A.STEP,
                "approved": self.approved(), "error": self.error, "data_until": self.data_until or 0, "since": b.first,
                "years": [{"year": y, "agent": v["agen"], "trend": v["tren"]} for y, v in r.get("tahun", {}).items()],
                "recent": {"agent": r["dua_tahun"]["agen"], "trend": r["dua_tahun"]["tren"]} if "dua_tahun" in r else None,
                "curve": r.get("kurva", [])}
