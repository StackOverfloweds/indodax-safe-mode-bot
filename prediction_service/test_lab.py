import unittest

import numpy as np

import agent as A
import lab as L
from test_agent import candles


def market(n=2600, coins=2, **kw):
    return A.Market({f"{c}_idr": candles(n, seed=i, vol=0.02, **kw) for i, c in enumerate("abc"[:coins])})


class Learning(unittest.TestCase):
    def test_nothing_on_is_the_current_agent(self):
        m = market()
        a, b = A.Agent(2, seed=3), L.Agent(members=2, seed=3)
        b.prepare(m)
        for x in (a, b):
            A.pretrain(x, m, 2400, rounds=2, steps=5)
        for x, y in zip(a.net.w, b.net.w):
            np.testing.assert_array_equal(x, y)

    def test_every_idea_learns_without_seeing_the_future(self):
        c = {f"{p}_idr": candles(4200, seed=i, vol=0.02) for i, p in enumerate("ab")}
        d = {p: x.copy() for p, x in c.items()}
        for x in d.values():
            x[4000:, 1:5] *= 0.2  # jatuh tajam: semua stop kena setelah batas
        for idea in L.LEARNING:
            out = []
            for z in (c, d):
                a, m = L.Agent([idea], members=2), A.Market(z)
                a.prepare(m)
                for _ in range(2):
                    a.learn(m, 4000, 4)
                out.append([*a.net.w, a.scale, a.lr, a.gamma])
            for x, y in zip(*out):
                np.testing.assert_array_equal(x, y, idea)

    def test_every_idea_changes_learning(self):
        m = market(4200)
        plain = L.Agent(members=2)
        plain.prepare(m)
        plain.count = 50
        plain.learn(m, 4000, 4)
        for idea in ("stop", "laju", "bobot"):  # gamma hanya berubah saat pasar tidak biasa
            a = L.Agent([idea], members=2)
            a.prepare(m)
            a.count = 50
            a.learn(m, 4000, 4)
            self.assertFalse(np.array_equal(a.net.w[0], plain.net.w[0]), idea)

    def test_stop_value(self):
        # Datar, lalu jatuh 60% dalam satu candle. Membeli sebelumnya berarti rugi sebatas stop.
        c = candles(1500, vol=0.0)
        c[:, 1:5] = 100.0
        c[:, 2], c[:, 3] = 101, 99
        c[1400, 1:5] = [100, 100, 40, 40]
        c[1401:, 1:5] = [40, 40.4, 39.6, 40]
        m = A.Market({"a_idr": c})
        hit, part = L.stops(m)
        self.assertEqual(hit[1395, 0], 1399)
        self.assertAlmostEqual(part[1395, 0], np.log(1 - A.STOP_ATR * m.atr[1395, 0]), places=9)
        out = {}
        for on in ((), ("stop",)):
            a = L.Agent(on, members=1)
            for w in (*a.net.w, *a.target):
                w[:] = 0  # jaringan kosong tidak pernah ingin menjual
            a.prepare(m)
            out[on] = a.returns(m, 0, 1450)[0, :, 0]
        vol = m.atr[1399, 0]
        want = 0.99**4 * (part[1395, 0] / vol - A.SELL_COST / vol) * A.Agent.SCALE
        self.assertAlmostEqual(out[("stop",)][1395, 1], want, places=5)
        np.testing.assert_array_equal(out[()][..., 0], out[("stop",)][..., 0])
        np.testing.assert_array_equal(out[()][1410:], out[("stop",)][1410:])

    def test_weights_stay_bounded(self):
        m, a = market(4200), L.Agent(["bobot"], members=1)
        for end in range(2400, 4200, 42):
            old = a.scale
            a.reweigh(m, end)
            self.assertLess(np.abs(a.scale - old).max(), 0.12)
        self.assertAlmostEqual(float(a.scale.mean()), 1, places=5)
        self.assertFalse(np.allclose(a.scale, 1))
        self.assertTrue((a.scale > 0.3).all() and (a.scale < 2).all())

    def test_unusual(self):
        calm = np.random.default_rng(0).uniform(0, 1, 2000)
        self.assertEqual(L.unusual(np.append(calm, 0.5), 2001), 0)
        self.assertGreater(L.unusual(np.append(calm, 9.0), 2001), 0.99)
        self.assertEqual(L.unusual(np.full(600, np.nan), 600), 0)


class Policy(unittest.TestCase):
    def test_sure(self):
        m = market(1500)
        edge, votes = np.full(m.ok.shape, 9.0), np.tile([0.7, 0.9], (1500, 1))
        want = L.sure(m, edge, votes)
        self.assertEqual(want(1400, np.zeros(2, bool)).tolist(), [False, True])
        self.assertEqual(want(1400, np.ones(2, bool)).tolist(), [True, True])

    def test_failure_is_remembered_then_forgiven(self):
        m = market(3000)
        edge = np.full(m.ok.shape, 9.0)
        w = L.Wary(m, edge)
        no, yes = np.zeros(2, bool), np.array([True, False])
        self.assertTrue(w(1500, no).all())
        m.px[1501, 0] = [100, 101, 99, 100]
        w(1501, yes)
        m.px[1502, 0] = [100, 100, 10, 20]  # kena stop
        self.assertEqual(w(1502, no).tolist(), [False, True])
        self.assertLess(w.sum[w.why[0]], -0.9)
        kind = w.why[0]
        w.kind[:] = kind
        strict = w.need(1503)[0]
        self.assertGreater(strict, 1.5)
        self.assertTrue(w(1502 + w.REST, no).all())  # jeda berakhir
        for t in range(1545, 2990):
            w(t, no)
        self.assertLess(w.need(2990)[0], strict)
        self.assertLessEqual(w.need(2990)[0], 1.6)

    def test_losing_streak_tightens_and_expires(self):
        w = L.Wary(market(1500), np.ones((1500, 2)))
        w.losses, w.last = 4, 1300
        self.assertEqual(w.need(1310)[0], 1.5)
        self.assertEqual(w.need(1480)[0], 1.0)


