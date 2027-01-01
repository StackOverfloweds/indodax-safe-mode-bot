"""Menguji penguatan agen secara offline. Tidak dipakai bot maupun layanan.

Setiap ide diuji sendiri terhadap agen sekarang (e0) dengan bilangan acak yang sama. Semua keputusan dibuat
sebelum candle-nya dipelajari. Syarat lolos ditetapkan sebelum hasil dilihat (lihat judge):

  2023-2024: Sharpe rata-rata naik minimal 0,10, drawdown tidak lebih besar, menang di minimal 5 dari 6 ulangan
  2021-2022: Sharpe dan drawdown rata-rata tidak lebih buruk

Data mulai 2025 tidak dimuat: sudah terpakai saat memilih agen, jadi bukan lagi ujian yang bersih.

  python lab.py run stop 0 hasil/    # satu ide, satu bilangan acak
  python lab.py report hasil/

Uji berjalan: kode dan pengaturan yang sama persis, dinilai hanya pada candle mulai 2027 yang belum ada saat
semua ini ditulis. Jalankan kapan saja setelah make data:

  python lab.py maju e0 0 maju/
  python lab.py report maju/
"""

import copy
import json
import os
import sys
import time

import numpy as np

import agent as A
import features as F
import forecast as FC
import world
from train_rl import PAIRS

LEARNING = ("stop", "laju", "bobot", "gamma")  # mengubah cara belajar
POLICY = ("yakin", "jera")  # mengubah cara memakai hasil belajar e0
# Sumber di world.SOURCES, dan "ramal" (perkiraan peluang), menambah apa yang dilihat agen.
SINCE, UNTIL = "2021-01-01", "2025-01-01"
PERIODS = {"2021-2022": ("2021-01-01", "2023-01-01"), "2023-2024": ("2023-01-01", "2025-01-01")}
FORWARD = "2027-01-01"
STOP_LOOK = 1080  # candle; stop yang baru kena setelah 180 hari diabaikan


def when(s):
    return int(np.datetime64(s, "s").astype(int))


def shift(m, span=42, past=2190):
    """Seberapa tidak biasa pasar sekarang, 0 sampai 1. Nol kecuali termasuk 20% paling tidak biasa sejauh ini."""
    seen = m.seen[..., None]
    avg = (m.x * seen).sum(1) / np.maximum(seen.sum(1), 1)
    z = np.zeros(len(avg))
    for x in avg.T.astype(float):
        z += np.abs(F._mean(x, span) - F._mean(x, past)) / np.maximum(F._std(x, past), 0.05)
    return z


def unusual(z, end):
    past = z[:end][np.isfinite(z[:end])]
    if len(past) < 500:
        return 0.0
    return float(max(0.0, (past <= past[-1]).mean() - 0.8) / 0.2)


def stops(m):
    """Untuk pembelian baru di tiap keputusan: keputusan terakhir sebelum stop kena (-1 = tidak kena), dan
    gerak dari pembukaan candle itu ke harga jualnya."""
    n, k = m.ok.shape
    o, low = m.px[:, :, 0], m.px[:, :, 2]
    level = np.full((n, k), np.nan)
    level[:-1] = o[1:] * (1 - A.STOP_ATR * m.atr[:-1])
    hit, part = np.full((n, k), -1), np.zeros((n, k))
    with np.errstate(invalid="ignore"):
        for h in range(min(STOP_LOOK, n - 1)):
            t = n - 1 - h
            new = (hit[:t] < 0) & (low[h + 1:] <= level[:t])
            i, j = np.nonzero(new)
            hit[i, j] = i + h
            part[i, j] = np.log(np.minimum(level[i, j], o[i + h + 1, j]) / o[i + h + 1, j])
    return hit, part


