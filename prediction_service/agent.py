"""Agen reinforcement learning: memutuskan kapan memegang koin dan belajar dari akibatnya.

Double Q-learning atas dua tindakan, di luar pasar (0) atau memegang koin (1). Harga pasar tidak
dipengaruhi tindakan bot, sehingga akibat KEDUA tindakan diketahui untuk setiap candle dan
keduanya dipelajari. Jaringan memperkirakan nilai jangka panjang tiap tindakan; biaya berpindah
dihitung terpisah, jadi agen hanya bertransaksi bila untungnya melebihi biaya.
"""

import csv
import json
import os

import numpy as np

import features as F

STEP = 14400  # detik per candle
STOP_ATR = 5.0  # sama dengan STOP_ATR bot
BUY_COST = 0.003  # biaya taker dan slippage
SELL_COST = 0.0051  # ditambah pajak
LEARN_EVERY = 42  # candle; sekali seminggu. Lebih sering terbukti memperburuk hasil (README)
LEARN_STEPS = 10
NAMES = ["mom6", "mom42", "mom180", "mom540", "dist60", "dist360", "dist1200", "slope1200", "range60", "range180",
         "range540", "vol_ratio", "vol_long", "volume", "close_pos", "atr"]
MIN_CANDLES = 1260


def atr(c):
    """ATR perataan Wilder 14 candle, sama seperti strategi di Go."""
    prev = np.concatenate([c[:1, 4], c[:-1, 4]])
    tr = np.maximum(c[:, 2], prev) - np.minimum(c[:, 3], prev)
    out = np.empty(len(c))
    v = tr[0]
    for i, x in enumerate(tr):
        v += (x - v) / 14
        out[i] = v
    return out


def observe(c):
    """Keadaan pasar per candle, [n, fitur]. Setiap baris hanya memakai masa lalunya."""
    high, low, close = c[:, 2], c[:, 3], c[:, 4]
    r, lc = F.returns(c), np.log(close)
    vol = np.maximum(F._std(r, 180), 1e-4)

    def momentum(n):
        out = np.full(len(c), np.nan)
        out[n:] = lc[n:] - lc[:-n]
        return out / (vol * np.sqrt(n))

    def dist(n):
        return (lc - F._mean(lc, n)) / (vol * np.sqrt(n))

    def place(n):
        hi, lo = F._extreme(high, n, np.max), F._extreme(low, n, np.min)
        return (close - lo) / np.maximum(hi - lo, 1e-12) * 2 - 1

    trend = F._mean(lc, 1200)
    slope = np.full(len(c), np.nan)
    slope[60:] = (trend[60:] - trend[:-60]) / (vol[60:] * np.sqrt(60)) * 3
    lv = np.log1p(np.maximum(c[:, 5], 0) * close)
    out = np.stack([
        momentum(6), momentum(42), momentum(180), momentum(540), dist(60), dist(360), dist(1200), slope,
        place(60), place(180), place(540),
        np.log(np.maximum(F._std(r, 42), 1e-4) / vol), np.log(vol / np.maximum(F._std(r, 720), 1e-4)),
        (F._mean(lv, 6) - F._mean(lv, 180)) / np.maximum(F._std(lv, 180), 0.1),
        (close - low) / np.maximum(high - low, 1e-12) * 2 - 1,
        np.log(np.maximum(atr(c) / close, 1e-4) / 0.02),
    ], axis=1)
    return np.clip(out, -4, 4).astype(np.float32)


