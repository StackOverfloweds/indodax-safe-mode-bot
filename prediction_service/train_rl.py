"""Melatih agen dan model peluang dari riwayat, lalu menjalankannya maju seperti saat dipakai."""

import argparse
import json
import os
import time

import numpy as np

import agent as A
import forecast as FC

PAIRS = [f"{c}_idr" for c in "ada bnb btc doge eth link ltc sol trx xrp".split()]


def forecasts(a):
    for family, f in FC.FAMILIES.items():
        coins = A.load(a.data, PAIRS, f["minutes"])
        if len(coins) < len(PAIRS):
            raise SystemExit(f"candle {f['minutes']} menit belum lengkap; jalankan dulu: make data")
        step = f["minutes"] * 60
        m = A.Market(coins, step)
        first = int(np.datetime64(a.start, "s").astype(int))
        if f["minutes"] < 240:  # riwayatnya lebih pendek: tiga bulan pertama hanya untuk belajar
            first = int(m.time[0]) + 1260 * step + 90 * 86400
        if first + 2 * f["every"] * step > m.time[-1]:
            raise SystemExit("riwayat terlalu pendek; jalankan: make data")
        model = FC.train(family, m, first, lambda s: print(s, flush=True))
        for r in model.report(m):
            print(f"  {r['horizon']:9} kemampuan {r['skill']:+.1f}%, arah {r['direction']:.3f} (0,5 = acak), "
                  f"peluang tertinggi: diucapkan {r['said']}%, terjadi {r['happened']}%")
        model.save(os.path.join(os.path.dirname(a.out), f"forecast{family}.npz"))


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--data", default="../data")
    ap.add_argument("--out", default="model/agent.npz")
    ap.add_argument("--start", default="2023-01-01", help="awal catatan keputusan; sebelumnya hanya untuk belajar")
    ap.add_argument("--only", choices=["agent", "forecast"])
    a = ap.parse_args()
    if a.only != "agent":
        forecasts(a)
    if a.only != "forecast":
        agent(a)


def agent(a):
    coins = A.load(a.data, PAIRS)
    if len(coins) < len(PAIRS):
        raise SystemExit("candle belum lengkap; jalankan dulu: make data")
    m = A.Market(coins)
    first = int(np.datetime64(a.start, "s").astype(int))
    lo = int((first - m.time[0]) // A.STEP)
    if lo < 2 * 365 * 6:
        raise SystemExit("riwayat terlalu pendek; jalankan: make data")
    began = time.time()
    brain = A.Brain(A.Agent(), m.pairs, m.time[0], first)
    A.pretrain(brain.agent, m, lo)
    print(f"belajar awal selesai ({time.time() - began:.0f} detik)", flush=True)
    while brain.due(m):
        brain.advance(m)
        if brain.lessons % 26 == 0:
            print(f"maju sampai {np.datetime64(brain.next, 's').astype('datetime64[D]')}", flush=True)
    r = brain.report(m)
    for year, v in r["tahun"].items():
        print(year, "agen", v["agen"], "| tren", v["tren"])
    print("dua tahun terakhir:", json.dumps(r["dua_tahun"]))
    print("layak memutuskan di mode live:", r["layak"])
    brain.save(a.out)


if __name__ == "__main__":
    main()