class Agent(A.Agent):
    """Agen sekarang ditambah penguatan yang dinyalakan satu per satu; tanpa itu hasilnya sama persis."""

    def __init__(self, on=(), inputs=len(A.NAMES), **kw):
        super().__init__(**kw)
        if inputs != len(A.NAMES):
            self.net = A.Net(self.members, inputs, kw.get("hidden", 32), kw.get("seed", 0))
            self.target = [w.copy() for w in self.net.w]
        self.on, self.count, self.scale = frozenset(on), 0, np.ones(inputs, np.float32)
        self.lr0, self.gamma0 = self.lr, self.gamma

    def edge(self, x):
        return super().edge(x * self.scale if "bobot" in self.on else x)

    def prepare(self, m):
        self.shift = shift(m) if self.on & {"laju", "gamma"} else None
        self.stops = stops(m) if "stop" in self.on else None

    def learn(self, m, end, steps, **kw):
        new = unusual(self.shift, end - 2) if self.shift is not None else 0.0
        if "laju" in self.on:  # tidak pernah di bawah separuh, agar agen tetap bisa belajar
            self.lr = self.lr0 * (0.5 + 0.5 / np.sqrt(1 + self.count / 26)) * (1 + new)
        if "gamma" in self.on:
            self.gamma = float(np.clip(self.gamma0 - 0.02 * new, 0.97, 0.99))
        if "bobot" in self.on:
            self.reweigh(m, end - 2)
            m = copy.copy(m)
            m.x = m.x * self.scale
        super().learn(m, end, steps, **kw)
        self.count += 1

    def reweigh(self, m, end, ahead=42, window=2190):
        """Fitur yang hubungannya dengan gerak 7 hari berikutnya bertahan di dua paruh tahun terakhir
        tumbuh, sisanya meluruh. Rata-rata bobot selalu 1 dan perubahannya dibatasi."""
        o = np.log(m.px[:end, :, 0])
        b = end - ahead - 1
        a = max(0, b - window)
        if b - a < 500:
            return
        y = (o[a + 1 + ahead:b + 1 + ahead] - o[a + 1:b + 1]) / np.maximum(m.atr[a:b], 0.002)
        half, link = (b - a) // 2, []
        for s in (slice(0, half), slice(half, None)):
            k = m.seen[a:b][s] & np.isfinite(y[s])
            x, v = m.x[a:b][s][k], np.clip(y[s][k], -40, 40)
            if len(v) < 500:
                return
            x, v = x - x.mean(0), v - v.mean()
            link.append((x * v[:, None]).mean(0) / np.maximum(x.std(0) * v.std(), 1e-9))
        use = np.where(link[0] * link[1] > 0, np.minimum(abs(link[0]), abs(link[1])), 0)
        if use.sum() <= 0:
            return
        goal = np.clip(use / use.mean(), 0.5, 1.5)
        w = self.scale + np.clip(0.1 * (goal - self.scale), -0.05, 0.05)
        self.scale = (w / w.mean()).astype(np.float32)

    def returns(self, m, lo, hi):
        """Dengan "stop", nilai memegang berarti nilai posisi yang baru dibeli: bila stop kena sebelum agen
        sendiri ingin menjual, akibatnya adalah rugi sampai stop lalu berada di luar pasar."""
        out = super().returns(m, lo, hi)
        if "stop" not in self.on:
            return out
        if lo:
            raise ValueError("stop membutuhkan seluruh riwayat")
        q = self.net.forward(m.x[:hi].reshape(-1, m.x.shape[-1])[None])[2].reshape(out.shape)
        vol = np.maximum(np.nan_to_num(m.atr[:hi], nan=0.02), 0.002)
        _, sell = self.costs(vol)
        t = np.arange(hi)[:, None]
        leave = np.where(q[..., 1] - q[..., 0] < -sell, t, hi)
        leave = np.minimum.accumulate(leave[:, ::-1], 1)[:, ::-1]
        leave = np.concatenate([leave[:, 1:], np.full_like(leave[:, :1], hi)], 1)  # keputusan jual berikutnya
        gain = np.clip(m.gain[:hi] / vol, -8, 8) * self.SCALE
        run = np.zeros((hi + 1, gain.shape[1]))
        for i in range(hi - 1, -1, -1):
            run[i] = gain[i] + self.gamma * run[i + 1]
        s, part = self.stops[0][:hi], self.stops[1][:hi]
        gap = np.cumsum(~m.ok[:hi], 0)
        k = np.arange(gain.shape[1])
        at = np.clip(s, 0, hi - 1)
        # s < hi: stop yang baru kena setelah batas data belum boleh diketahui.
        hit = (s >= 0) & (s < hi) & m.ok[:hi] & (gap[at, k] == gap)
        fade = self.gamma ** (at - t)
        last = np.clip(part / vol[at, k], -8, 8) * self.SCALE - sell[at, k]
        value = run[:-1] - fade * run[at, k] + fade * (last + out[:, at, k, 0])
        out[..., 1] = np.where(hit & (at < leave), value, out[..., 1])
        return out


