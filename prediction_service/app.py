"""Server agen dan prediksi untuk bot. Jalankan: python app.py"""

import logging
import os
import re
import threading

os.environ.setdefault("TF_CPP_MIN_LOG_LEVEL", "2")
os.environ.setdefault("OPENBLAS_NUM_THREADS", "4")  # belajar tidak boleh menghabiskan CPU bot
import numpy as np
from flask import Flask, jsonify, request

import features as F
from learner import Learner
from oracle import Oracle

PAIR = re.compile(r"[a-z0-9]+_idr")  # dipakai sebagai nama file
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


def create_app(folder=os.path.join(HERE, "model"), learner=None, oracle=None):
    """Agen dan model prediksi berdiri sendiri; layanan berjalan bila salah satunya ada."""
    meta, models = {}, []
    if os.path.exists(os.path.join(folder, "meta.json")):
        import train  # TensorFlow hanya dimuat bila modelnya ada

        meta, models = train.load(folder)
    if not models and learner is None and oracle is None:
        raise SystemExit("belum ada model; jalankan: make train-rl")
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
        return jsonify(status="ok", agent=learner is not None, forecast=oracle is not None, **meta)

    @app.get("/v1/agent")
    def status():
        if learner is None:
            return jsonify(error="agen belum dilatih; jalankan: make train-rl"), 404
        return jsonify(learner.status())

    @app.get("/v1/forecast")
    def forecast():
        if oracle is None:
            return jsonify(error="model peluang belum dilatih; jalankan: make train-forecast"), 404
        pairs = [p for p in request.args.get("pairs", "").split(",") if p]
        if len(pairs) > 100 or not all(PAIR.fullmatch(p) for p in pairs):
            return jsonify(error="daftar koin tidak valid"), 400
        return jsonify(oracle.board(pairs))

    @app.post("/v1/decide")
    def decide():
        if learner is None:
            return jsonify(error="agen belum dilatih; jalankan: make train-rl"), 404
        try:
            c = parse(request.get_json(silent=True))
            return jsonify(learner.decide(c))
        except ValueError as e:
            return jsonify(error=str(e)), 400

    @app.post("/v1/predict")
    def handle():
        if not models:
            return jsonify(error="model prediksi belum dilatih"), 404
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
    folder = os.environ.get("MODEL_DIR") or os.path.join(HERE, "model")
    brain = os.path.join(folder, "agent.npz")
    data = os.environ.get("DATA_DIR") or os.path.join(HERE, "..", "data")
    agent = None
    if os.path.exists(brain):
        agent = Learner(brain, data)
        agent.start()
    oracle = Oracle.find(folder, data)
    if oracle:
        oracle.start()
    application = create_app(folder, agent, oracle)
    logging.info("layanan prediksi di http://127.0.0.1:%d", port)
    serve(application, host="127.0.0.1", port=port, threads=4)
