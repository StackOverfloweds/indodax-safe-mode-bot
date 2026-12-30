"""Menjaga hasil belajar tetap ada walau server mati mendadak.

python cadangan.py simpan    menyalin model dan riwayat candle yang dipakai belajar
python cadangan.py pulihkan  mengganti file yang hilang atau rusak; dijalankan sebelum bot dan agen menyala

Model yang dipulihkan dari cadangan lama akan mengejar sendiri: candle yang kurang diunduh bot,
lalu pelajaran yang terlewat diulang."""

import json
import os
import shutil
import sys
import time

import numpy as np

KEEP = 5


def model_pairs(path):
    """Koin yang dipelajari model, atau None bila file hilang atau rusak. Membaca semua isi memeriksa CRC-nya."""
    try:
        with open(path, "rb") as f, np.load(f, allow_pickle=False) as z:
            for k in z.files:
                z[k]
            return json.loads(str(z["info"]))["pairs"]
    except Exception:  # file rusak bisa gagal dengan banyak cara
        return None


def candle_span(path):
    """(candle pertama, candle utuh terakhir), atau None. Ekor yang rusak dibuang dan diunduh lagi oleh bot."""
    first = last = None
    try:
        with open(path, "rb") as f:
            head = f.readline().split(b",")
            if len(head) != 2 or head[0] != b"since":
                return None
            int(head[1])
            for line in f:
                row = [float(v) for v in line.split(b",")]
                if len(row) != 6 or not line.endswith(b"\n"):
                    break
                first, last = row[0] if first is None else first, row[0]
    except OSError:
        return None
    except ValueError:
        pass
    return None if first is None else (first, last)


def sync(path):
    fd = os.open(path, os.O_RDONLY)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)


def copy(src, dst):
    tmp = dst + ".tmp"
    shutil.copy2(src, tmp)
    sync(tmp)
    os.replace(tmp, dst)
    sync(os.path.dirname(dst))


def models(folder):
    return sorted(f for f in os.listdir(folder) if f.endswith(".npz")) if os.path.isdir(folder) else []


def snapshots(store):
    """Cadangan yang selesai ditulis, terbaru dulu."""
    return sorted((os.path.join(store, d) for d in os.listdir(store) if d.isdigit()), reverse=True) if os.path.isdir(store) else []


def save(model, data, store, now=time.time):
    """Hanya menyimpan bila semua file utuh, agar cadangan baik tidak tergeser oleh yang rusak."""
    names = models(model)
    if not names:
        raise ValueError("belum ada model untuk dicadangkan")
    tmp = os.path.join(store, "baru.tmp")
    shutil.rmtree(tmp, ignore_errors=True)
    for d in ("model", "candles"):
        os.makedirs(os.path.join(tmp, d))
    for f in names:
        dst = os.path.join(tmp, "model", f)
        copy(os.path.join(model, f), dst)
        pairs = model_pairs(dst)
        if pairs is None:
            raise ValueError(f"{f} rusak, cadangan dibatalkan")
        minutes = f.removesuffix(".npz").removeprefix("forecast")
        for p in pairs:
            name = f"{p}_{minutes if minutes.isdigit() else 240}.csv"
            dst = os.path.join(tmp, "candles", name)
            if os.path.exists(dst):
                continue
            copy(os.path.join(data, "candles", name), dst)
            if candle_span(dst) is None:
                raise ValueError(f"{name} rusak, cadangan dibatalkan")
    done = os.path.join(store, str(int(now())))
    os.rename(tmp, done)
    sync(store)
    for old in snapshots(store)[KEEP:]:
        shutil.rmtree(old)
    return done


def restore(model, data, store):
    """Mengembalikan daftar file yang diganti atau disingkirkan. File yang utuh tidak pernah disentuh."""
    changed, candles, done = [], os.path.join(data, "candles"), set()
    os.makedirs(model, exist_ok=True)
    os.makedirs(candles, exist_ok=True)
    for snap in snapshots(store):  # cadangan yang lebih lama hanya dipakai bila yang baru ikut rusak
        for f in models(os.path.join(snap, "model")):
            src, dst = os.path.join(snap, "model", f), os.path.join(model, f)
            if f in done or model_pairs(src) is None:
                continue
            done.add(f)
            if model_pairs(dst) is None:
                copy(src, dst)
                changed.append(f)
        for f in sorted(os.listdir(os.path.join(snap, "candles"))):
            src, dst = os.path.join(snap, "candles", f), os.path.join(candles, f)
            good = None if f in done else candle_span(src)
            if good is None:
                continue
            done.add(f)
            have = candle_span(dst)
            if have is None or have[0] > good[0] or have[1] < good[1]:
                copy(src, dst)
                changed.append(f)
    # Tanpa cadangan, file rusak disingkirkan supaya tidak menghalangi bot dan agen menyala.
    broken = [os.path.join(model, f) for f in models(model) if f not in done and model_pairs(os.path.join(model, f)) is None]
    for f in sorted(os.listdir(candles)):
        if f.endswith(".csv") and f not in done:
            with open(os.path.join(candles, f), "rb") as h:
                if not h.readline().startswith(b"since,"):
                    broken.append(h.name)
    for path in broken:
        os.replace(path, path + ".rusak")
        changed.append(os.path.basename(path) + " (disingkirkan)")
    return changed


if __name__ == "__main__":
    here = os.path.dirname(os.path.abspath(__file__))
    folder = os.environ.get("MODEL_DIR") or os.path.join(here, "model")
    data = os.environ.get("DATA_DIR") or os.path.join(here, "..", "data")
    store = os.environ.get("BACKUP_DIR") or os.path.join(here, "..", "cadangan-belajar")
    if sys.argv[1:] == ["simpan"]:
        try:
            print("cadangan tersimpan:", save(folder, data, store))
        except (OSError, ValueError) as e:
            sys.exit(f"cadangan gagal: {e}")
    elif sys.argv[1:] == ["pulihkan"]:
        print("dipulihkan:", ", ".join(restore(folder, data, store)) or "tidak perlu, semua file utuh")
    else:
        sys.exit(__doc__)