def chances(m, seed, make=FC.Forecaster):
    """Perkiraan peluang yang benar-benar diucapkan sebelum kejadiannya: [waktu, koin, jangka waktu, 3]; NaN sebelum ada."""
    begin = A.MIN_CANDLES + 1260  # tujuh bulan pertama hanya untuk belajar
    f = make("240", m.pairs, m.time[0], m.time[0] + begin * A.STEP, seed=seed)
    f.keep = 10**9
    y = FC.outcomes(m, f.horizons)
    f.learn(m, y, begin, f.FIRST)
    while f.due(m):
        f.advance(m, y)
    out = np.full((*m.ok.shape, len(f.horizons), 3), np.nan, np.float32)
    out[begin:begin + len(f.said)] = f.said
    return out, y


def foresee(m, seed):
    """Perkiraan sebagai fitur: arah untuk 4 jam, 1 hari, dan 7 hari, serta peluang bergerak dalam 1 hari."""
    p, _ = chances(m, seed)
    x = np.stack([(p[:, :, i, FC.GAIN] - p[:, :, i, FC.LOSS]) * 5 for i in range(3)] + [(0.5 - p[:, :, 1, FC.FLAT]) * 4], -1)
    m.x = np.concatenate([m.x, np.clip(np.nan_to_num(x), -4, 4)], -1).astype(np.float32)


