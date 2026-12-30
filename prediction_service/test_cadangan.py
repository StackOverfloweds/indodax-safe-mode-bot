"""Jalankan: python -m unittest"""

import os
import tempfile
import unittest

import numpy as np

import agent as A
import cadangan as C
from learner import Learner
from test_agent import candles, write


class Backup(unittest.TestCase):
    def setUp(self):
        t = tempfile.TemporaryDirectory()
        self.addCleanup(t.cleanup)
        self.model, self.data, self.store = (os.path.join(t.name, d) for d in ("model", "data", "store"))
        self.coins = {f"{k}_idr": candles(1800, i) for i, k in enumerate("ab")}
        self.brain = os.path.join(self.model, "agent.npz")
        self.csv = os.path.join(self.data, "candles", "a_idr_240.csv")
        A.Brain(A.Agent(2), sorted(self.coins), 0, 1500 * A.STEP).save(self.brain)
        self.feed(1600)

    def feed(self, n):
        write(self.data, {k: c[:n] for k, c in self.coins.items()})

    def learn(self):
        s = Learner(self.brain, self.data)
        s.refresh()
        self.assertEqual(s.error, "")
        return s.brain

    def save(self, at):
        return C.save(self.model, self.data, self.store, lambda: at)

    def restore(self):
        return C.restore(self.model, self.data, self.store)

    def test_power_loss_loses_no_lessons(self):
        self.learn()
        self.save(1)
        self.feed(1800)
        want = self.learn()
        self.assertEqual(self.restore(), [])  # semua utuh: hasil belajar terbaru dipertahankan
        self.assertEqual(A.Brain.load(self.brain).lessons, 7)
        size = os.path.getsize(self.brain)
        for harm in (lambda: os.truncate(self.brain, size // 2), lambda: os.truncate(self.brain, 0),
                     lambda: os.remove(self.brain), lambda: (os.truncate(self.brain, 0), os.truncate(self.brain, size))):
            harm()
            self.assertEqual(self.restore(), ["agent.npz"])
            self.assertEqual(A.Brain.load(self.brain).lessons, 2)
            # Pelajaran yang terlewat diulang dengan hasil yang sama persis.
            np.testing.assert_array_equal(self.learn().edge, want.edge)

    def test_candles(self):
        self.save(1)
        self.feed(1800)
        with open(self.csv, "rb") as f:
            full = f.read()
        lines = full.splitlines(True)
        for body, back in ((full, False), (full[:-9], False), (full + bytes(500), False), (b"", True), (bytes(900), True),
                           (lines[0] + b"".join(lines[200:]), True), (b"".join(lines[:900]) + bytes(90) + b"".join(lines[900:]), True)):
            with open(self.csv, "wb") as f:
                f.write(body)
            self.assertEqual(self.restore(), ["a_idr_240.csv"] if back else [])
        os.remove(self.csv)
        self.assertEqual(self.restore(), ["a_idr_240.csv"])

    def test_broken_files_never_replace_good_backup(self):
        for t in range(1, C.KEEP + 3):
            self.save(t)
        self.assertEqual(len(C.snapshots(self.store)), C.KEEP)
        newest = C.snapshots(self.store)[0]
        os.truncate(self.brain, 100)
        with self.assertRaises(ValueError):
            self.save(99)
        self.assertEqual(C.snapshots(self.store)[0], newest)
        os.truncate(os.path.join(newest, "model", "agent.npz"), 100)
        self.assertEqual(self.restore(), ["agent.npz"])  # dari cadangan sebelumnya
        self.assertIsNotNone(C.model_pairs(self.brain))

    def test_without_backup_broken_files_step_aside(self):
        os.truncate(self.brain, 100)
        os.truncate(self.csv, 0)
        self.assertEqual(len(self.restore()), 2)
        self.assertEqual((os.path.exists(self.brain), os.path.exists(self.csv)), (False, False))
        self.assertTrue(os.path.exists(self.brain + ".rusak"))


if __name__ == "__main__":
    unittest.main()
