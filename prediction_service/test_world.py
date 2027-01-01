import importlib.util
import os
import tempfile
import unittest

import numpy as np

import agent as A
import forecast as FC
import forecast_lab as R
import lab as L
import world as W
from test_agent import candles

BEGIN = 1600 * W.DAY


def market(change_after=None):
    coins = {}
    for i, p in enumerate(("btc", "eth")):
        c = candles(4000, seed=i, vol=0.02)
        c[:, 0] += BEGIN
        if change_after:
            c[change_after:, 1:5] *= 3
        coins[p + "_idr"] = c
    return A.Market(coins)


def folder(tmp, until=None):
    """Data buatan; until: nilai yang bertanggal sejak itu diubah."""
    r = np.random.default_rng(0)
    os.makedirs(os.path.join(tmp, "dunia"), exist_ok=True)
    for name, step in (("nasdaq", W.DAY), ("vix", W.DAY), ("euro", W.DAY), ("takut", W.DAY), ("funding", 28800), ("btcusdt", A.STEP)):
        t = np.arange(BEGIN - 100 * W.DAY, BEGIN + 700 * W.DAY, step)
        v = 50 * np.exp(np.cumsum(r.normal(0, 0.01, len(t))))
        if until:
            v[t >= until] *= 2
        W.write(os.path.join(tmp, "dunia"), name, list(zip(t, v)))
    return tmp


class World(unittest.TestCase):
    def test_sources_never_use_unpublished_values(self):
        at = 3000
        with tempfile.TemporaryDirectory() as a, tempfile.TemporaryDirectory() as b:
            m = market()
            edge = m.time[at] + A.STEP  # saat keputusan di candle at
            folder(a)
            for name in W.SOURCES[1:]:
                delay = {"nasdaq": 2, "vix": 2, "euro": 8, "takut": 1}.get(name, 0) * W.DAY
                # Nilai yang terbit sesudah keputusan. Candle dunia baru diketahui setelah tutup.
                folder(b, edge - delay + 1 if name != "premi" else edge)
                x, y = W.shared(m, a, name), W.shared(m, b, name)
                np.testing.assert_array_equal(x[:at + 1], y[:at + 1], name)
                self.assertFalse(np.array_equal(x, y), name)
                self.assertGreater(np.abs(x[2000:]).max(), 0.01, name)

    def test_fake_is_the_same_series_at_the_wrong_time(self):
        with tempfile.TemporaryDirectory() as a:
            m = market()
            folder(a)
            real, fake = W.shared(m, a, "vix"), W.shared(m, a, "palsu1")
        self.assertEqual(real.shape, fake.shape)
        self.assertFalse(np.array_equal(real, fake))

    def test_neighbours_only_look_back(self):
        x, y = (W.neighbours(market(c)) for c in (None, 3000))
        np.testing.assert_array_equal(x[:3000], y[:3000])

    def test_stale_or_missing_is_zero(self):
        m = market()
        t = np.array([m.time[100], m.time[200]], float)
        v = W.known(m, t, np.array([5.0, 7.0]), 0)
        self.assertEqual([v[50], v[110], v[199], v[-1]], [0, 5, 7, 0])

    def test_add_keeps_original_features(self):
        with tempfile.TemporaryDirectory() as a:
            m, plain = W.add(market(), folder(a), W.SOURCES), market()
        np.testing.assert_array_equal(m.x[..., :16], plain.x)
        self.assertEqual(m.x.shape[-1], 16 + 8 + 2 * 5 + 1)

    def test_agent_learns_with_more_features(self):
        m = market()
        m.x = np.concatenate([m.x, W.neighbours(m).astype(np.float32)], -1)
        edge, votes = L.walk((), 0, m, m.time[3900])
        self.assertTrue(np.isfinite(edge[3900:3900 + 84]).all() and ((votes[3900:3984] >= 0) & (votes[3900:3984] <= 1)).all())

    def test_archive_times(self):
        self.assertEqual(W.seconds("1609459200000"), W.seconds("1609459200000000"))
        self.assertEqual(list(W.months((2025, 11), 1769990400)), ["2025-11", "2025-12", "2026-01"])


class Forecasts(unittest.TestCase):
    def test_chances_never_see_the_future(self):
        old = FC.Forecaster.FIRST
        FC.Forecaster.FIRST = 20
        try:
            x, y = (L.chances(market(c), 0)[0] for c in (None, 3800))
        finally:
            FC.Forecaster.FIRST = old
        np.testing.assert_array_equal(x[:3800], y[:3800])
        self.assertTrue(np.isfinite(x[2520:3900]).all() and np.isnan(x[:2520]).all())

    @unittest.skipUnless(importlib.util.find_spec("lightgbm"), "LightGBM hanya dipasang untuk percobaan")
    def test_trees_never_see_the_future(self):
        x, y = (L.chances(market(c), 0, R.Forest)[0] for c in (None, 3800))
        np.testing.assert_array_equal(x[:3800], y[:3800])

    def test_rate_and_judge(self):
        z = np.tile([0, 1, 2], 400)
        sure = np.full((1200, 3), 0.05)
        sure[np.arange(1200), z] = 0.9
        good, blind = R.rate(sure, z), R.rate(np.full((1200, 3), 1 / 3), z)
        self.assertGreater(good["kemampuan"], 80)
        self.assertEqual(good["arah"], 1)
        self.assertAlmostEqual(blind["kemampuan"], 0, places=4)
        a = {"x": [dict(kemampuan=5, arah=0.55)] * 4, "y": [dict(kemampuan=5, arah=0.55)] * 4}
        b = {"x": [dict(kemampuan=4, arah=0.54)] * 4, "y": [dict(kemampuan=4, arah=0.56)] * 4}
        self.assertFalse(R.judge(a, b))
        b["y"] = b["x"]
        self.assertTrue(R.judge(a, b))


if __name__ == "__main__":
    unittest.main()
