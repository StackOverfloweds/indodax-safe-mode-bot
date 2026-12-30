"""Memperkirakan peluang setiap koin untung, datar, atau rugi pada beberapa jangka waktu.

Untung berarti naik melebihi biaya beli dan jual; rugi berarti turun sejauh itu juga. Setiap perkiraan
dicatat, dinilai setelah waktunya lewat, lalu dipakai dua kali: melatih jaringan, dan mengukur seberapa
besar perkiraan itu boleh dipercaya. Jangka waktu yang catatannya buruk ditarik ke rata-rata kejadian.
"""

import json
import os

import numpy as np

import agent as A

COST = A.BUY_COST + A.SELL_COST
LOSS, FLAT, GAIN = 0, 1, 2
# minutes: ukuran candle. every: candle antar pelajaran. window: candle untuk mengukur kepercayaan.
FAMILIES = {
    "240": dict(minutes=240, horizons=[1, 6, 42, 180], names=["4 jam", "1 hari", "7 hari", "30 hari"], every=42, window=2190),
    "15": dict(minutes=15, horizons=[1, 4], names=["15 menit", "1 jam"], every=96, window=2880),
}


def outcomes(m, horizons):
    """Kelas akibat untuk keputusan di tiap candle: masuk di pembukaan berikutnya; -1 = belum diketahui."""
    o = np.log(m.px[:, :, 0])
    n = len(o)
    out = np.full((n, o.shape[1], len(horizons)), -1, np.int64)
    for i, h in enumerate(horizons):
        if n <= h + 1:
            continue
        r = o[h + 1:] - o[1:n - h]
        out[:n - h - 1, :, i] = np.where(np.isnan(r), -1, np.where(r > COST, GAIN, np.where(r < -COST, LOSS, FLAT)))
    out[~m.seen] = -1
    return out


class Net(A.Net):
    """Jaringan yang sama dengan agen, tetapi keluarannya peluang tiga kelas per jangka waktu."""

    def __init__(self, members, horizons, hidden=32, seed=0):
        super().__init__(members, len(A.NAMES), hidden, seed)
        r = np.random.default_rng(seed + 9)
        self.h = horizons
        self.w[4] = r.normal(0, 0.02, (members, hidden, 3 * horizons)).astype(np.float32)
        self.w[5] = np.zeros((members, 1, 3 * horizons), np.float32)
        self.m = [np.zeros_like(w) for w in self.w]
        self.v = [np.zeros_like(w) for w in self.w]

    def soft(self, q):
        q = q.reshape(*q.shape[:-1], self.h, 3)
        e = np.exp(q - q.max(-1, keepdims=True))
        return e / e.sum(-1, keepdims=True)

    def grads(self, x, y):
        a, b, q = self.forward(x)
        hot = np.eye(3, dtype=np.float32)[np.maximum(y, 0)]
        d = ((self.soft(q) - hot) * (y >= 0)[..., None]).reshape(q.shape) / x.shape[1]
        t = lambda z: z.transpose(0, 2, 1)
        db = d @ t(self.w[4]) * (b > 0)
        da = db @ t(self.w[2]) * (a > 0)
        return [t(x) @ da, da.sum(1, keepdims=True), t(a) @ db, db.sum(1, keepdims=True), t(b) @ d, d.sum(1, keepdims=True)]

    def prob(self, x):
        """[..., fitur] -> [..., jangka waktu, 3]"""
        flat = x.reshape(-1, x.shape[-1])
        return self.soft(self.forward(flat[None])[2]).mean(0).reshape(*x.shape[:-1], self.h, 3)