def walk(on, seed, m, first, tail=False):
    """Jalur yang sama dengan agen di server: putuskan, catat, baru belajar. tail: putuskan juga untuk minggu
    terakhir yang belum lengkap, tanpa mempelajarinya."""
    a = Agent(on, m.x.shape[-1], seed=seed * 101)
    a.prepare(m)
    t = int((first - m.time[0]) // A.STEP)
    A.pretrain(a, m, t)
    edge, votes = (np.full(m.ok.shape, np.nan, np.float32) for _ in range(2))
    buy, _ = a.costs(np.nan_to_num(m.atr, nan=1))
    while t + A.LEARN_EVERY <= len(m.time) or (tail and t < len(m.time)):
        b = t + A.LEARN_EVERY
        e = a.edge(m.x[t:b])
        edge[t:b], votes[t:b] = e.mean(0), (e > buy[t:b]).mean(0)
        if b <= len(m.time):
            a.learn(m, b, A.LEARN_STEPS)
        t = b
    return edge, votes


def sure(m, edge, votes, least=0.8):
    """Hanya membeli bila sebagian besar jaringan setuju; menjual seperti biasa."""
    base = A.edge_policy(m, edge)
    return lambda t, held: base(t, held) & (held | (votes[t] >= least))


class Wary:
    """Memori kegagalan. Rugi dicatat menurut keadaan pasar saat membeli. Di keadaan serupa syarat belinya naik,
    koin yang baru rugi dijeda 7 hari, dan rugi beruntun memperketat semua koin. Semuanya luruh sendiri."""

    HALF, REST, STREAK = 1080, 42, 4

    def __init__(self, m, edge):
        self.m, self.base, self.edge = m, A.edge_policy(m, edge), edge
        self.buy, _ = A.Agent.costs(A.Agent, np.nan_to_num(m.atr, nan=1))
        x = m.x
        name = A.NAMES.index
        self.kind = (x[..., name("vol_ratio")] > 0) * 4 + (x[..., name("dist1200")] > 0) * 2 + (x[..., name("mom42")] > 0)
        k = len(m.pairs)
        self.sum, self.n = np.zeros(8), np.zeros(8)
        self.held, self.want = np.zeros(k, bool), np.zeros(k, bool)
        self.entry, self.level, self.why = np.ones(k), np.zeros(k), np.zeros(k, int)
        self.rest, self.losses, self.last = np.full(k, -1), 0, -10**9

    def close(self, t, j):
        o, _, low, _ = self.m.px[t, j]
        out = min(self.level[j], o) if self.want[j] and low <= self.level[j] else o  # dijual di pembukaan atau kena stop
        r = np.log(out / self.entry[j]) - A.BUY_COST - A.SELL_COST
        risk = -np.log(self.level[j] / self.entry[j])
        self.sum[self.why[j]] += np.clip(r / risk, -2, 2)
        self.n[self.why[j]] += 1
        if r < 0:
            self.rest[j], self.losses, self.last = t + self.REST, self.losses + 1, t
        else:
            self.losses = 0

    def need(self, t):
        """Pengali syarat beli per koin, 1 sampai 6."""
        bad = np.clip(-self.sum / (self.n + 3), 0, 1)
        tight = 1.5 if self.losses >= self.STREAK and t - self.last < 180 else 1.0
        return (1 + 3 * bad[self.kind[t]]) * tight

    def __call__(self, t, held):
        fade = 0.5 ** (1 / self.HALF)
        self.sum, self.n = self.sum * fade, self.n * fade
        for j in np.nonzero(held & ~self.held)[0]:
            self.entry[j] = self.m.px[t, j, 0]
            self.level[j] = self.entry[j] * (1 - A.STOP_ATR * self.m.atr[t - 1, j])
            self.why[j] = self.kind[t - 1, j]
        for j in np.nonzero(~held & self.held)[0]:
            self.close(t, j)
        self.held = held.copy()
        self.want = self.base(t, held) & (held | ((t >= self.rest) & (self.edge[t] > self.buy[t] * self.need(t))))
        return self.want


def wallet(m, lo, hi, want, capital, least=50000.0, cap=None, streak=0, deep=0.0, pause=42):
    """Satu dompet seperti bot: jumlah koin menurut saldo, nilai beli minimal, batas rugi harian 5%.

    cap: rugi terbesar per pembelian sebagai bagian saldo; None = aturan bot sekarang.
    streak, deep, pause: MAX_LOSS_STREAK, MAX_DRAWDOWN_PERCENT / 100, dan LOSS_PAUSE_HOURS dalam candle.
    Urutan beli menurut daftar koin; bot memakai peringkat peluang, yang hasilnya setara (README)."""
    k = len(m.pairs)
    cash, qty, stop, paid = capital, np.zeros(k), np.zeros(k), np.zeros(k)
    mark, curve, trades, cost = np.zeros(k), [], [], 0.0
    day, lost, base = None, 0.0, capital
    losses, total, peak, rest = 0, 0.0, 0.0, -1
    for t in range(lo, hi - 1):
        o, _, low, close = m.px[t + 1].T
        live = np.isfinite(o)
        now = int((m.time[t + 1] + 7 * 3600) // 86400)
        if now != day:
            day, lost, base = now, 0.0, cash + qty @ mark
        w = want(t, qty > 0)

        def sell(j, price):
            nonlocal cash, cost, lost, losses, total, peak, rest
            got = qty[j] * price * (1 - A.SELL_COST)
            cost += qty[j] * price * A.SELL_COST
            cash += got
            trades.append(got / paid[j] - 1)
            lost += paid[j] - got
            qty[j] = 0
            if t >= rest:
                total += got - paid[j]
                peak, losses = max(peak, total), losses + 1 if got < paid[j] else 0
                if (streak and losses >= streak) or (deep and peak - total >= deep * base):
                    losses, total, peak, rest = 0, 0.0, 0.0, t + pause

        sold = live & (qty > 0) & (~w | (o <= stop))
        for j in np.nonzero(sold)[0]:
            sell(j, o[j])
        for j in np.nonzero(live & (qty == 0) & ~sold & w & (m.atr[t] > 0))[0]:
            worth = cash + qty @ np.where(live, o, mark)
            slots = min(10, int(worth / least))
            if slots == 0 or t < rest or (qty > 0).sum() >= slots or lost >= 0.05 * base:
                break
            if o[j] > m.px[t, j, 3] * (1 + 0.5 * m.atr[t, j]):
                continue  # harga sudah lari dari candle sinyal
            dist = A.STOP_ATR * m.atr[t, j] * m.px[t, j, 3] / o[j]
            share = worth / slots
            size = share * min(1, 0.04 / dist)
            if size < least <= share and dist <= 0.15:
                size = least
            if cap is not None and size * dist > cap * worth:
                size = cap * worth / dist
            size = min(size, cash)
            if dist >= 0.5 or size < least:
                continue
            qty[j], paid[j], stop[j] = size / o[j] * (1 - A.BUY_COST), size, o[j] * (1 - dist)
            cash -= size
            cost += size * A.BUY_COST
        for j in np.nonzero(live & (qty > 0) & (low <= stop))[0]:
            sell(j, min(stop[j], o[j]))
        mark = np.where(live, close, mark)
        curve.append((cash + qty @ mark * (1 - A.SELL_COST)) / capital)
    return np.array(curve), np.array(trades), cost / capital


def metrics(curve, trades, cost):
    c = np.concatenate([[1.0], curve])
    day = np.diff(np.log(c[::6]))
    down = np.sqrt((np.minimum(day, 0) ** 2).mean())
    won, gone = trades[trades > 0], trades[trades <= 0]
    s = A.stats(curve, len(trades))
    return {**s, "sortino": round(float(day.mean() / down * np.sqrt(365)), 2) if down > 0 else 0.0,
            "menang": round(len(won) / max(len(trades), 1) * 100, 1),
            "profit_factor": round(float(won.sum() / max(-gone.sum(), 1e-9)), 2) if len(trades) else 0.0,
            "per_trade": round(float(trades.mean()) * 100, 2) if len(trades) else 0.0,
            "biaya": round(cost * 100, 1), "pemulihan": round(s["hasil"] / max(s["drawdown"], 0.01), 2)}


def score(m, make, since=SINCE, until=UNTIL, periods=None):
    """make() membuat kebijakan baru, karena memori kegagalan harus mulai kosong di setiap simulasi."""
    at = lambda s: min(int((when(s) - m.time[0]) // A.STEP), len(m.time))
    lo, out = at(since), {}
    curve, _ = A.simulate(m, lo, at(until), make())
    curve = np.concatenate([[1.0], curve])
    for name, (a, b) in (periods or PERIODS).items():
        c = curve[at(a) - lo:at(b) - lo]
        out[name] = A.stats(c[1:] / c[0])
        for label, capital, cap in (("100rb", 101252.0, None), ("100rb rugi maks 5%", 101252.0, 0.05), ("1jt", 1e6, None)):
            out[f"{name} dompet {label}"] = metrics(*wallet(m, at(a), at(b), make(), capital, cap=cap))
    return out


def market(data, until=UNTIL):
    coins = {p: c[c[:, 0] < when(until)] for p, c in A.load(data, PAIRS).items()}
    if len(coins) < len(PAIRS):
        raise SystemExit("candle belum lengkap; jalankan dulu: make data")
    return A.Market(coins)


def run(idea, seed, folder, data="../data", forward=False):
    """Kebijakan memakai hasil belajar e0, jadi dinilai sekalian tanpa melatih ulang."""
    since, until, periods = SINCE, UNTIL, PERIODS
    if forward:  # belajar awal seperti agen di server; 2023-2026 hanya dilewati, tidak dinilai
        now = time.strftime("%Y-%m-%dT%H:%M:%S", time.gmtime())
        since, until, periods = "2023-01-01", now, {"mulai 2027": (FORWARD, now)}
    m = market(data, until)
    if forward and m.time[-1] < when(FORWARD) + 14 * 86400:
        raise SystemExit("data 2027 belum sampai dua minggu; jalankan make data nanti")
    on = [] if idea == "e0" else idea.split("+")
    if set(on) - {*LEARNING, *world.SOURCES, *world.FAKES, "ramal"}:
        raise SystemExit(f"ide tidak dikenal: {idea}")
    if "ramal" in on:
        foresee(m, seed)
    world.add(m, data, [n for n in on if n in world.SOURCES + world.FAKES])
    edge, votes = walk(on, seed, m, when(since), tail=forward)
    judged = lambda make: score(m, make, since, until, periods)
    out = {idea: judged(lambda: A.edge_policy(m, edge))}
    if idea == "e0":
        out["yakin"] = judged(lambda: sure(m, edge, votes))
        out["jera"] = judged(lambda: Wary(m, edge))
        if seed == 0:
            out["tren"] = judged(lambda: A.trend_policy(m))
    os.makedirs(folder, exist_ok=True)
    with open(os.path.join(folder, f"{idea}-{seed}.json"), "w") as f:
        json.dump(out, f)


def judge(mine, base):
    """mine, base: daftar hasil per ulangan, berpasangan."""
    avg = lambda rows, p, k: float(np.mean([r[p][k] for r in rows]))
    new, old = "2023-2024", "2021-2022"
    win = sum(a[new]["sharpe"] > b[new]["sharpe"] for a, b in zip(mine, base))
    ok = (avg(mine, new, "sharpe") - avg(base, new, "sharpe") >= 0.10 and avg(mine, new, "drawdown") <= avg(base, new, "drawdown")
          and win >= 5 and avg(mine, old, "sharpe") >= avg(base, old, "sharpe") and avg(mine, old, "drawdown") <= avg(base, old, "drawdown"))
    return ok, win


def confirm(folder):
    """Ujian kedua untuk ide yang lolos, ditetapkan sebelum dijalankan karena 14 ide sudah dicoba dan satu bisa lolos
    karena kebetulan: harus lolos lagi syarat yang sama pada 6 bilangan acak baru (6-11), dan di rata-rata kedua
    periode Sharpe-nya di atas ketiga VIX palsu (bilangan acak 0-3)."""
    def rows(idea, seeds):
        out = []
        for s in seeds:
            with open(os.path.join(folder, f"{idea}-{s}.json")) as f:
                out.append(json.load(f)[idea])
        return out

    avg = lambda idea, seeds: [round(float(np.mean([r[p]["sharpe"] for r in rows(idea, seeds)])), 2) for p in PERIODS]
    ok, win = judge(rows("vix", range(6, 12)), rows("e0", range(6, 12)))
    print("bilangan acak baru: e0", avg("e0", range(6, 12)), "vix", avg("vix", range(6, 12)), f"menang {win}/6", "LOLOS" if ok else "tidak lolos")
    real = avg("vix", range(4))
    fakes = {f: avg(f, range(4)) for f in world.FAKES}
    print("vix asli", real, "palsu", fakes, "LOLOS" if all(sum(real) > sum(v) for v in fakes.values()) else "tidak lolos")


def report(folder):
    rows = {}
    for f in sorted(os.listdir(folder)):
        if f.endswith(".json"):
            with open(os.path.join(folder, f)) as h:
                for idea, r in json.load(h).items():
                    rows.setdefault(idea, {})[int(f[:-5].rsplit("-", 1)[1])] = r
    base = rows["e0"]
    for p in next(iter(base.values())):
        keys = list(base[min(base)][p])
        print(f"\n{p}\n{'':14}" + "".join(f"{k:>14}" for k in keys))
        for idea, r in rows.items():
            print(f"{idea:14}" + "".join(f"{np.mean([x[p][k] for x in r.values()]):14.2f}" for k in keys))
    if set(PERIODS) - set(base[min(base)]):
        return  # uji berjalan dibaca apa adanya; syaratnya berlaku untuk dua periode lama
    print()
    for idea, r in rows.items():
        if idea not in ("e0", "tren"):
            seeds = sorted(set(r) & set(base))
            ok, win = judge([r[s] for s in seeds], [base[s] for s in seeds])
            print(f"{idea:14} menang {win}/{len(seeds)}  {'LOLOS' if ok and len(seeds) >= 6 else 'tidak lolos'}")


if __name__ == "__main__":
    if sys.argv[1] in ("run", "maju"):
        run(sys.argv[2], int(sys.argv[3]), sys.argv[4], forward=sys.argv[1] == "maju")
    elif sys.argv[1] == "confirm":
        confirm(sys.argv[2])
    else:
        report(sys.argv[2])
