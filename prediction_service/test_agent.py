"""Jalankan: python -m unittest"""

import json
import os
import tempfile
import unittest

import numpy as np

import agent as A
import app
from learner import Learner


def candles(n, seed=0, drift=0.0, vol=0.01):
    r = np.random.default_rng(seed)
    close = 1e6 * np.exp(np.cumsum(r.normal(drift, vol, n)))
    open_ = np.concatenate([[1e6], close[:-1]])
    high, low = np.maximum(open_, close) * 1.003, np.minimum(open_, close) * 0.997
    return np.stack([np.arange(n) * float(A.STEP), open_, high, low, close, r.uniform(1, 5, n)], axis=1)


def write(folder, coins):
    os.makedirs(os.path.join(folder, "candles"), exist_ok=True)
    for name, c in coins.items():
        with open(os.path.join(folder, "candles", name + "_240.csv"), "w") as f:
            f.write("since,0\n" + "".join(f"{int(r[0])}," + ",".join(repr(float(v)) for v in r[1:]) + "\n" for r in c))


def same_shape(test, real, name):
    """Jawaban asli harus berbentuk sama dengan contoh yang diuji di sisi bot. Daftar kosong dan null dilewati."""
    with open(os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "docs", "kontrak-agen", name + ".json")) as f:
        example = json.load(f)

    def check(a, b, at):
        if a is None or b is None:
            return
        number = lambda v: isinstance(v, (int, float)) and not isinstance(v, bool)
        test.assertTrue(type(a) is type(b) or (number(a) and number(b)), f"{at}: {a!r} dan contoh {b!r}")
        if isinstance(a, dict):
            test.assertEqual(sorted(a), sorted(b), at)
            for k in a:
                check(a[k], b[k], f"{at}.{k}")
        elif isinstance(a, list):
            for v in a[:3]:
                check(v, b[0], at + "[]")

    check(real, example, name)


class Data(unittest.TestCase):
    def test_no_lookahead(self):
        c = candles(2000)
        d = c.copy()
        d[1900:, 1:5] *= 3
        np.testing.assert_array_equal(A.observe(c)[:1900], A.observe(d)[:1900])

    def test_live_window_matches_history(self):
        c = candles(5000)
        full, part = A.observe(c)[-1], A.observe(c[-A.MIN_CANDLES:])[-1]
        self.assertTrue(np.isfinite(part).all())
        np.testing.assert_allclose(full, part, atol=2e-2)

    def test_gap_is_not_learned(self):
        c = candles(2000)
        m = A.Market({"a_idr": np.delete(c, 1500, axis=0)})
        self.assertEqual(m.ok[1495:1503, 0].tolist(), [True, True, True, False, False, False, True, True])
        self.assertFalse(m.ok[-2:].any())

    def test_learning_never_sees_the_future(self):
        # Mengubah candle mulai dari end tidak boleh mengubah hasil belajar sama sekali.
        c = candles(2200)
        d = c.copy()
        d[2000:, 1:5] *= 5
        out = []
        for z in (c, d):
            a = A.Agent(2)
            a.learn(A.Market({"a_idr": z}), 2000, 3)
            out.append(a.net.w)
        for x, y in zip(*out):
            np.testing.assert_array_equal(x, y)


class Learning(unittest.TestCase):
    def test_gradient(self):
        r = np.random.default_rng(0)
        n = A.Net(2, 4, 6)
        # Bias acak: bias nol persis di titik patah ReLU, yang turunannya tidak terdefinisi.
        n.w = [w.astype(np.float64) + (r.normal(0, 0.1, w.shape) if i % 2 else 0) for i, w in enumerate(n.w)]
        x, y = r.normal(size=(2, 9, 4)), r.normal(size=(2, 9, 2)) * 0.1
        def loss():
            d = np.abs(n.forward(x)[2] - y)
            return float(np.where(d <= 1, 0.5 * d**2, d - 0.5).sum() / 9)  # Huber

        for w, g in zip(n.w, n.grads(x, y)):
            i = np.unravel_index(np.abs(g).argmax(), g.shape)
            old = w[i]
            w[i] = old + 1e-5
            up = loss()
            w[i] = old - 1e-5
            down = loss()
            w[i] = old
            self.assertAlmostEqual((up - down) / 2e-5, g[i], places=8)

    def test_learns_to_hold_rising_and_avoid_falling(self):
        # Pasar yang berganti antara naik dan turun; agen harus menemukan sendiri polanya.
        r = np.random.default_rng(1)
        drift = np.repeat(np.tile([0.004, -0.004], 20), 200)
        c = candles(8000, vol=0.0)
        close = 1e6 * np.exp(np.cumsum(drift + r.normal(0, 0.006, 8000)))
        c[:, 4], c[:, 1] = close, np.concatenate([[1e6], close[:-1]])
        c[:, 2], c[:, 3] = np.maximum(c[:, 1], close) * 1.002, np.minimum(c[:, 1], close) * 0.998
        m = A.Market({"a_idr": c})
        a = A.Agent(3, lr=1e-3)
        A.pretrain(a, m, 6000, rounds=6)
        edge = np.full(m.ok.shape, np.nan, np.float32)
        edge[6000:8000] = a.edge(m.x[6000:8000]).mean(0)
        got = A.stats(*A.simulate(m, 6000, 8000, A.edge_policy(m, edge)))["hasil"]
        hold = A.stats(*A.simulate(m, 6000, 8000, lambda t, h: np.ones(1, bool)))["hasil"]
        self.assertGreater(got, max(hold, 0) + 50)

    def test_costs_stop_and_accounting(self):
        c = candles(1400, vol=0.0)
        c[:, 1:5] = 100.0
        c[:, 2], c[:, 3] = 101, 99
        m = A.Market({"a_idr": c})
        curve, n = A.simulate(m, 1300, 1310, lambda t, h: np.array([t < 1305]))
        size = 0.04 / (5 * m.atr[1300, 0])
        self.assertEqual(n, 1)
        self.assertAlmostEqual(curve[-1], 1 - size * (1 - (1 - A.BUY_COST) * (1 - A.SELL_COST)), places=9)
        c[1303, 1:5] = [100, 100, 50, 60]  # jatuh menembus stop dalam satu candle
        curve, _ = A.simulate(A.Market({"a_idr": c}), 1300, 1304, lambda t, h: np.array([t == 1300 or h[0]]))
        self.assertAlmostEqual(curve[-1], 1 - 0.04, delta=0.005)


