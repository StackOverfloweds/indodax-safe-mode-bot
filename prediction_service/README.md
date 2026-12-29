# Layanan agen dan prediksi

Tiga bagian yang berdiri sendiri:

- **Agen reinforcement learning** memutuskan kapan membeli, menahan, dan menjual, dan terus belajar.
- **Peringkat peluang** memperkirakan untung atau rugi tiap koin dari 15 menit sampai 30 hari.
- **Model prediksi gejolak** (GRU) hanya memberi informasi; lihat [bagian bawah](#model-prediksi-gejolak).

## Agen

| | |
|---|---|
| Yang dilihat | 16 ukuran dari candle 4 jam: gerak 1 sampai 90 hari, tren 200 hari, posisi di rentang harga, gejolak, volume |
| Tindakan | Memegang koin atau tidak, dinilai setiap candle tutup |
| Imbalan | Untung atau rugi dalam satuan ATR, dikurangi biaya, slippage, dan pajak |
| Algoritma | Double Q-learning dengan 10 jaringan kecil; keputusan diambil dari rata-ratanya |

Agen membeli bila perkiraan keuntungan memegang melebihi biaya beli, dan menjual bila perkiraan
ruginya melebihi biaya jual. **Stop loss, ukuran posisi, jumlah koin, dan batas rugi harian tetap
ditentukan bot Go**, dan agen hanya memutuskan koin di `TRADING_PAIRS`.

### Cara belajar

1. Pelatihan awal memakai riwayat sampai akhir 2022.
2. Setelah itu agen maju minggu demi minggu: **memutuskan dulu, keputusannya dicatat, baru belajar.**
   Jadi seluruh rapornya berasal dari data yang belum pernah dilihatnya.
3. Saat layanan berjalan, langkah yang sama diteruskan dengan candle baru yang dikumpulkan bot.

Agen belajar seminggu sekali dari seluruh riwayat, bukan setiap hari dari data terbaru. Pada data
2022-2024, belajar cepat dari data terbaru **memperburuk hasil di 12 dari 12 percobaan**: agen
melupakan pelajaran lama.

### Hasil

Portofolio 10 koin dengan stop loss dan ukuran posisi bot, setelah biaya. Pengaturan dipilih dari data
sampai 2024; 2025-2026 dibuka sekali setelah pengaturan dan syarat kelulusan dikunci.

| Tahun | Agen | Strategi tren | Drawdown agen | Drawdown tren |
|---|---|---|---|---|
| 2023 | +29,4% | +22,1% | 9,1% | 8,6% |
| 2024 | +31,9% | +37,2% | 15,9% | 14,4% |
| 2025 | -1,7% | -1,9% | 10,7% | 6,4% |
| 2026 | +7,8% | +3,9% | 10,3% | 3,5% |
| **2025-2026** | **+7,7%** | +2,0% | **14,8%** | 6,9% |

- Agen sedikit lebih untung, tetapi risikonya sekitar dua kali lipat. Belum bisa disebut lebih baik.
- Hasilnya berubah cukup besar bila pelatihan diulang dengan bilangan acak lain.
- Koin dipilih dari yang likuid sekarang, sehingga hasil masa lalu cenderung terlihat lebih bagus.

### Syarat mode live

Agen baru boleh memutuskan dengan uang sungguhan bila, pada catatan dua tahun terakhir, ia untung di
masing-masing tahun **dan** Sharpe-nya tidak kalah dari strategi tren. Saat ini **belum lulus**, karena
masih rugi di tahun pertama. Syarat dihitung ulang setiap kali agen belajar; izinnya juga bisa dicabut.

### Bila ada gangguan

- Stop loss diperiksa sebelum agen ditanya, sehingga tidak pernah menunggu.
- Agen tidak menjawab 10 menit setelah candle tutup: bot kembali ke strategi tren.
- Belajar gagal atau datanya terpotong: agen lama tetap dipakai dan izin mode live dicabut.

## Peringkat peluang

Untuk setiap koin dan jangka waktu, layanan memperkirakan peluang **untung** (naik melebihi biaya beli dan
jual, 0,81%), **rugi** (turun sejauh itu juga), atau **datar**. Jangka 15 menit dan 1 jam memakai candle
15 menit dan belajar setiap hari; sisanya memakai candle 4 jam dan belajar setiap minggu.

Setiap perkiraan dicatat sebelum kejadiannya. Jangka waktu yang catatannya buruk otomatis ditarik ke
rata-rata kejadian, sehingga angkanya tidak berpura-pura tahu.

| Jangka waktu | Lebih baik dari menebak rata-rata | Arah (0,5 = acak) | Bisa dipakai |
|---|---|---|---|
| 15 menit | +11,6% | 0,521 | Besar gerakan saja |
| 1 jam | +6,0% | 0,495 | Besar gerakan saja |
| 4 jam | +6,4% | 0,533 | Besar gerakan, arah sedikit |
| 1 hari | +2,6% | 0,538 | Besar gerakan, arah sedikit |
| 7 hari | -0,7% | 0,512 | Tidak |
| 30 hari | -5,3% | 0,331 | Tidak |

Peluang 1 hari yang tinggi cenderung berlebihan: pada sepersepuluh perkiraan teratas, layanan menyebut 49%
dan yang benar-benar untung 43%.

Dampaknya bila dipakai pada 10 koin utama dengan keputusan beli dan jual dari agen:

- **Urutan beli menurut peluang 1 hari** (dipakai bot): setara atau sedikit lebih baik dari urutan daftar,
  tetapi selisihnya masih dalam rentang urutan acak. Hanya berpengaruh bila jatah koin sedikit.
- **Hanya membeli bila peluang untung lebih besar dari rugi** (tidak dipakai): tidak konsisten.
  Pada 2023-2024 hasilnya turun atau sama, pada 2025-2026 kadang lebih baik.
- **Nilai beli mengikuti peluang** (tidak dipakai): dari 36 percobaan, 30 menghasilkan Sharpe lebih rendah daripada
  jatah tetap, dan umumnya kalah dari pengali yang diacak.
- **Agen memilih dari semua koin yang lolos saringan** (tidak dipakai): lebih buruk dari 10 koin utama di
  10 dari 12 perbandingan pada 2025-2026.

## Menjalankan

Dari folder utama repo (butuh Python 3.11-3.13 atau `uv`):

```bash
make setup-dl
make train-rl  # mengunduh candle lalu melatih agen, sekitar 5 menit
make train-forecast  # peringkat peluang; pertama kali sekitar 15 menit
make restart   # menjalankan layanan ini bersama bot dan mengisi DL_URL
```

`RL_MODE=watch` membuat agen hanya menampilkan pendapatnya. Pemindai koin (`SCAN_COINS`) harus menyala
agar agen mendapat candle baru.

| Alamat | Guna |
|---|---|
| `GET /health` | Keadaan layanan |
| `POST /v1/decide` | Keputusan agen beserta alasannya |
| `GET /v1/agent` | Rapor dan perkembangan belajar |
| `GET /v1/forecast?pairs=btc_idr,eth_idr` | Peluang tiap koin dan rapornya |
| `POST /v1/predict` | Prediksi gejolak |

Kedua `POST` menerima `{"candles": [[time, open, high, low, close, volume], ...]}` minimal 1260 candle tertutup.

## Model prediksi gejolak

Model GRU + Conv1D (rata-rata tiga model) yang membaca 60 candle 4 jam terakhir dan memperkirakan:

| Keluaran | Arti | Dipakai bot |
|---|---|---|
| `vol_change` | Volatilitas 7 hari ke depan dibanding sekarang | Ditampilkan; mengecilkan posisi bila `DL_SIZING=true` |
| `prob_up` | Peluang harga naik dalam 7 hari | Hanya ditampilkan |

Prediksi tidak pernah memicu beli atau jual, dan tidak pernah memengaruhi stop loss.

### Hasil prediksi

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

### Melatih

```bash
make data
make train     # beberapa menit, menyimpan ke prediction_service/model
```
