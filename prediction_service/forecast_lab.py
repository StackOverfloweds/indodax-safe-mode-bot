"""Membandingkan LightGBM dengan jaringan peluang yang sekarang, secara offline.

Keduanya maju minggu demi minggu dengan jalur yang sama: memperkirakan, mencatat, baru belajar. Syarat mengganti
model, ditetapkan sebelum hasil dilihat: rata-rata kemampuan pada 4 jam, 1 hari, dan 7 hari naik minimal 0,5 poin
DAN rata-rata ketepatan arah tidak turun, masing-masing di 2021-2022 dan 2023-2024.

  pip install -r requirements-lab.txt
  python forecast_lab.py pohon 0 hasil-ramal/    # jaringan, pohon, atau pohon-dunia
  python forecast_lab.py report hasil-ramal/
"""

import json
import os
import sys

import numpy as np

import agent as A
import forecast as FC
import lab as L
import world


class Trees:
    """Peluang tiga kelas per jangka waktu dari LightGBM, dengan bentuk yang sama seperti FC.Net."""

    def __init__(self, horizons, seed):
        self.horizons, self.seed, self.models, self.w = horizons, seed, None, [np.zeros(1)]

    def prob(self, x):
        flat = x.reshape(-1, x.shape[-1])
        if self.models is None:
            return np.full((*x.shape[:-1], len(self.horizons), 3), 1 / 3, np.float32)
        return np.stack([b.predict(flat) for b in self.models], 1).reshape(*x.shape[:-1], len(self.horizons), 3).astype(np.float32)

    def fit(self, x, z, t):
        import lightgbm

        self.models = []
        for i, h in enumerate(self.horizons):
            # Keputusan yang berdekatan berbagi sebagian besar akibatnya; ambil sebagian agar tidak terlihat seperti bukti baru.
            k = (z[:, i] >= 0) & (t % max(1, h // 6) == 0)
            d = lightgbm.Dataset(x[k], z[k, i])
            self.models.append(lightgbm.train(
                dict(objective="multiclass", num_class=3, learning_rate=0.03, num_leaves=15, min_data_in_leaf=300, lambda_l2=10,
                     feature_fraction=0.7, bagging_fraction=0.7, bagging_freq=1, num_threads=2, seed=self.seed, verbosity=-1), d, 200))


class Forest(FC.Forecaster):
    """Dilatih ulang dari awal setiap 26 minggu dengan seluruh riwayat sampai saat itu."""

    REFIT = 26

    def __init__(self, *a, **kw):
        super().__init__(*a, **kw)
        self.net = Trees(self.horizons, self.seed)

    def learn(self, m, y, end, steps):
        if self.lessons % self.REFIT and self.net.models:
            return
        ok, z = m.seen[:end], y[:end].copy()
        for i, h in enumerate(self.horizons):
            z[max(0, end - h - 1):, :, i] = -1
        self.net.fit(m.x[:end][ok], z[ok], np.nonzero(ok)[0])


def rate(p, z):
    """Kemampuan (persen lebih baik dari menebak rata-rata), ketepatan arah, dan galat peluang untung yang diucapkan."""
    k = (z >= 0) & np.isfinite(p).all(-1)
    p, z = p[k], z[k]
    base = np.bincount(z, minlength=3) / len(z)
    skill = 1 - (-np.log(p[np.arange(len(z)), z] + 1e-9).mean()) / -(base * np.log(base)).sum()
    move, g = z != FC.FLAT, p[:, FC.GAIN]
    bins = np.array_split(np.argsort(g, kind="stable"), 10)
    return {"kemampuan": float(skill * 100), "arah": FC.auc(z[move] == FC.GAIN, (g - p[:, FC.LOSS])[move]),
            "meleset": float(np.mean([abs(g[b].mean() - (z[b] == FC.GAIN).mean()) for b in bins]) * 100)}


def run(model, seed, folder, data="../data"):
    m = L.market(data)
    if model == "pohon-dunia":
        world.add(m, data, world.SOURCES)
    p, y = L.chances(m, seed, FC.Forecaster if model == "jaringan" else Forest)
    out = {}
    for name, (a, b) in L.PERIODS.items():
        i, j = (int((L.when(s) - m.time[0]) // A.STEP) for s in (a, b))
        out[name] = [rate(p[i:j, :, h], y[i:j, :, h]) for h in range(4)]
    os.makedirs(folder, exist_ok=True)
    with open(os.path.join(folder, f"{model}-{seed}.json"), "w") as f:
        json.dump(out, f)


def judge(mine, base):
    """mine, base: {periode: [hasil per jangka waktu]} yang sudah dirata-rata."""
    avg = lambda r, k: np.mean([x[k] for x in r[:3]])
    return all(avg(mine[p], "kemampuan") - avg(base[p], "kemampuan") >= 0.5 and avg(mine[p], "arah") >= avg(base[p], "arah") for p in base)


def report(folder):
    rows = {}
    for f in sorted(os.listdir(folder)):
        with open(os.path.join(folder, f)) as h:
            rows.setdefault(f[:-5].rsplit("-", 1)[0], []).append(json.load(h))
    mean = {n: {p: [{k: float(np.mean([r[p][i][k] for r in rs])) for k in rs[0][p][i]} for i in range(4)] for p in rs[0]} for n, rs in rows.items()}
    for p in L.PERIODS:
        for i, h in enumerate(FC.FAMILIES["240"]["names"]):
            print(f"{p} {h:8}" + "".join(f" | {n} " + " ".join(f"{k} {v:.3f}" for k, v in r[p][i].items()) for n, r in mean.items()))
    for n in mean:
        if n != "jaringan":
            print(n, "LOLOS" if judge(mean[n], mean["jaringan"]) else "tidak lolos")


if __name__ == "__main__":
    if sys.argv[1] == "report":
        report(sys.argv[2])
    else:
        run(sys.argv[1], int(sys.argv[2]), sys.argv[3])
