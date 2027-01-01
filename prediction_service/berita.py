"""Mengumpulkan judul berita beserta waktu pertama terlihat, lalu memberi skor kejadian. Tidak memicu beli atau jual.

Waktu pertama terlihat adalah satu-satunya waktu yang aman dipakai menguji dampak berita: waktu terbit bisa
diubah penerbitnya belakangan.

  python berita.py kumpul ../data    # dijalankan tiap 30 menit
  python berita.py dampak ../data    # gerak harga setelah berita, dibanding biasanya
"""

import csv
import json
import math
import os
import re
import sys
import time
import urllib.request
import xml.etree.ElementTree as ET
from collections import Counter
from concurrent.futures import ThreadPoolExecutor
from email.utils import parsedate_to_datetime

HOUR, DAY = 3600, 86400
FEEDS = {
    "The Block": "https://www.theblock.co/rss.xml",
    "Cointelegraph": "https://cointelegraph.com/rss",
    "Decrypt": "https://decrypt.co/feed",
    "Federal Reserve": "https://www.federalreserve.gov/feeds/press_all.xml",
    "SEC": "https://www.sec.gov/news/pressreleases.rss",
}
OFFICIAL = {"Federal Reserve", "SEC"}
ASSETS = {
    "btc": "bitcoin btc", "eth": "ethereum ether eth", "xrp": "xrp ripple", "doge": "dogecoin doge", "bnb": "bnb binance",
    "ada": "cardano ada", "ltc": "litecoin ltc", "sol": "solana sol", "trx": "tron trx", "link": "chainlink",
}
KINDS = {
    "keamanan": "hack hacked hacker hackers exploit exploited breach stolen theft drained attack attacker phishing laundering",
    "regulasi": "sec cftc regulator regulators regulation regulatory lawsuit sues sued court judge law bill senate congress ban banned charges fine settlement license mica",
    "etf": "etf etfs etp",
    "makro": "fed fomc inflation cpi rates rate tariff tariffs jobs gdp treasury recession powell",
    "likuidasi": "liquidation liquidations liquidated crash plunge plunges selloff margin",
    "institusi": "blackrock fidelity bank banks jpmorgan treasury strategy institutional fund funds reserve",
    "jaringan": "upgrade fork mainnet testnet validator validators staking outage",
}
GOOD = set("approve approved approves approval surge surges rally rallies gains record adoption launch launches wins win growth inflows bullish rises jumps soars".split())
BAD = set("hack hacked exploit stolen theft drained ban banned lawsuit sues sued charges fraud crash plunge plunges selloff outflows bearish falls drops liquidated bankruptcy outage loses loss".split())
COMMON = set("a an the and or of to in on for with as at by from is are was be it its this that after over into up down out new how why what who will has have had not but more than amid says say said "
             "crypto cryptocurrency token tokens market markets price prices 2026 2027".split())
# "billion" dan sejenisnya selalu ramai tanpa berarti apa-apa; nama koin dinilai lewat kaitan, bukan lonjakan.
DULL = set("billion million trillion year years month week day today".split())
ASSETS, KINDS = ({k: set(v.split()) for k, v in d.items()} for d in (ASSETS, KINDS))


def words(s):
    return [w for w in re.findall(r"[a-z0-9]+", s.lower().replace("’s", "").replace("'s", "")) if w not in COMMON and len(w) > 1]


def parse(raw, source, now):
    """Membaca RSS. Definisi entitas ditolak karena bisa dipakai menghabiskan memori."""
    if len(raw) > 4 << 20 or b"<!DOCTYPE" in raw[:2000].upper() or b"<!ENTITY" in raw.upper():
        raise ValueError("isi umpan tidak wajar")
    out = []
    for item in ET.fromstring(raw).iter("item"):
        title = " ".join((item.findtext("title") or "").split())[:300]
        link = (item.findtext("link") or "").strip().split("?")[0]
        try:
            at = int(parsedate_to_datetime((item.findtext("pubDate") or "").strip()).timestamp())
        except (TypeError, ValueError):
            continue
        if title and link.startswith("https://") and at <= now + HOUR:
            out.append({"terlihat": int(now), "terbit": at, "sumber": source, "judul": title, "tautan": link})
    return out