class Forecaster:
    FIRST, MORE, BATCH = 3000, 25, 512

    def __init__(self, family, pairs, start, first, members=5, seed=0):
        f = FAMILIES[family]
        self.family, self.pairs, self.start = family, list(pairs), int(start)
        self.horizons, self.names, self.every, self.window = f["horizons"], f["names"], f["every"], f["window"]
        self.step = f["minutes"] * 60
        self.keep = 2 * self.window + max(self.horizons)
        self.members, self.seed = members, seed
        self.net, self.rng = Net(members, len(self.horizons), seed=seed), np.random.default_rng(seed + 1)
        self.next = self.since = int(first)  # akhir dan awal catatan
        shape = (0, len(pairs), len(self.horizons), 3)
        self.raw, self.said = np.zeros(shape, np.float32), np.zeros(shape, np.float32)
        self.trust = np.zeros(len(self.horizons), np.float32)
        self.base = np.full((len(self.horizons), 3), 1 / 3, np.float32)
        self.lessons = 0

    def index(self, m, t):
        return int((t - m.time[0]) // self.step)

    def learn(self, m, y, end, steps):
        ok, z = m.seen[:end], y[:end].copy()
        for i, h in enumerate(self.horizons):
            z[max(0, end - h - 1):, :, i] = -1  # belum terjadi pada saat itu
        x, z = m.x[:end][ok], z[ok]
        if len(x) < self.BATCH:
            return
        for _ in range(steps):
            i = self.rng.integers(0, len(x), (self.members, self.BATCH))
            self.net.step(x[i], z[i], 1e-3, 0.1)

    def judge(self, m, y, end):
        """Menentukan kepercayaan tiap jangka waktu dari perkiraan yang akibatnya sudah diketahui."""
        lo = self.index(m, self.since)
        for i, h in enumerate(self.horizons):
            b = end - h - 1
            a = max(lo, b - self.window)
            if b <= a:
                continue
            p, z = self.raw[a - lo:b - lo, :, i], y[a:b, :, i]
            k = z >= 0
            if k.sum() < 500:
                continue
            p, z = p[k], z[k]
            base = np.bincount(z, minlength=3) / len(z)
            grid = np.linspace(0, 1, 11)
            loss = [-np.log((g * p + (1 - g) * base)[np.arange(len(z)), z] + 1e-9).mean() for g in grid]
            self.trust[i], self.base[i] = grid[int(np.argmin(loss))], base

    def blend(self, p):
        t = self.trust[:, None]
        return t * p + (1 - t) * self.base

    def due(self, m):
        return self.next + self.every * self.step <= m.time[-1] + self.step

    def check(self, m):
        if m.pairs != self.pairs:
            raise ValueError("daftar koin berbeda dari saat dilatih")

    def advance(self, m, y=None):
        """Memperkirakan satu blok, mencatatnya, lalu belajar dari yang sudah terjadi."""
        self.check(m)
        y = outcomes(m, self.horizons) if y is None else y
        lo = self.index(m, self.next)
        end = lo + self.every
        p = self.net.prob(m.x[lo:end])
        self.raw = np.concatenate([self.raw, p])[-self.keep:]
        self.said = np.concatenate([self.said, self.blend(p)])[-self.keep:]
        self.next += self.every * self.step
        self.since = self.next - len(self.raw) * self.step
        self.learn(m, y, end, self.MORE)
        self.judge(m, y, end)
        if not all(np.isfinite(w).all() for w in self.net.w):
            raise ValueError("hasil belajar tidak wajar")
        self.lessons += 1

    def report(self, m):
        """Nilai rapor dari perkiraan yang benar-benar diucapkan sebelum kejadiannya."""
        y, lo, out = outcomes(m, self.horizons), self.index(m, self.since), []
        for i, name in enumerate(self.names):
            z = y[lo:lo + len(self.said), :, i]
            k = z >= 0
            p, z = self.said[:, :, i][k], z[k]
            if len(z) < 500:
                out.append({"horizon": name, "samples": int(len(z)), "skill": 0.0, "direction": 0.5, "said": 0.0, "happened": 0.0, "proven": False})
                continue
            rate = np.bincount(z, minlength=3) / len(z)
            guess = -(rate * np.log(rate + 1e-9)).sum()
            skill = 1 - float(-np.log(p[np.arange(len(z)), z] + 1e-9).mean() / guess)
            move = z != FLAT
            top = p[:, GAIN] >= np.quantile(p[:, GAIN], 0.9)  # sepersepuluh peluang tertinggi
            out.append({
                "horizon": name, "samples": int(len(z)), "skill": round(skill * 100, 2),
                "direction": round(auc(z[move] == GAIN, p[move, GAIN] - p[move, LOSS]), 3),
                "said": round(float(p[top, GAIN].mean()) * 100, 1), "happened": round(float((z[top] == GAIN).mean()) * 100, 1),
                "proven": bool(skill > 0.005 and self.trust[i] >= 0.5),
            })
        return out

    def predict(self, x):
        """Peluang untuk satu keadaan pasar: satu baris per jangka waktu."""
        p = self.blend(self.net.prob(x[None])[0])
        return [{"horizon": n, "gain": round(float(q[GAIN]), 3), "flat": round(float(q[FLAT]), 3), "loss": round(float(q[LOSS]), 3),
                 "trust": round(float(t), 1)} for n, q, t in zip(self.names, p, self.trust)]

    def save(self, path):
        info = {"fitur": A.NAMES, "family": self.family, "pairs": self.pairs, "start": self.start, "next": self.next, "since": self.since,
                "lessons": self.lessons, "members": self.members, "t": self.net.t, "rng": self.rng.bit_generator.state}
        parts = {f"{k}{i}": w for k, ws in (("w", self.net.w), ("m", self.net.m), ("v", self.net.v)) for i, w in enumerate(ws)}
        tmp = path + ".tmp"
        os.makedirs(os.path.dirname(path) or ".", exist_ok=True)
        with open(tmp, "wb") as f:
            np.savez(f, info=np.array(json.dumps(info)), raw=self.raw, said=self.said, trust=self.trust, base=self.base, **parts)
            f.flush()
            os.fsync(f.fileno())
        os.replace(tmp, path)
        A.sync_dir(path)

    @classmethod
    def load(cls, path):
        with np.load(path, allow_pickle=False) as z:
            info = json.loads(str(z["info"]))
            if info["fitur"] != A.NAMES:
                raise ValueError("model perkiraan dilatih dengan fitur berbeda; jalankan: make train-rl")
            f = cls(info["family"], info["pairs"], info["start"], info["next"], info["members"])
            for k, ws in (("w", f.net.w), ("m", f.net.m), ("v", f.net.v)):
                ws[:] = [z[f"{k}{i}"] for i in range(len(ws))]
            f.net.t, f.rng.bit_generator.state = info["t"], info["rng"]
            f.raw, f.said, f.trust, f.base = z["raw"], z["said"], z["trust"], z["base"]
            f.since, f.lessons = info["since"], info["lessons"]
        return f


def auc(up, s):
    """Peluang koin yang naik diberi nilai lebih tinggi dari yang turun; 0,5 = tebakan acak."""
    order = np.argsort(s, kind="stable")
    rank = np.empty(len(s))
    rank[order] = np.arange(1, len(s) + 1)
    n = int(up.sum())
    return float((rank[up].sum() - n * (n + 1) / 2) / max(n * (len(s) - n), 1))


def train(family, m, first, log=print):
    """Pelatihan awal, lalu maju blok demi blok persis seperti saat dipakai."""
    f = Forecaster(family, m.pairs, m.time[0], first)
    y = outcomes(m, f.horizons)
    f.learn(m, y, f.index(m, first), f.FIRST)
    while f.due(m):
        f.advance(m, y)
    log(f"perkiraan {', '.join(f.names)}: {f.lessons} pelajaran")
    return f
