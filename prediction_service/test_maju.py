import json
import os
import tempfile
import unittest
from unittest import mock

import numpy as np

import agent as A
import lab as L
import maju as M
import world
from test_agent import candles, write

T0 = 14400 * (int(L.when(M.FORWARD)) // 14400) - 3000 * 14400


def coins(n):
    out = {}
    for i, p in enumerate(("btc", "eth")):
        c = candles(n, seed=i, vol=0.02)
        c[:, 0] += T0
        out[p + "_idr"] = c
    return out


class Forward(unittest.TestCase):
    def setUp(self):
        short = lambda agent, m, end: agent.learn(m, end, 5)
        for p in (mock.patch.object(M, "SINCE", "2026-12-01"), mock.patch.object(A, "pretrain", short), mock.patch.object(M, "SEEDS", 1), mock.patch.object(L, "PAIRS", ["btc_idr", "eth_idr"]),
                  mock.patch("builtins.print")):
            p.start()
            self.addCleanup(p.stop)
        self.dir = tempfile.TemporaryDirectory()
        self.addCleanup(self.dir.cleanup)

    def test_weekly_steps_match_one_long_run(self):
        full, first, path = coins(3100), L.when(M.SINCE), os.path.join(self.dir.name, "x.npz")
        for n in (2950, 2960, 3100):  # tiap kali dimuat ulang dari disk dengan data yang lebih panjang
            m = A.Market({p: c[:n] for p, c in full.items()})
            r = M.Runner(path, m, 1, first)
            r.catch_up()
        edge, votes = r.record()
        want = L.walk((), 1, m, first, tail=True)
        np.testing.assert_allclose(edge, want[0], rtol=1e-4, atol=1e-6)
        np.testing.assert_array_equal(votes, want[1])

    def test_changed_history_is_refused(self):
        path, c = os.path.join(self.dir.name, "x.npz"), coins(2800)
        M.Runner(path, A.Market(c), 0, L.when(M.SINCE)).catch_up()
        with self.assertRaises(ValueError):
            M.Runner(path, A.Market({p: x[50:] for p, x in c.items()}), 0, L.when(M.SINCE))

    def prepare(self, n):
        write(self.dir.name, coins(n))
        now = T0 + n * 14400 + 2700
        t = np.arange(T0 - 100 * 86400, now - 86400, 86400)

        def download(data, when, names):
            os.makedirs(os.path.join(data, "dunia"), exist_ok=True)
            world.write(os.path.join(data, "dunia"), "vix", [(int(x), 20 + np.sin(x)) for x in t])

        return now, mock.patch.object(world, "download", download)

    def read(self):
        with open(os.path.join(self.dir.name, "maju", "terkini.json")) as f:
            return json.load(f)

    def test_runs_once_a_week(self):
        now, net = self.prepare(3000 + 14 * 6)
        with net:
            M.main(self.dir.name, now=now - 86400)
            self.assertFalse(os.path.exists(os.path.join(self.dir.name, "maju", "terkini.json")))  # belum dua minggu
            M.main(self.dir.name, now=now)
            first = self.read()
            M.main(self.dir.name, now=now + 3600)
        self.assertEqual((first["minggu"], first["galat"], first["sampai"]), (2, "", T0 + 3084 * 14400))
        self.assertEqual(sorted(c["nama"] for c in first["calon"]), sorted(M.NAMES.values()))
        self.assertIn("terlalu dini", first["kesimpulan"])
        self.assertEqual(self.read(), first)

    def test_failure_is_reported_and_retried(self):
        now, net = self.prepare(3000 + 14 * 6)
        with mock.patch.object(world, "download", side_effect=OSError("putus")), mock.patch.object(M.time, "sleep"), self.assertRaises(SystemExit):
            M.main(self.dir.name, now=now)
        self.assertIn("VIX", self.read()["galat"])
        self.assertFalse(os.path.exists(os.path.join(self.dir.name, "maju", "otak")))
        with net:
            with self.assertRaises(SystemExit):  # candle berhenti masuk
                M.main(self.dir.name, now=now + 5 * 86400)
            self.assertIn("candle", self.read()["galat"])
            M.main(self.dir.name, now=now)
        self.assertEqual(self.read()["galat"], "")

    def test_verdict(self):
        row = lambda s, d=5, h=3: dict(sharpe=s, drawdown=d, hasil=h)
        rows = {"tren": [row(0.5)], "e0": [row(0.4)] * 3, "vix": [row(0.6, 4)] * 3, "jera": [row(0.6, 6)] * 3, "yakin": [row(0.9, 4), row(0.9, 4), row(0.3, 4)]}
        self.assertIn("terlalu dini", M.verdict(rows, 25))
        self.assertEqual(M.verdict(rows, 26), "Memenuhi syarat untuk ditinjau: Agen + VIX. Tidak dipasang otomatis.")
        rows["tren"] = [row(0.7)]
        self.assertIn("Belum ada", M.verdict(rows, 26))


if __name__ == "__main__":
    unittest.main()
