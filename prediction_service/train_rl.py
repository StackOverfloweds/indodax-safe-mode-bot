"""Melatih agen dari riwayat, lalu menjalankannya maju minggu demi minggu seperti saat dipakai."""

import argparse
import json
import time

import numpy as np

import agent as A

PAIRS = [f"{c}_idr" for c in "ada bnb btc doge eth link ltc sol trx xrp".split()]


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--data", default="../data")
    ap.add_argument("--out", default="model/agent.npz")
    ap.add_argument("--start", default="2023-01-01", help="awal catatan keputusan; sebelumnya hanya untuk belajar")
    a = ap.parse_args()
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
