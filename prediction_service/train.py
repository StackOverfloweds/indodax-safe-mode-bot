"""Melatih model dan menilai kelayakannya. Jalankan: python train.py --data ../data

Data dibagi menurut waktu, dengan jeda sepanjang horizon agar label tidak bocor:
  latih s/d 2022 | henti-dini 2023 | gerbang 2024 | uji 2025 dan seterusnya
Kelayakan dinilai pada 2023 dan 2024.
Bagian uji hanya dilaporkan, tidak pernah menentukan kelayakan.
"""

import argparse
import calendar
import glob
import json
import os
import time

os.environ.setdefault("TF_CPP_MIN_LOG_LEVEL", "2")
import numpy as np
import tensorflow as tf
from tensorflow import keras

import features as F

SEEDS = 3
STRIDE = 3  # candle berdekatan hampir sama; ambil satu dari tiga


def ts(year):
    return calendar.timegm((year, 1, 1, 0, 0, 0))


SPLITS = {"latih": (0, ts(2023)), "henti": (ts(2023), ts(2024)), "gerbang": (ts(2024), ts(2025)), "uji": (ts(2025), 2**62)}


def samples(path):
    c = F.load_csv(path)
    x, r, now = F.build(c), F.returns(c), F.recent_vol(c)
    idx = np.arange(F.MIN_CANDLES, len(c) - F.HORIZON, STRIDE)
    if not len(idx):
        return None
    log_close = np.log(c[:, 4])
    up = log_close[idx + F.HORIZON] > log_close[idx]
    future = np.array([np.std(r[i + 1:i + 1 + F.HORIZON]) for i in idx])
    vol = np.log(np.maximum(future, 1e-5) / now[idx])  # perubahan terhadap volatilitas sekarang
    return dict(x=np.stack([x[i - F.STEPS + 1:i + 1] for i in idx]), up=up.astype(np.float32),
                vol=vol.astype(np.float32), t=c[idx, 0], end=c[idx + F.HORIZON, 0])


def dataset(paths):
    parts = [s for s in map(samples, paths) if s]
    if not parts:
        raise SystemExit("candle tidak cukup untuk melatih")
    d = {k: np.concatenate([p[k] for p in parts]) for k in parts[0]}
    out = {}
    for name, (a, b) in SPLITS.items():
        m = (d["t"] >= a) & (d["end"] < b)
        if m.sum() < 200:
            raise SystemExit(f"bagian {name} hanya {m.sum()} contoh; unduh candle sejak 2019")
        out[name] = {k: v[m] for k, v in d.items()}
    return out


def load(folder):
    """Memuat meta dan seluruh model hasil pelatihan."""
    with open(os.path.join(folder, "meta.json")) as f:
        meta = json.load(f)
    if (meta["langkah"], meta["horizon"], meta["fitur"]) != (F.STEPS, F.HORIZON, F.NAMES):
        raise ValueError("model dilatih dengan fitur berbeda; latih ulang")
    models = []
    for seed in range(meta["seeds"]):
        m = network()
        m.load_weights(os.path.join(folder, f"{seed}.weights.h5"))
        models.append(m)
    return meta, models


def network():
    inp = keras.Input((F.STEPS, len(F.NAMES)))
    h = keras.layers.Conv1D(24, 5, padding="causal", activation="relu", kernel_regularizer=keras.regularizers.l2(1e-4))(inp)
    h = keras.layers.GRU(24)(h)
    h = keras.layers.Concatenate()([h, keras.layers.Lambda(lambda z: z[:, -1, :], output_shape=(len(F.NAMES),))(inp)])
    h = keras.layers.Dropout(0.4)(h)
    h = keras.layers.Dense(24, activation="relu")(h)
    h = keras.layers.Dropout(0.3)(h)
    m = keras.Model(inp, {"up": keras.layers.Dense(1, activation="sigmoid", name="up")(h),
                          "vol": keras.layers.Dense(1, name="vol")(h)})
    m.compile(keras.optimizers.Adam(5e-4), loss={"up": "binary_crossentropy", "vol": "huber"}, loss_weights={"up": 1.0, "vol": 2.0})
    return m


