"""Jalankan: python -m unittest"""

import json
import os
import tempfile
import unittest

import numpy as np

import app
import features as F
import train


def candles(n, seed=0):
    r = np.random.default_rng(seed)
    close = 1e6 * np.exp(np.cumsum(r.normal(0, 0.01, n)))
    open_ = np.concatenate([[1e6], close[:-1]])
    high, low = np.maximum(open_, close) * 1.003, np.minimum(open_, close) * 0.997
    return np.stack([np.arange(n) * 14400.0, open_, high, low, close, r.uniform(0, 5, n)], axis=1)


class Features(unittest.TestCase):
    def test_no_lookahead(self):
        c = candles(1500)
        d = c.copy()
        d[1400:, 1:5] *= 7
        np.testing.assert_array_equal(F.build(c)[:1400], F.build(d)[:1400])

    def test_server_window_matches_training(self):
        # Pelatihan memakai seluruh riwayat, server hanya MIN_CANDLES terakhir.
        c = candles(4000)
        full, part = F.build(c)[-F.STEPS:], F.build(c[-F.MIN_CANDLES:])[-F.STEPS:]
        self.assertTrue(np.isfinite(part).all())
        np.testing.assert_allclose(full, part, atol=1e-3)


class Service(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.dir = tempfile.TemporaryDirectory()
        for s in range(2):
            train.network().save_weights(os.path.join(cls.dir.name, f"{s}.weights.h5"))
        meta = {"versi": "uji", "langkah": F.STEPS, "horizon": F.HORIZON, "fitur": F.NAMES, "seeds": 2,
                "arah_layak": False, "volatilitas_layak": True}
        with open(os.path.join(cls.dir.name, "meta.json"), "w") as f:
            json.dump(meta, f)
        cls.client = app.create_app(cls.dir.name).test_client()

    def test_predict(self):
        r = self.client.post("/v1/predict", json={"candles": candles(F.MIN_CANDLES).tolist()})
        self.assertEqual(r.status_code, 200, r.json)
        self.assertTrue(0 < r.json["prob_up"] < 1 and r.json["vol_change"] > 0)
        self.assertEqual((r.json["direction_ok"], r.json["volatility_ok"], r.json["version"]), (False, True, "uji"))

    def test_bad_input(self):
        good = candles(F.MIN_CANDLES).tolist()
        negative, text, back = ([list(x) for x in good] for _ in range(3))
        negative[5][4], text[5][4], back[5][0] = -1, "abc", 0
        for body in (None, [], {}, {"candles": good[1:]}, {"candles": negative}, {"candles": text}, {"candles": back},
                     {"candles": [x[:5] for x in good]}):
            self.assertEqual(self.client.post("/v1/predict", json=body).status_code, 400)

    def test_health(self):
        self.assertEqual(self.client.get("/health").json["status"], "ok")


if __name__ == "__main__":
    unittest.main()
