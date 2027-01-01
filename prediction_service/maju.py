"""Uji berjalan: menilai kandidat penguatan agen hanya pada candle mulai 2027, yang belum ada saat kandidatnya dipilih.

Dijalankan server setiap hari; isinya dikerjakan seminggu sekali, dan dicoba lagi besoknya bila gagal. Hasil belajar
disimpan, jadi tiap minggu hanya ada satu pelajaran baru per jaringan. Hasilnya ditulis ke data/maju/terkini.json dan
dikirim bot ke Telegram. Tidak ada kandidat yang dipasang otomatis.

  python maju.py ../data             # bila sudah waktunya
  python maju.py ../data sekarang    # kapan saja
  python maju.py ../data siapkan     # hanya pelatihan awal, sekitar satu jam di komputer biasa
"""

import copy
import json
import os
import sys
import time

import numpy as np

import agent as A
import lab as L
import world

SINCE, FORWARD = "2023-01-01", "2027-01-01"
WEEK, DAY = 7 * 86400, 86400
FIRST, ENOUGH = 2, 26  # minggu: laporan pertama, dan saat hasilnya mulai boleh disimpulkan
IDEAS, SEEDS = {"e0": [], "vix": ["vix"], "tetangga": ["tetangga"]}, 3
NAMES = {"tren": "Strategi tren (dipakai bot)", "e0": "Agen sekarang", "vix": "Agen + VIX", "tetangga": "Agen + Bitcoin dan koin lain",
         "yakin": "Agen + wajib 80% setuju", "jera": "Agen + memori kegagalan"}


class Agent(L.Agent):
    """Sama dengan lab.Agent, tetapi jaringannya dihitung satu per satu agar muat di memori server."""

    def returns(self, m, lo, hi):
        out, one = [], copy.copy(self)
        one.members = 1
        for i in range(self.members):
            one.net = copy.copy(self.net)
            one.net.w, one.target = [w[i:i + 1] for w in self.net.w], [w[i:i + 1] for w in self.target]
            out.append(super(Agent, one).returns(m, lo, hi))
        return np.concatenate(out)