class Wallet(unittest.TestCase):
    def flat(self, n=3, atr=1.0):
        out = {}
        for p in "abc"[:n]:
            c = candles(1400, vol=0.0)
            c[:, 1:5] = 100.0
            c[:, 2], c[:, 3] = 100 + atr / 2, 100 - atr / 2
            out[p + "_idr"] = c
        return out

    def test_small_balance_rules(self):
        m = A.Market(self.flat(atr=2.0))  # stop 10%: aturan 4% berarti Rp20 ribu, dinaikkan ke Rp50 ribu
        held = []
        def want(t, h):
            held.append(int(h.sum()))
            return np.full(3, t < 1305)
        curve, trades, cost = L.wallet(m, 1300, 1310, want, 101252.0)
        self.assertEqual(max(held), 2)
        self.assertEqual(len(trades), 2)
        loss = 1 - (1 - A.BUY_COST) * (1 - A.SELL_COST)
        self.assertAlmostEqual(trades[0], -loss, places=9)
        self.assertAlmostEqual(curve[-1], 1 - loss * 100000 / 101252, places=9)
        self.assertAlmostEqual(cost, 1 - curve[-1], places=9)

    def test_cap_refuses_risky_buy(self):
        m = A.Market(self.flat(1, atr=2.4))  # stop 12% dari Rp50 ribu = 5,9% saldo
        yes = lambda t, h: np.ones(1, bool)
        self.assertLess(L.wallet(m, 1300, 1310, yes, 101252.0)[0][-1], 1)
        self.assertEqual(L.wallet(m, 1300, 1310, yes, 101252.0, cap=0.05)[0][-1], 1)

    def test_daily_loss_stops_buying(self):
        coins = self.flat(2, atr=2.8)
        coins["a_idr"][1302, 1:5] = [100, 100, 50, 60]  # rugi 14% dari Rp50 ribu = 7% saldo
        m = A.Market(coins)
        # Koin kedua baru diminta di hari yang sama setelah koin pertama kena stop.
        t0 = 1302
        day = int((m.time[t0] + 7 * 3600) // 86400)
        nxt = next(t for t in range(t0, 1399) if int((m.time[t] + 7 * 3600) // 86400) != day)
        bought = []
        def want(t, h):
            bought.append((t, bool(h[1])))
            return np.array([t == 1300 or h[0], t >= t0])
        L.wallet(m, 1300, 1320, want, 101252.0)
        first = next(t for t, b in bought if b)
        self.assertEqual(first, nxt)
        self.assertGreater(nxt, t0 + 1)

    def test_losing_streak_rests_then_resumes(self):
        m = A.Market(self.flat(1))
        bought = []
        def want(t, h):  # beli, jual rugi biaya, beli lagi
            if h[0]:
                bought.append(t)
            return ~h
        L.wallet(m, 1300, 1390, want, 1e6, streak=2, pause=30)
        # Rugi ketiga baru terjadi setelah jeda 30 candle sejak penjualan kedua.
        gap = np.diff(bought)
        self.assertEqual(gap[0], 2)
        self.assertEqual(max(gap), 31)
        self.assertLess(bought[-1] - bought[2], 89)
        free = []
        L.wallet(m, 1300, 1390, lambda t, h: (free.append(t) if h[0] else None, ~h)[1], 1e6)
        self.assertEqual(set(np.diff(free)), {2})

    def test_metrics(self):
        r = L.metrics(np.linspace(1, 1.2, 60), np.array([0.2, -0.1, 0.1]), 0.01)
        self.assertEqual(r["profit_factor"], 3.0)
        self.assertEqual(r["menang"], 66.7)
        self.assertEqual(r["drawdown"], 0)


class Forward(unittest.TestCase):
    def test_last_days_are_decided_but_not_learned(self):
        m = market(4300)
        first = m.time[4200]
        a, b = (L.walk((), 0, m, first, tail=t)[0] for t in (False, True))
        np.testing.assert_array_equal(a[4200:4284], b[4200:4284])
        self.assertTrue(np.isnan(a[4284:]).all() and np.isfinite(b[4284:]).all())


class Judging(unittest.TestCase):
    def rows(self, sharpe, dd, old=1.0):
        return [{"2023-2024": {"sharpe": s, "drawdown": dd}, "2021-2022": {"sharpe": old, "drawdown": 10}} for s in sharpe]

    def test_rules(self):
        base = self.rows([1.0] * 6, 10)
        self.assertTrue(L.judge(self.rows([1.2] * 5 + [0.9], 9), base)[0])
        self.assertFalse(L.judge(self.rows([2.0] * 4 + [0.9] * 2, 9), base)[0])  # menang 4 dari 6
        self.assertFalse(L.judge(self.rows([1.05] * 6, 9), base)[0])
        self.assertFalse(L.judge(self.rows([1.2] * 6, 11), base)[0])
        self.assertFalse(L.judge(self.rows([1.2] * 6, 9, old=0.9), base)[0])


if __name__ == "__main__":
    unittest.main()
