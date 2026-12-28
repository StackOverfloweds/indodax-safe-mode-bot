# Layanan prediksi

Model GRU + Conv1D (rata-rata tiga model) yang membaca 60 candle 4 jam terakhir dan memperkirakan:

| Keluaran | Arti | Dipakai bot |
|---|---|---|
| `vol_change` | Volatilitas 7 hari ke depan dibanding sekarang | Ditampilkan; mengecilkan posisi bila `DL_SIZING=true` |
| `prob_up` | Peluang harga naik dalam 7 hari | Hanya ditampilkan |

Prediksi tidak pernah memicu beli atau jual, dan tidak pernah memengaruhi stop loss.

## Hasil

Dilatih sampai 2022. *Skill* adalah pengurangan galat dibanding tebakan sederhana (0 = tidak lebih baik).

| Data | Skill volatilitas | AUC arah (0,5 = tebakan acak) |
|---|---|---|
| 2023 | 2,1% | 0,483 |
| 2024 | 6,1% | 0,538 |
| 2025-2026 (uji) | 5,3% | 0,475 |

- **Volatilitas:** ada kemampuan prediksi kecil yang bertahan di semua periode.
- **Arah harga:** tidak bisa diprediksi. Hasil bagus di 2024 tidak terulang di tahun lain.

Pengaruhnya pada strategi (portofolio 10 koin):

| Tahun | Tanpa DL | `DL_SIZING=true` | Drawdown | Sharpe |
|---|---|---|---|---|
| 2023 | +19,8% | +17,8% | 8,6% -> 7,7% | 1,37 -> 1,37 |
| 2024 | +37,2% | +31,6% | 14,4% -> 12,7% | 1,54 -> 1,52 |
| 2025 | -1,9% | -1,7% | 6,4% -> 5,7% | -0,25 -> -0,26 |
| 2026 | +4,4% | +3,5% | 3,5% -> 3,0% | 0,62 -> 0,60 |

Drawdown turun karena posisinya lebih kecil, bukan karena prediksinya memilih waktu yang lebih baik.
Karena itu `DL_SIZING` bawaannya `false`.

Syarat kelayakan mula-mula hanya memakai 2024. Setelah pelatihan pertama syaratnya diperketat menjadi
harus lolos di 2023 dan 2024, karena model arah sempat lolos padahal gagal di tahun lain.

## Menjalankan

Butuh Python 3.10-3.13 dan candle di `../data/candles`.

```bash
python3 -m venv .venv
.venv/bin/pip install -r requirements.txt
.venv/bin/python train.py       # beberapa menit, menyimpan ke model/
.venv/bin/python app.py         # http://127.0.0.1:8000, ganti dengan DL_PORT
.venv/bin/python -m unittest
```

Lalu isi `DL_URL=http://127.0.0.1:8000` di `.env` bot.

`GET /health` menampilkan versi dan laporan model. `POST /v1/predict` menerima
`{"candles": [[time, open, high, low, close, volume], ...]}` minimal 1260 candle tertutup.