def auc(y, p):
    order = np.argsort(p, kind="stable")
    rank = np.empty(len(p))
    rank[order] = np.arange(1, len(p) + 1)
    n1 = y.sum()
    return float((rank[y > 0.5].sum() - n1 * (n1 + 1) / 2) / max(n1 * (len(y) - n1), 1))


def score(d, p_up, p_vol, base_up, base_vol):
    """skill > 0 berarti galat lebih kecil dari pembanding yang ditetapkan di data latih."""
    return {
        "contoh": int(len(d["up"])),
        "porsi_naik": round(float(d["up"].mean()), 4),
        "auc_arah": round(auc(d["up"], p_up), 4),
        "skill_arah": round(1 - float(np.mean((p_up - d["up"]) ** 2) / np.mean((base_up - d["up"]) ** 2)), 4),
        "skill_volatilitas": round(1 - float(np.mean((p_vol - d["vol"]) ** 2) / np.mean((base_vol(d) - d["vol"]) ** 2)), 4),
    }


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--data", default="../data")
    ap.add_argument("--out", default="model")
    ap.add_argument("--epochs", type=int, default=30)
    a = ap.parse_args()
    paths = sorted(glob.glob(os.path.join(a.data, "candles", "*_240.csv")))
    if not paths:
        raise SystemExit("tidak ada candle; jalankan dulu: make data")
    d = dataset(paths)
    base_up = float(d["latih"]["up"].mean())
    # Pembanding volatilitas: regresi linear pada rasio volatilitas terkini (kembali ke rata-rata).
    ratio = lambda s: s["x"][:, -1, F.NAMES.index("vol_ratio")]
    slope, offset = np.polyfit(ratio(d["latih"]), d["latih"]["vol"], 1)
    base_vol = lambda s: slope * ratio(s) + offset

    os.makedirs(a.out, exist_ok=True)
    preds = {k: [] for k in d}
    for seed in range(SEEDS):
        keras.utils.set_random_seed(seed)
        m = network()
        y = lambda s: {"up": s["up"], "vol": s["vol"]}
        h = m.fit(d["latih"]["x"], y(d["latih"]), validation_data=(d["henti"]["x"], y(d["henti"])), epochs=a.epochs,
                  batch_size=256, verbose=0, callbacks=[keras.callbacks.EarlyStopping(patience=5, restore_best_weights=True)])
        print(f"seed {seed}: {len(h.history['loss'])} epoch, val {min(h.history['val_loss']):.4f}", flush=True)
        m.save_weights(os.path.join(a.out, f"{seed}.weights.h5"))
        for k, s in d.items():
            q = m.predict(s["x"], batch_size=2048, verbose=0)
            preds[k].append((q["up"][:, 0], q["vol"][:, 0]))
    report = {}
    for k, s in d.items():
        up, vol = (np.mean([p[i] for p in preds[k]], axis=0) for i in (0, 1))
        report[k] = score(s, up, vol, base_up, base_vol)
        print(k, report[k])
    held_out = [report["henti"], report["gerbang"]]
    meta = {
        "versi": time.strftime("%Y%m%d-%H%M%S"),
        "langkah": F.STEPS, "horizon": F.HORIZON, "fitur": F.NAMES, "seeds": SEEDS,
        # Harus lolos di dua periode terpisah; satu periode saja mudah lolos karena kebetulan.
        # Jangan dilonggarkan agar model lolos.
        "arah_layak": all(r["auc_arah"] >= 0.53 and r["skill_arah"] > 0 for r in held_out),
        "volatilitas_layak": all(r["skill_volatilitas"] >= 0.02 for r in held_out),
        "laporan": report,
    }
    with open(os.path.join(a.out, "meta.json"), "w") as f:
        json.dump(meta, f, indent=2)
    print("arah layak:", meta["arah_layak"], "| volatilitas layak:", meta["volatilitas_layak"])


if __name__ == "__main__":
    main()
