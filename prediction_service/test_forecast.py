"""Jalankan: python -m unittest"""

import os
import tempfile
import unittest

import numpy as np

import agent as A
import app
import forecast as FC
from oracle import Oracle, tail
from test_agent import candles, same_shape, write


class Model(unittest.TestCase):
    def test_outcomes(self):
        c = candles(1400, vol=0.0)
        c[:, 1:5] = 100
        c[1301:, 1] = 102  # pembukaan naik 2% mulai candle 1301
        y = FC.outcomes(A.Market({"a_idr": c}), [1, 6])
        # Keputusan di t masuk pada pembukaan t+1.
        self.assertEqual(y[1295:1302, 0, 0].tolist(), [1, 1, 1, 1, 2, 1, 1])
        self.assertEqual(y[1293:1301, 0, 1].tolist(), [1, 2, 2, 2, 2, 2, 2, 1])
        self.assertEqual(y[-2:, 0, 0].tolist(), [-1, -1])

    def test_gradient(self):
        r = np.random.default_rng(0)
        n = FC.Net(2, 2, 6)
        n.w = [w.astype(np.float64) + (r.normal(0, 0.1, w.shape) if i % 2 else 0) for i, w in enumerate(n.w)]
        x, y = r.normal(size=(2, 9, len(A.NAMES))), r.integers(-1, 3, (2, 9, 2))

        def loss():
            p = n.soft(n.forward(x)[2])
            k = y >= 0
            return float(-np.log(np.take_along_axis(p, np.maximum(y, 0)[..., None], -1)[..., 0][k]).sum() / 9)

        for w, g in zip(n.w, n.grads(x, y)):
            i = np.unravel_index(np.abs(g).argmax(), g.shape)
            old = w[i]
            w[i] = old + 1e-5
            up = loss()
            w[i] = old - 1e-5
            down = loss()
            w[i] = old
            self.assertAlmostEqual((up - down) / 2e-5, g[i], places=8)

    def test_never_sees_the_future(self):
        c = candles(2400)
        d = c.copy()
        d[2084:, 1:5] *= 5
        out = []
        for z in (c, d):
            m = A.Market({"a_idr": z})
            f = FC.Forecaster("240", m.pairs, 0, 2000 * A.STEP, members=2)
            y = FC.outcomes(m, f.horizons)
            f.learn(m, y, 2000, 5)
            f.advance(m, y)
            f.advance(m, y)
            out.append((f.said, f.trust, f.base, *f.net.w))
        for a, b in zip(*out):
            np.testing.assert_array_equal(a, b)

    def test_noise_is_not_trusted(self):
        # Pasar acak: perkiraan yang diucapkan harus kembali ke rata-rata kejadian.
        coins = {f"{k}_idr": candles(4200, i) for i, k in enumerate("abc")}
        m = A.Market(coins)
        f = FC.train("240", m, 2600 * A.STEP, log=lambda s: None)
        self.assertLess(f.trust[-1], 0.5)
        self.assertFalse(f.report(m)[-1]["proven"])
        p = f.predict(m.x[-1, 0])
        self.assertTrue(all(abs(r["gain"] + r["flat"] + r["loss"] - 1) < 0.003 for r in p))


class Service(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.dir = tmp.name
        self.coins = {f"{k}_idr": candles(1800, i) for i, k in enumerate("ab")}
        self.path = os.path.join(self.dir, "forecast240.npz")
        FC.Forecaster("240", sorted(self.coins), 0, 1500 * A.STEP, members=2).save(self.path)
        self.clock = 1601 * A.STEP

    def feed(self, n):
        write(self.dir, {k: c[:n] for k, c in self.coins.items()})

    def test_learns_and_answers(self):
        self.feed(1600)
        o = Oracle.find(self.dir, self.dir)
        o.now = lambda: self.clock
        o.refresh("240")
        self.assertEqual((o.models["240"].lessons, o.errors), (2, {}))
        # Belajar bertahap sama persis dengan belajar sekaligus.
        again = Oracle.find(self.dir, self.dir)
        self.feed(1800)
        self.clock = 1801 * A.STEP
        again.now = o.now
        o.refresh("240")
        again.refresh("240")
        self.assertEqual(o.models["240"].lessons, 7)
        np.testing.assert_array_equal(o.models["240"].said, again.models["240"].said)
        c = app.create_app(self.dir, None, o).test_client()
        r = c.get("/v1/forecast?pairs=a_idr,tidakada_idr").json
        self.assertEqual([x["pair"] for x in r["coins"]], ["a_idr"])
        same_shape(self, r, "forecast")
        self.assertTrue(r["horizons"])
        self.assertEqual([x["horizon"] for x in r["coins"][0]["outlook"]], ["4 jam", "1 hari", "7 hari", "30 hari"])
        for bad in ("../a_idr", "a_idr,B_idr", "a_idr%0a"):
            self.assertEqual(c.get("/v1/forecast?pairs=" + bad).status_code, 400)
        self.clock += 5 * A.STEP
        self.assertEqual(c.get("/v1/forecast?pairs=a_idr").json["coins"], [])

    def test_truncated_history_keeps_model(self):
        write(self.dir, {k: c[100:1700] for k, c in self.coins.items()})
        o = Oracle.find(self.dir, self.dir)
        o.refresh("240")
        self.assertIn("terpotong", o.errors["240"])
        self.assertEqual(o.models["240"].lessons, 0)

    def test_tail(self):
        self.feed(1700)
        np.testing.assert_array_equal(tail(os.path.join(self.dir, "candles", "a_idr_240.csv"), 1260), self.coins["a_idr"][440:1700])


if __name__ == "__main__":
    unittest.main()