class Runner:
    """Satu kandidat dengan satu bilangan acak. Hasil akhirnya sama dengan lab.walk yang dijalankan sekaligus."""

    def __init__(self, path, m, seed, first):
        self.path, self.m = path, m
        self.agent = Agent(inputs=m.x.shape[-1], seed=seed * 101)
        self.next = self.first = int((first - m.time[0]) // A.STEP)
        self.edge = self.votes = np.zeros((0, len(m.pairs)), np.float32)
        self.agent.prepare(m)
        if os.path.exists(path):
            self.load()
        else:
            A.pretrain(self.agent, m, self.next)

    def state(self):
        a = self.agent
        return {f"{k}{i}": w for k, ws in (("w", a.net.w), ("m", a.net.m), ("v", a.net.v), ("g", a.target)) for i, w in enumerate(ws)}

    def load(self):
        with np.load(self.path, allow_pickle=False) as z:
            info = json.loads(str(z["info"]))
            if info["pairs"] != self.m.pairs or info["start"] != int(self.m.time[0]) or info["first"] != self.first:
                raise ValueError("riwayat candle berbeda dari saat uji dimulai")
            for k, w in self.state().items():
                if w.shape != z[k].shape:
                    raise ValueError("fitur berbeda dari saat uji dimulai")
                w[:] = z[k]
            self.agent.net.t, self.agent.count, self.next = info["t"], info["count"], info["next"]
            self.agent.rng.bit_generator.state = info["rng"]
            self.edge, self.votes = z["edge"], z["votes"]

    def save(self):
        a = self.agent
        info = {"pairs": self.m.pairs, "start": int(self.m.time[0]), "first": self.first, "next": self.next, "t": a.net.t, "count": a.count,
                "rng": a.rng.bit_generator.state}
        with open(self.path + ".tmp", "wb") as f:
            np.savez(f, info=np.array(json.dumps(info)), edge=self.edge, votes=self.votes, **self.state())
            f.flush()
            os.fsync(f.fileno())
        os.replace(self.path + ".tmp", self.path)
        A.sync_dir(self.path)

    def decide(self, lo, hi):
        buy, _ = self.agent.costs(np.nan_to_num(self.m.atr[lo:hi], nan=1))
        e = self.agent.edge(self.m.x[lo:hi])
        return e.mean(0), (e > buy).mean(0).astype(np.float32)

    def catch_up(self):
        """Memutuskan dulu, mencatat, baru belajar, untuk setiap minggu yang sudah lengkap."""
        done = 0
        while self.next + A.LEARN_EVERY <= len(self.m.time):
            b = self.next + A.LEARN_EVERY
            edge, votes = self.decide(self.next, b)
            self.edge, self.votes = np.concatenate([self.edge, edge]), np.concatenate([self.votes, votes])
            self.agent.learn(self.m, b, A.LEARN_STEPS)
            if not all(np.isfinite(w).all() for w in self.agent.net.w):
                raise ValueError("hasil belajar tidak wajar")
            self.next, done = b, done + 1
            if done % 20 == 0:
                self.save()
        if done or not os.path.exists(self.path):
            self.save()

    def record(self):
        """Catatan keputusan selebar pasar, termasuk minggu terakhir yang belum dipelajari."""
        out = []
        last = self.decide(self.next, len(self.m.time)) if self.next < len(self.m.time) else (self.edge[:0], self.votes[:0])
        for kept, new in zip((self.edge, self.votes), last):
            x = np.full(self.m.ok.shape, np.nan, np.float32)
            x[self.first:] = np.concatenate([kept, new])
            out.append(x)
        return out


def verdict(rows, weeks):
    """Ditetapkan 1 Januari 2027, sebelum ada hasil. rows: {kandidat: [hasil per ulangan]}."""
    if weeks < ENOUGH:
        return "Masih terlalu dini untuk menyimpulkan. Kesimpulan pertama sekitar Juli 2027."
    avg = lambda n, k: float(np.mean([r[k] for r in rows[n]]))
    good = [NAMES[n] for n in rows if n not in ("e0", "tren") and avg(n, "sharpe") >= avg("e0", "sharpe") + 0.10
            and avg(n, "drawdown") <= avg("e0", "drawdown") and avg(n, "sharpe") >= avg("tren", "sharpe") and avg(n, "hasil") > 0
            and all(a["sharpe"] > b["sharpe"] for a, b in zip(rows[n], rows["e0"]))]
    if good:
        return f"Memenuhi syarat untuk ditinjau: {', '.join(good)}. Tidak dipasang otomatis."
    return "Belum ada kandidat yang mengungguli agen sekarang dan strategi tren."


def fresh(data, now):
    """Data yang basi tidak boleh ikut dipelajari, karena hasil belajarnya disimpan."""
    for i in range(3):
        try:
            world.download(data, now, ("vix",))
            break
        except Exception as e:
            if i == 2:
                raise ValueError(f"VIX gagal diunduh: {type(e).__name__}") from e
            time.sleep(60)
    if world.series(data, "vix")[0][-1] < now - 8 * DAY:
        raise ValueError("data VIX sudah basi")
    m = L.market(data, time.strftime("%Y-%m-%dT%H:%M:%S", time.gmtime(now)))
    last = [m.time[np.nonzero(np.isfinite(m.px[:, j, 3]))[0][-1]] for j in range(len(m.pairs))]
    if min(last) < now - DAY:
        raise ValueError("candle koin sudah basi")
    return m


def evaluate(data, now, m, score=True):
    folder = os.path.join(data, "maju", "otak")
    os.makedirs(folder, exist_ok=True)
    period = {"maju": (FORWARD, time.strftime("%Y-%m-%dT%H:%M:%S", time.gmtime(now)))}
    rows = {n: [] for n in NAMES}
    for idea, extra in IDEAS.items():
        mine = world.add(copy.copy(m), data, extra)
        for seed in range(SEEDS):
            r = Runner(os.path.join(folder, f"{idea}-{seed}.npz"), mine, seed, L.when(SINCE))
            r.catch_up()
            print(f"{idea} {seed}: dipelajari sampai {np.datetime64(int(mine.time[r.next - 1]), 's')}", flush=True)
            if not score:
                continue
            edge, votes = r.record()
            judged = lambda make: L.curve_score(m, make, SINCE, *period["maju"])
            rows[idea].append(judged(A.edge_policy(mine, edge)))
            if idea == "e0":
                rows["yakin"].append(judged(L.sure(mine, edge, votes)))
                rows["jera"].append(judged(L.Wary(mine, edge)))
                if seed == 0:
                    rows["tren"].append(judged(A.trend_policy(m)))
    return rows


def write(path, v):
    with open(path + ".tmp", "w") as f:
        json.dump(v, f)
        f.flush()
        os.fsync(f.fileno())
    os.replace(path + ".tmp", path)


def main(data, how="", now=None):
    now, folder = now or time.time(), os.path.join(data, "maju")
    os.makedirs(folder, exist_ok=True)
    weeks, log = int((now - L.when(FORWARD)) // WEEK), os.path.join(folder, "riwayat.jsonl")
    past = []
    if os.path.exists(log):
        with open(log) as f:
            past = [json.loads(x) for x in f if x.endswith("\n")]
    if how == "siapkan":
        evaluate(data, now, fresh(data, now), score=False)
        return
    if how != "sekarang" and (weeks < FIRST or (past and past[-1]["minggu"] >= weeks)):
        print("belum waktunya")
        return
    if weeks < 1:
        sys.exit("data 2027 belum sampai satu minggu")
    out = {"waktu": int(now), "minggu": weeks, "galat": "", "calon": [], "kesimpulan": ""}
    try:
        m = fresh(data, now)
        rows = evaluate(data, now, m)
        out["sampai"] = int(m.time[-1]) + A.STEP
        for n, r in rows.items():
            out["calon"].append({"nama": NAMES[n], **{k: round(float(np.mean([x[k] for x in r])), 2) for k in ("hasil", "drawdown", "sharpe")}})
        out["kesimpulan"] = verdict(rows, weeks)
    except Exception as e:
        out["galat"] = str(e)[:200] or type(e).__name__
    write(os.path.join(folder, "terkini.json"), out)
    if out["galat"]:
        sys.exit(f"uji berjalan gagal: {out['galat']}")
    if how != "sekarang":
        with open(log, "a") as f:
            f.write(json.dumps(out) + "\n")
    for c in out["calon"]:
        print(f"{c['nama']:32} hasil {c['hasil']:+.2f}%  penurunan {c['drawdown']:.2f}%  sharpe {c['sharpe']:.2f}")
    print(out["kesimpulan"])


if __name__ == "__main__":
    main(*(sys.argv[1:3] or ["../data"]))
