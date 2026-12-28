"""Server prediksi untuk bot. Jalankan: python app.py"""

import logging
import os
import threading

os.environ.setdefault("TF_CPP_MIN_LOG_LEVEL", "2")
import numpy as np
from flask import Flask, jsonify, request

import features as F
import train

HERE = os.path.dirname(os.path.abspath(__file__))


def parse(body):
    """Memeriksa candle dari permintaan; melempar ValueError bila tidak layak."""
    rows = body.get("candles") if isinstance(body, dict) else None
    if not isinstance(rows, list) or len(rows) < F.MIN_CANDLES:
        raise ValueError(f"butuh minimal {F.MIN_CANDLES} candle")
    try:
        c = np.array(rows, dtype=np.float64)
    except (TypeError, ValueError):
        raise ValueError("candle harus berisi angka") from None
    if c.ndim != 2 or c.shape[1] != 6 or not np.isfinite(c).all():
        raise ValueError("setiap candle harus [time, open, high, low, close, volume]")
    if (c[:, 1:5] <= 0).any() or (c[:, 5] < 0).any() or (np.diff(c[:, 0]) <= 0).any():
        raise ValueError("harga harus positif dan waktu harus menaik")
    return c


def create_app(folder=os.path.join(HERE, "model")):
    meta, models = train.load(folder)
    lock = threading.Lock()  # satu prediksi pada satu waktu
    app = Flask(__name__)
    app.config["MAX_CONTENT_LENGTH"] = 2 << 20

    def predict(c):
        x = F.build(c)[-F.STEPS:][None]
        with lock:
            out = [m(x, training=False) for m in models]
        up = float(np.mean([o["up"][0, 0] for o in out]))
        change = float(np.exp(np.mean([o["vol"][0, 0] for o in out])))
        return {"prob_up": up, "vol_change": change, "direction_ok": meta["arah_layak"],
                "volatility_ok": meta["volatilitas_layak"], "version": meta["versi"]}

    @app.get("/health")
    def health():
        return jsonify(status="ok", **meta)

    @app.post("/v1/predict")
    def handle():
        try:
            c = parse(request.get_json(silent=True))
        except ValueError as e:
            return jsonify(error=str(e)), 400
        return jsonify(predict(c))

    return app


if __name__ == "__main__":
    from waitress import serve

    logging.basicConfig(level=logging.INFO, format="%(asctime)s %(message)s")
    port = int(os.environ.get("DL_PORT", "8000"))
    application = create_app()
    logging.info("layanan prediksi di http://127.0.0.1:%d", port)
    serve(application, host="127.0.0.1", port=port, threads=4)