def describe(title):
    w = set(words(title))
    return {"koin": [a for a, keys in ASSETS.items() if w & keys], "jenis": [k for k, keys in KINDS.items() if w & keys],
            "nada": len(w & GOOD) - len(w & BAD)}


def fetch(url):
    req = urllib.request.Request(url, headers={"User-Agent": "Mozilla/5.0"})
    with urllib.request.urlopen(req, timeout=20) as r:
        return r.read((4 << 20) + 1)


def load(folder, since):
    rows = []
    for f in sorted(os.listdir(folder)) if os.path.isdir(folder) else []:
        if re.fullmatch(r"\d{4}-\d{2}\.jsonl", f) and f[:7] >= time.strftime("%Y-%m", time.gmtime(since)):
            with open(os.path.join(folder, f), encoding="utf-8") as h:
                for line in h:
                    try:
                        rows.append(json.loads(line))
                    except ValueError:
                        continue  # baris terpotong karena listrik mati
    return [r for r in rows if r["terlihat"] >= since]


def similar(a, b):
    return len(a & b) / max(len(a | b), 1) >= 0.5 and len(a & b) >= 3


def events(rows, now):
    """Mengelompokkan berita 24 jam terakhir dan memberi skor 0 sampai 1.

    Lonjakan memakai TF kuadrat dikali log IDF dari Datta dan Madria (2021), dengan hari sebagai dokumen. Berbeda dari
    jurnal itu, sumber yang beragam menaikkan skor: di berita, sumber bebas yang banyak justru menguatkan."""
    fresh = [r for r in rows if r["terlihat"] > now - DAY and r["terbit"] > now - 2 * DAY]
    days = [set() for _ in range(30)]
    for r in rows:
        d = int((now - r["terlihat"]) // DAY)
        if 1 <= d <= 30:
            days[d - 1].update(words(r["judul"]))
    known = [d for d in days if d]
    count = Counter(w for r in fresh for w in set(words(r["judul"])))
    peak = max(count.values(), default=1)
    # Kata yang hanya ada di satu judul bukan lonjakan.
    dull = DULL.union(*ASSETS.values())
    weight = {w: (n / peak) ** 2 * math.log((1 + len(known)) / (1 + sum(w in d for d in known)) + 1) if n > 1 and w not in dull and not w.isdigit() else 0.0
              for w, n in count.items()}
    top = max(weight.values(), default=0) or 1
    groups = []
    for r in sorted(fresh, key=lambda r: r["terlihat"]):
        w = set(words(r["judul"]))
        g = next((g for g in groups if any(similar(w, x) for x in g["kata"])), None)
        if g is None:
            groups.append({"berita": [r], "kata": [w]})
        else:
            g["berita"].append(r)
            g["kata"].append(w)
    out = []
    for g in groups:
        first, all_words = g["berita"][0], set().union(*g["kata"])
        sources = {r["sumber"] for r in g["berita"]}
        seen = max((sum(w in d for w in g["kata"][0]) / max(len(g["kata"][0]), 1) for d in known), default=0)
        part = {
            "lonjakan": sum(sorted((weight.get(w, 0) for w in all_words), reverse=True)[:2]) / 2 / top,
            "sumber": min(1, (len(sources) - 1) / 2 + (0.5 if sources & OFFICIAL else 0)),
            "baru": 1 - seen if len(known) >= 3 else 0.5,  # arsip beberapa hari belum bisa menilai kebaruan
            "kaitan": 1.0 if first["koin"] else 0.5 if first["jenis"] else 0.0,
        }
        score = 0.3 * part["lonjakan"] + 0.3 * part["sumber"] + 0.15 * part["baru"] + 0.25 * part["kaitan"]
        out.append({"skor": round(score, 3), "judul": first["judul"], "tautan": first["tautan"], "terlihat": first["terlihat"],
                    "sumber": sorted(sources), "koin": first["koin"], "jenis": first["jenis"], "nada": first["nada"],
                    "bagian": {k: round(v, 3) for k, v in part.items()}})
    return sorted(out, key=lambda e: -e["skor"])


def collect(data, now=None, get=fetch):
    now, folder = now or time.time(), os.path.join(data, "berita")
    os.makedirs(folder, exist_ok=True)
    rows, errors, fresh = load(folder, now - 60 * DAY), {}, []
    old = {r["tautan"] for r in rows}

    def one(item):
        try:
            return item[0], parse(get(item[1]), item[0], now), None
        except Exception as e:  # satu umpan yang rusak tidak menghentikan yang lain
            return item[0], [], f"{type(e).__name__}: {e}"[:200]

    with ThreadPoolExecutor(len(FEEDS)) as pool:
        for source, got, error in pool.map(one, FEEDS.items()):
            if error:
                errors[source] = error
            for r in got:
                if r["tautan"] not in old:
                    old.add(r["tautan"])
                    fresh.append({**r, **describe(r["judul"])})
    if fresh:
        path = os.path.join(folder, time.strftime("%Y-%m", time.gmtime(now)) + ".jsonl")
        torn = False
        if os.path.exists(path) and os.path.getsize(path):
            with open(path, "rb") as f:
                f.seek(-1, os.SEEK_END)
                torn = f.read(1) != b"\n"
        with open(path, "a", encoding="utf-8") as f:
            f.write("\n" * torn + "".join(json.dumps(r, ensure_ascii=False) + "\n" for r in fresh))
            f.flush()
            os.fsync(f.fileno())
    out = {"waktu": int(now), "baru": len(fresh), "galat": errors, "kejadian": events(rows + fresh, now)[:10]}
    path = os.path.join(folder, "terkini.json")
    with open(path + ".tmp", "w", encoding="utf-8") as f:
        json.dump(out, f, ensure_ascii=False)
    os.replace(path + ".tmp", path)
    if len(errors) == len(FEEDS):
        raise SystemExit("semua umpan berita gagal dibaca")
    return out


def impact(data, now=None, least=30):
    """Gerak 24 jam setelah berita terlihat, dibanding semua waktu lain di rentang yang sama. Ini hubungan, bukan sebab."""
    now = now or time.time()
    rows, out = load(os.path.join(data, "berita"), 0), []
    for coin in ASSETS:
        path = os.path.join(data, "candles", f"{coin}_idr_240.csv")
        mine = [r for r in rows if coin in r["koin"]]
        if not mine or not os.path.exists(path):
            continue
        with open(path, newline="") as f:
            price = {int(float(r[0])): float(r[1]) for r in list(csv.reader(f))[1:]}
        move = {t: math.log(price[t + DAY] / p) for t, p in price.items() if t + DAY in price and t >= rows[0]["terlihat"]}
        for kind in KINDS:
            # Candle pertama yang dibuka setelah berita terlihat; berita sekelompok dalam satu candle dihitung sekali.
            at = {(r["terlihat"] // 14400 + 1) * 14400 for r in mine if kind in r["jenis"]}
            hit, rest = [move[t] for t in at if t in move], [v for t, v in move.items() if t not in at]
            if len(hit) >= least and rest:
                size = lambda v: sum(map(abs, v)) / len(v) * 100
                out.append({"koin": coin, "jenis": kind, "kejadian": len(hit), "gerak": round(size(hit), 2), "biasanya": round(size(rest), 2),
                            "naik": round(sum(v > 0 for v in hit) / len(hit) * 100, 1)})
    return out


if __name__ == "__main__":
    where = sys.argv[2] if len(sys.argv) > 2 else "../data"
    if sys.argv[1:2] == ["kumpul"]:
        r = collect(where)
        print(f"{r['baru']} berita baru" + (f", gagal: {r['galat']}" if r["galat"] else ""))
    elif sys.argv[1:2] == ["dampak"]:
        print("\n".join(map(str, impact(where))) or "belum cukup: minimal 30 kejadian per koin dan jenis")
    else:
        sys.exit(__doc__)
