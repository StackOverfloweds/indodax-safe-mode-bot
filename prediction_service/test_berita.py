import json
import os
import tempfile
import unittest

import berita as B

NOW = 1_800_000_000


def rss(*items):
    row = lambda t, u, d: f"<item><title><![CDATA[{t}]]></title><link>{u}</link><pubDate>{d}</pubDate></item>"
    return ("<?xml version='1.0'?><rss><channel>" + "".join(row(*i) for i in items) + "</channel></rss>").encode()


DATE = "Fri, 15 Jan 2027 07:00:00 +0000"


def row(title, source="Decrypt", ago=B.HOUR, link=None):
    return {"terlihat": NOW - ago, "terbit": NOW - ago, "sumber": source, "judul": title, "tautan": link or "https://x/" + title, **B.describe(title)}


class News(unittest.TestCase):
    def test_parse(self):
        raw = rss(("Bitcoin  ETF approved", "https://a.b/c?utm_source=rss", DATE), ("Tanpa tanggal", "https://a.b/d", ""),
                  ("Skema lain", "javascript:alert(1)", DATE), ("Dari masa depan", "https://a.b/e", "Fri, 15 Jan 2038 07:00:00 +0000"))
        got = B.parse(raw, "Decrypt", NOW)
        self.assertEqual([(r["judul"], r["tautan"], r["terlihat"]) for r in got], [("Bitcoin ETF approved", "https://a.b/c", NOW)])
        with self.assertRaises(ValueError):
            B.parse(b'<?xml version="1.0"?><!DOCTYPE x [<!ENTITY a "b">]><rss/>', "x", NOW)

    def test_describe(self):
        d = B.describe("SEC approves Solana ETF as Ethereum’s exploit losses grow")
        self.assertEqual((sorted(d["koin"]), sorted(d["jenis"])), (["eth", "sol"], ["etf", "keamanan", "regulasi"]))
        self.assertEqual(B.describe("Whether something else resolves")["koin"], [])  # potongan kata bukan nama koin

    def test_same_story_from_many_sources_wins(self):
        rows = [row("Major exchange hacked for 400 million in Ethereum", s) for s in ("Decrypt", "The Block", "Cointelegraph")]
        rows += [row("Bitcoin artist opens gallery show"), row("Ethereum developer interview about hobbies")]
        got = B.events(rows, NOW)
        self.assertEqual(len(got), 3)
        self.assertEqual(len(got[0]["sumber"]), 3)
        self.assertGreater(got[0]["skor"], got[1]["skor"] + 0.2)
        self.assertTrue(all(0 <= e["skor"] <= 1 for e in got))

    def test_daily_topic_is_not_a_surge(self):
        past = [row(f"Whales accumulate quietly number{d}", ago=d * B.DAY + 60) for d in range(1, 20)]
        rows = past + [row("Whales accumulate quietly again", s) for s in ("Decrypt", "SEC")] + [row("Quantum breakthrough breaks wallets", s) for s in ("Decrypt", "SEC")]
        new, old = B.events(rows, NOW)
        self.assertIn("Quantum", new["judul"])
        self.assertGreater(new["bagian"]["lonjakan"], old["bagian"]["lonjakan"])
        self.assertGreater(new["bagian"]["baru"], old["bagian"]["baru"])

    def test_old_and_future_news_are_not_events(self):
        self.assertEqual(B.events([row("Lama sekali beritanya", ago=2 * B.DAY)], NOW), [])

    def test_collect_keeps_first_seen_and_survives_bad_feed(self):
        def get(url):
            if "sec.gov" in url:
                raise OSError("putus")
            return rss((f"Bitcoin news from {url}", url + "/1", DATE))

        with tempfile.TemporaryDirectory() as d:
            first = B.collect(d, NOW, get)
            self.assertEqual((first["baru"], list(first["galat"])), (len(B.FEEDS) - 1, ["SEC"]))
            path = os.path.join(d, "berita", "2027-01.jsonl")
            with open(path, "a") as f:
                f.write('{"terlihat": 18')  # mati listrik di tengah menulis
            self.assertEqual(B.collect(d, NOW + B.HOUR, get)["baru"], 0)
            more = lambda url: rss(("Solana validators pause", url + "/2", DATE))
            B.collect(d, NOW + 2 * B.HOUR, more)
            rows = B.load(os.path.join(d, "berita"), 0)
            self.assertEqual(len(rows), 2 * len(B.FEEDS) - 1)
            self.assertEqual(sum(r["terlihat"] == NOW for r in rows), len(B.FEEDS) - 1)
            with open(os.path.join(d, "berita", "terkini.json")) as f:
                self.assertLessEqual(len(json.load(f)["kejadian"]), 10)
            with self.assertRaises(SystemExit):
                B.collect(d, NOW, lambda url: b"rusak")

    def test_impact_uses_prices_after_the_news(self):
        t0 = 14400 * 125000
        with tempfile.TemporaryDirectory() as d:
            os.makedirs(os.path.join(d, "candles"))
            os.makedirs(os.path.join(d, "berita"))
            jump, price, rows = set(range(20, 800, 20)), 100.0, []
            with open(os.path.join(d, "candles", "btc_idr_240.csv"), "w") as f:
                f.write("since,0\n")
                for i in range(900):
                    f.write(f"{t0 + i * 14400},{price},0,0,0,0\n")
                    price *= 1.1 if i in jump else 1
            with open(os.path.join(d, "berita", "2027-01.jsonl"), "w") as f:
                for i in range(900):
                    if i in jump:  # terlihat di candle sebelum lonjakan
                        f.write(json.dumps({**row("Bitcoin ETF"), "terlihat": t0 + i * 14400 - 100}) + "\n")
            got = B.impact(d, t0 + 900 * 14400)
        self.assertEqual([(r["koin"], r["jenis"], r["naik"]) for r in got], [("btc", "etf", 100.0)])
        self.assertGreater(got[0]["gerak"], 9)
        self.assertLess(got[0]["biasanya"], 3)


if __name__ == "__main__":
    unittest.main()