class Service(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.dir = tmp.name
        self.coins = {f"{k}_idr": candles(1800, i) for i, k in enumerate("ab")}
        self.path = os.path.join(self.dir, "agent.npz")
        first = 1500 * A.STEP
        A.Brain(A.Agent(2), sorted(self.coins), 0, first).save(self.path)

    def feed(self, n):
        write(self.dir, {k: c[:n] for k, c in self.coins.items()})

    def test_learns_from_new_candles_and_survives_restart(self):
        self.feed(1530)
        s = Learner(self.path, self.dir)
        s.refresh()
        self.assertEqual((s.brain.lessons, s.error), (0, ""))
        self.feed(1600)
        s.refresh()
        self.assertEqual((s.brain.lessons, len(s.brain.edge)), (2, 84))
        before = s.decide(self.coins["a_idr"][:1600])
        again = Learner(self.path, self.dir)
        self.assertEqual(again.decide(self.coins["a_idr"][:1600])["edge"], before["edge"])
        # Belajar bertahap sama persis dengan belajar sekaligus.
        self.feed(1800)
        s.refresh()
        again.refresh()
        self.assertEqual(s.brain.lessons, 7)
        np.testing.assert_array_equal(s.brain.edge, again.brain.edge)

    def test_bad_data_keeps_old_brain(self):
        self.feed(1600)
        s = Learner(self.path, self.dir)
        old = s.brain
        write(self.dir, {"a_idr": self.coins["a_idr"][100:1600], "b_idr": self.coins["b_idr"][100:1600]})
        s.refresh()
        self.assertIn("terpotong", s.error)
        self.assertIs(s.brain, old)
        self.assertFalse(s.approved())
        self.assertIn("edge", s.decide(self.coins["a_idr"]))

    def test_http(self):
        self.feed(1600)
        s = Learner(self.path, self.dir)
        s.refresh()
        c = app.create_app(self.dir, s).test_client()
        r = c.post("/v1/decide", json={"candles": self.coins["a_idr"][:1600].tolist()})
        self.assertEqual(r.status_code, 200, r.json)
        self.assertEqual((len(r.json["factors"]), r.json["approved"], r.json["candle_time"]), (3, False, 1599 * A.STEP))
        self.assertEqual(r.json["enter"], r.json["edge"] > r.json["buy_above"])
        same_shape(self, r.json, "decide")
        self.assertEqual(c.post("/v1/decide", json={}).status_code, 400)
        self.assertEqual(c.post("/v1/predict", json={}).status_code, 404)
        st = c.get("/v1/agent").json
        same_shape(self, st, "agent")
        # Riwayat uji terlalu pendek untuk rapor, jadi bentuknya diperiksa dengan angka buatan.
        score = {"agen": A.stats(np.array([1.0, 1.1, 1.05]), 2), "tren": A.stats(np.array([1.0, 1.1, 1.05]), 2)}
        s.report = {**s.report, "tahun": {"2025": score}, "dua_tahun": score}
        full = c.get("/v1/agent").json
        same_shape(self, full, "agent")
        self.assertTrue(full["years"] and full["recent"] and full["curve"])
        self.assertEqual((st["lessons"], st["approved"], st["error"]), (2, False, ""))
        self.assertEqual(c.get("/health").json["agent"], True)


if __name__ == "__main__":
    unittest.main()