class Market:
    """Candle beberapa koin pada satu garis waktu. ok[t, k] = keputusan di t sudah diketahui akibatnya."""

    def __init__(self, coins, step=STEP):
        self.pairs = sorted(coins)
        start = min(c[0, 0] for c in coins.values())
        n = int((max(c[-1, 0] for c in coins.values()) - start) // step) + 1
        k = len(coins)
        self.time = start + np.arange(n) * step
        self.x = np.zeros((n, k, len(NAMES)), np.float32)
        self.seen = np.zeros((n, k), bool)  # keadaan lengkap, boleh memutuskan
        self.px = np.full((n, k, 4), np.nan)  # open, high, low, close
        self.atr = np.full((n, k), np.nan)
        for j, p in enumerate(self.pairs):
            c = coins[p]
            i = ((c[:, 0] - start) // step).astype(int)
            x = observe(c)
            fine = np.isfinite(x).all(1)
            self.x[i[fine], j] = x[fine]
            self.seen[i, j] = fine
            self.px[i, j] = c[:, 1:5]
            self.atr[i, j] = atr(c) / c[:, 4]
        o = self.px[:, :, 0]
        self.gain = np.zeros((n, k), np.float32)
        with np.errstate(invalid="ignore"):
            self.gain[:-2] = np.nan_to_num(np.log(o[2:] / o[1:-1]))
        have = np.isfinite(o)
        self.ok = self.seen.copy()
        self.ok[-2:] = False
        self.ok[:-2] &= have[1:-1] & have[2:]


def sync_dir(path):
    """Memastikan pergantian nama file sudah tercatat di disk sebelum listrik bisa mati."""
    fd = os.open(os.path.dirname(path) or ".", os.O_RDONLY)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)


def load(folder, pairs=None, minutes=240):
    coins = {}
    d = os.path.join(folder, "candles")
    for f in sorted(os.listdir(d)) if os.path.isdir(d) else []:
        name = f.removesuffix(f"_{minutes}.csv")
        if name == f or (pairs and name not in pairs):
            continue
        with open(os.path.join(d, f), newline="") as h:
            rows = list(csv.reader(h))
        c = np.array(rows[1:], np.float64)
        if len(c) > MIN_CANDLES:
            coins[name] = c
    return coins


class Net:
    """Beberapa jaringan kecil yang dilatih bersamaan; perbedaan pendapatnya mengukur keraguan."""

    def __init__(self, members, inputs, hidden=32, seed=0):
        r = np.random.default_rng(seed)
        sizes = [inputs, hidden, hidden, 2]
        self.w = []
        for a, b in zip(sizes, sizes[1:]):
            self.w += [r.normal(0, np.sqrt(2 / a), (members, a, b)).astype(np.float32), np.zeros((members, 1, b), np.float32)]
        self.w[4] *= 0.1
        self.m = [np.zeros_like(w) for w in self.w]
        self.v = [np.zeros_like(w) for w in self.w]
        self.t = 0

    def forward(self, x, w=None):
        w = w or self.w
        a = np.maximum(x @ w[0] + w[1], 0)
        b = np.maximum(a @ w[2] + w[3], 0)
        return a, b, b @ w[4] + w[5]

    def grads(self, x, y):
        """Gradien galat Huber terhadap target kedua tindakan. x: [anggota, n, fitur]."""
        a, b, q = self.forward(x)
        d = np.clip(q - y, -1, 1) / x.shape[1]
        db = d @ self.w[4].transpose(0, 2, 1) * (b > 0)
        da = db @ self.w[2].transpose(0, 2, 1) * (a > 0)
        t = lambda z: z.transpose(0, 2, 1)
        return [t(x) @ da, da.sum(1, keepdims=True), t(a) @ db, db.sum(1, keepdims=True), t(b) @ d, d.sum(1, keepdims=True)]

    def step(self, x, y, lr, decay):
        self.t += 1
        for i, g in enumerate(self.grads(x, y)):
            self.m[i] += 0.1 * (g - self.m[i])
            self.v[i] += 0.001 * (g * g - self.v[i])
            up = self.m[i] / (1 - 0.9**self.t) / (np.sqrt(self.v[i] / (1 - 0.999**self.t)) + 1e-8)
            self.w[i] -= lr * (up + (decay * self.w[i] if i % 2 == 0 else 0))


class Agent:
    # Reward dalam satuan ATR, sama seperti bot yang membeli lebih sedikit koin yang bergejolak.
    SCALE = 0.1

    def __init__(self, members=10, seed=0, gamma=0.99, lam=0.9, lr=3e-4, decay=0.1, hidden=32):
        self.net = Net(members, len(NAMES), hidden, seed)
        self.target = [w.copy() for w in self.net.w]
        self.rng = np.random.default_rng(seed + 1)
        self.gamma, self.lam, self.lr, self.decay, self.members = gamma, lam, lr, decay, members

    def costs(self, a):
        a = np.maximum(a, 0.002)
        return BUY_COST / a * self.SCALE, SELL_COST / a * self.SCALE

    def edge(self, x):
        """Kelebihan nilai memegang dibanding tidak, per anggota: [anggota, ...]."""
        flat = x.reshape(-1, x.shape[-1])
        q = self.net.forward(flat[None])[2]
        return (q[..., 1] - q[..., 0]).reshape(self.members, *x.shape[:-1])

    def returns(self, m, lo, hi):
        """Nilai jangka panjang tiap tindakan untuk candle lo..hi, dihitung mundur dari akibat nyata."""
        x = m.x[lo:hi]
        shape = (self.members, hi - lo, x.shape[1], 2)
        flat = x.reshape(-1, x.shape[-1])[None]
        q = self.net.forward(flat)[2].reshape(shape)
        qt = self.net.forward(flat, self.target)[2].reshape(shape)
        ok, vol = m.ok[lo:hi], np.nan_to_num(m.atr[lo:hi], nan=0.02)
        buy, sell = (z.astype(np.float32) for z in self.costs(vol))
        gain = np.clip(m.gain[lo:hi] / np.maximum(vol, 0.002), -8, 8).astype(np.float32) * self.SCALE
        out = np.zeros(shape, np.float32)
        nxt = qt[:, -1]
        for i in range(hi - lo - 1, -1, -1):
            if i + 1 < hi - lo:
                j = i + 1
                d, blend = q[:, j, :, 1] - q[:, j, :, 0], (1 - self.lam) * qt[:, j] + self.lam * nxt
                # Dari luar pasar: beli bila kelebihannya menutup biaya. Dari memegang: jual bila perlu.
                v0 = np.where(d > buy[j], blend[..., 1] - buy[j], blend[..., 0])
                v1 = np.where(d < -sell[j], blend[..., 0] - sell[j], blend[..., 1])
            else:
                v0, v1 = nxt[..., 0], nxt[..., 1]
            out[:, i, :, 0] = self.gamma * v0
            out[:, i, :, 1] = gain[i] + self.gamma * v1
            # Di celah data nilainya diambil dari jaringan, bukan dari candle yang tidak ada.
            nxt = np.where(ok[i][None, :, None], out[:, i], qt[:, i])
        return out

    def learn(self, m, end, steps, batch=256, tau=0.05):
        """Belajar dari seluruh pengalaman sebelum end. Hanya mengulang data terbaru membuat agen
        melupakan pelajaran lama, jadi contohnya diambil merata dari semua riwayat."""
        end -= 2  # akibat dua keputusan terakhir belum terjadi
        t, k = np.nonzero(m.ok[:end])
        if len(t) < batch:
            return
        y, who = self.returns(m, 0, end), np.arange(self.members)[:, None]
        for _ in range(steps):
            i = self.rng.integers(0, len(t), (self.members, batch))
            self.net.step(m.x[t[i], k[i]], y[who, t[i], k[i]], self.lr, self.decay)
            for a, b in zip(self.target, self.net.w):
                a += tau * (b - a)


def pretrain(agent, m, end, rounds=12, steps=100):
    for _ in range(rounds):
        agent.learn(m, end, steps)


def simulate(m, lo, hi, want, share=0.04):
    """Menjalankan keputusan dengan stop loss dan ukuran posisi bot. want(t, memegang) -> ingin memegang.

    Keputusan di candle t dieksekusi pada pembukaan t+1. Hasil: kurva ekuitas dan jumlah trade."""
    k = len(m.pairs)
    cash, qty, stop = np.ones(k), np.zeros(k), np.zeros(k)
    mark, curve, trades = np.ones(k), [], 0
    for t in range(lo, hi - 1):
        o, _, low, close = m.px[t + 1].T
        live = np.isfinite(o)
        w = want(t, qty > 0)
        sell = live & (qty > 0) & (~w | (o <= stop))
        cash[sell] += (qty * o * (1 - SELL_COST))[sell]
        qty[sell] = 0
        a = m.atr[t]
        buy = live & (qty == 0) & ~sell & w & (a > 0) & (STOP_ATR * np.nan_to_num(a, nan=1) < 0.5)
        size = cash * np.minimum(1, share / (STOP_ATR * np.where(a > 0, a, 1)))
        qty[buy] = (size / o * (1 - BUY_COST))[buy]
        cash[buy] -= size[buy]
        stop[buy] = (o * (1 - STOP_ATR * a))[buy]
        trades += int(buy.sum())
        hit = live & (qty > 0) & (low <= stop)
        cash[hit] += (qty * np.minimum(stop, o) * (1 - SELL_COST))[hit]
        qty[hit] = 0
        mark = np.where(live, close, mark)
        curve.append((cash + qty * mark * (1 - SELL_COST)).mean())
    return np.array(curve), trades


def trend_policy(m):
    """Strategi tren bot saat ini, sebagai pembanding."""
    hi, lo, c = m.px[:, :, 1], m.px[:, :, 2], m.px[:, :, 3]
    buy, sell = np.zeros(c.shape, bool), np.zeros(c.shape, bool)
    for j in range(c.shape[1]):
        i = np.nonzero(np.isfinite(c[:, j]))[0]
        h, l, z = hi[i, j], lo[i, j], c[i, j]
        top, bot = np.full(len(i), np.nan), np.full(len(i), np.nan)
        top[1:], bot[1:] = F._extreme(h, 180, np.max)[:-1], F._extreme(l, 60, np.min)[:-1]
        buy[i, j] = (z > top) & (z > F._mean(z, 1200))
        sell[i, j] = z < bot
    return lambda t, held: np.where(held, ~sell[t], buy[t])


def edge_policy(m, edge):
    """Keputusan agen dari rata-rata kelebihan nilai per candle [waktu, koin]."""
    buy, sell = Agent.costs(Agent, np.nan_to_num(m.atr, nan=1))
    return lambda t, held: m.seen[t] & np.where(held, edge[t] > -sell[t], edge[t] > buy[t]) | (held & ~m.seen[t])


def stats(curve, trades=0):
    c = np.concatenate([[1.0], curve])
    day = np.diff(np.log(c[::6]))
    return {"hasil": round(float(c[-1] - 1) * 100, 2), "drawdown": round(float((1 - c / np.maximum.accumulate(c)).max()) * 100, 2),
            "sharpe": round(float(day.mean() / day.std() * np.sqrt(365)), 2) if day.std() > 0 else 0.0, "trade": trades}


class Brain:
    """Agen beserta catatan keputusannya. Pelatihan awal dan layanan memakai jalur yang sama:
    putuskan dulu, catat, baru belajar. Jadi catatannya selalu dari data yang belum dipelajari."""

    def __init__(self, agent, pairs, start, first):
        self.agent, self.pairs = agent, list(pairs)
        self.start = int(start)  # awal riwayat saat dilatih
        self.first = self.next = int(first)  # awal catatan, dan awal blok yang belum dipelajari
        self.edge = np.zeros((0, len(pairs)), np.float32)
        self.lessons = 0

    def due(self, m):
        return self.next + LEARN_EVERY * STEP <= m.time[-1] + STEP

    def advance(self, m):
        """Memproses satu blok yang sudah lengkap."""
        if m.pairs != self.pairs:
            raise ValueError("daftar koin berbeda dari saat dilatih")
        if m.time[0] > self.start:
            raise ValueError("riwayat candle terpotong; jalankan: make data")
        lo = int((self.next - m.time[0]) // STEP)
        self.edge = np.concatenate([self.edge, self.agent.edge(m.x[lo:lo + LEARN_EVERY]).mean(0)])
        self.agent.learn(m, lo + LEARN_EVERY, LEARN_STEPS)
        if not all(np.isfinite(w).all() for w in self.agent.net.w):
            raise ValueError("hasil belajar tidak wajar")
        self.next += LEARN_EVERY * STEP
        self.lessons += 1

    def report(self, m):
        """Membandingkan catatan agen dengan strategi tren pada aturan risiko yang sama."""
        lo = int((self.first - m.time[0]) // STEP)
        hi = lo + len(self.edge)
        edge = np.full(m.ok.shape, np.nan, np.float32)
        edge[lo:hi] = self.edge
        mine, trend = edge_policy(m, edge), trend_policy(m)
        both = lambda a, b: {"agen": stats(*simulate(m, a, b, mine)), "tren": stats(*simulate(m, a, b, trend))}
        out = {"tahun": {}}
        for y in range(np.datetime64(self.first, "s").astype("datetime64[Y]").astype(int) + 1970, 2100):
            a, b = (int((np.datetime64(f"{z}-01-01", "s").astype(int) - m.time[0]) // STEP) for z in (y, y + 1))
            if a >= hi:
                break
            if min(b, hi) - max(a, lo) > LEARN_EVERY:
                out["tahun"][str(y)] = both(max(a, lo), min(b, hi))
        year = 365 * 6
        if hi - lo >= 2 * year:
            last, h1, h2 = both(hi - 2 * year, hi), both(hi - 2 * year, hi - year), both(hi - year, hi)
            out["dua_tahun"] = last
            # Ditetapkan sebelum data 2025-2026 dibuka. Jangan dilonggarkan agar agen lolos.
            out["layak"] = bool(h1["agen"]["hasil"] > 0 and h2["agen"]["hasil"] > 0
                                and last["agen"]["sharpe"] >= last["tren"]["sharpe"])
        else:
            out["layak"] = False
        a, b = simulate(m, lo, hi, mine)[0], simulate(m, lo, hi, trend)[0]
        pick = np.unique(np.linspace(0, len(a) - 1, min(len(a), 200)).astype(int))
        out["kurva"] = [[int(self.first + (i + 1) * STEP), round(float(a[i]), 4), round(float(b[i]), 4)] for i in pick]
        return out

    def save(self, path):
        """Ditulis ke file sementara dulu agar mati listrik tidak merusak otak agen."""
        a, tmp = self.agent, path + ".tmp"
        os.makedirs(os.path.dirname(path) or ".", exist_ok=True)
        parts = {f"{k}{i}": w for k, ws in (("w", a.net.w), ("m", a.net.m), ("v", a.net.v), ("g", a.target)) for i, w in enumerate(ws)}
        info = {"fitur": NAMES, "pairs": self.pairs, "start": self.start, "first": self.first, "next": self.next,
                "lessons": self.lessons, "t": a.net.t, "rng": a.rng.bit_generator.state, "members": a.members}
        with open(tmp, "wb") as f:
            np.savez(f, info=np.array(json.dumps(info)), edge=self.edge, **parts)
            f.flush()
            os.fsync(f.fileno())
        os.replace(tmp, path)
        sync_dir(path)

    @classmethod
    def load(cls, path):
        with np.load(path, allow_pickle=False) as z:
            info = json.loads(str(z["info"]))
            if info["fitur"] != NAMES:
                raise ValueError("agen dilatih dengan fitur berbeda; jalankan: make train-rl")
            agent = Agent(info["members"])
            for k, ws in (("w", agent.net.w), ("m", agent.net.m), ("v", agent.net.v), ("g", agent.target)):
                ws[:] = [z[f"{k}{i}"] for i in range(len(ws))]
            agent.net.t, agent.rng.bit_generator.state = info["t"], info["rng"]
            b = cls(agent, info["pairs"], info["start"], info["first"])
            b.next, b.lessons, b.edge = info["next"], info["lessons"], z["edge"]
        return b
