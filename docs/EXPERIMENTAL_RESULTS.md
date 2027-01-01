# Hasil percobaan penguatan agen

Semua percobaan berjalan offline dan tidak mengubah bot. Alatnya `prediction_service/lab.py`; alasan dan rumus tiap
ide ada di [RL_RESEARCH.md](RL_RESEARCH.md).

## 1 Januari 2027: enam ide, tidak ada yang lolos

**Cara uji.** Belajar awal sampai akhir 2020, lalu maju minggu demi minggu sampai akhir 2024: putuskan, catat, baru
belajar. 10 koin utama, biaya dan pajak dihitung, 6 ulangan dengan bilangan acak yang berpasangan dengan `e0` (agen
sekarang). Setiap ide diuji sendiri terhadap `e0`, bukan ditumpuk.

**Syarat lolos**, di-commit sebelum percobaan dijalankan:

- 2023-2024: Sharpe naik minimal 0,10, drawdown tidak lebih besar, dan menang di minimal 5 dari 6 ulangan;
- 2021-2022: Sharpe dan drawdown tidak lebih buruk.

Rata-rata 6 ulangan (strategi tren tidak memakai bilangan acak, jadi satu kali saja):

| Ide | Sharpe 2021-22 | Drawdown 2021-22 | Sharpe 2023-24 | Drawdown 2023-24 | Hasil 2023-24 | Menang | Lolos |
|---|---|---|---|---|---|---|---|
| e0, agen sekarang | 0,69 | 26,2% | 1,32 | 17,2% | +80,8% | | |
| laju: laju belajar adaptif | 0,62 | 25,3% | 1,33 | 17,5% | +81,3% | 3/6 | tidak |
| gamma: diskonto dinamis | 0,65 | 25,0% | 1,33 | 17,4% | +81,2% | 2/6 | tidak |
| yakin: 80% jaringan harus setuju | 0,80 | 22,5% | 1,16 | 16,4% | +56,6% | 2/6 | tidak |
| bobot: bobot fitur dinamis | 0,77 | 25,2% | 1,09 | 17,7% | +56,7% | 0/6 | tidak |
| jera: memori kegagalan dan pemulihan | 0,96 | 23,4% | 1,04 | 14,4% | +44,2% | 0/6 | tidak |
| stop: stop loss ikut dipelajari | 1,01 | 9,2% | 0,66 | 2,5% | +3,3% | 0/6 | tidak |
| *strategi tren* | *1,53* | *9,7%* | *1,38* | *12,2%* | *+59,1%* | | |

Yang bisa disimpulkan:

- `laju` dan `gamma` hampir tidak mengubah apa pun.
- `jera`, `yakin`, dan `stop` membuat agen lebih berhati-hati. Itu membantu di 2021-2022 yang mencakup masa pasar jatuh,
  tetapi membuang terlalu banyak untung di 2023-2024.
- `stop` hampir berhenti membeli. Penyebab yang mungkin: nilainya dihitung untuk posisi yang baru dibeli, sehingga posisi
  lama yang sudah untung ikut dinilai berisiko. Versi yang benar membutuhkan jarak ke stop sebagai bagian keadaan.
- **Strategi tren lebih baik dari agen di kedua periode**, terutama 2021-2022.

### Satu dompet seperti bot

Jumlah koin mengikuti saldo, nilai beli minimal Rp50.000, dan batas rugi harian 5%. Setiap periode dimulai dari saldo awal.

| Saldo awal | Strategi | Drawdown 2021-22 | Drawdown 2023-24 | Sharpe 2021-22 | Sharpe 2023-24 |
|---|---|---|---|---|---|
| Rp101.252 | tren | 33,8% | 30,6% | 1,84 | 0,71 |
| Rp101.252 | agen | 49,4% | 40,4% | 1,03 | 1,20 |
| Rp1.000.000 | tren | 12,6% | 14,7% | 1,38 | 1,44 |
| Rp1.000.000 | agen | 28,6% | 18,3% | 0,70 | 1,36 |

- **Saldo sekitar Rp100 ribu membuat penurunan terdalam kira-kira 2-3 kali lipat** untuk strategi tren, karena hanya dua
  koin yang muat dan tiap pembelian dinaikkan ke Rp50.000.
- Membatasi rugi per pembelian ke 5% saldo tidak mengubah drawdown strategi tren, dan hasilnya campuran untuk agen. Tidak
  dipakai.
- Saldo kecil hanya memuat sedikit transaksi (tren: 37 dan 32), jadi hasil untungnya sangat bergantung pada kebetulan.

### Percobaan pendahuluan

Dengan belajar awal sampai akhir 2022 dan dinilai di 2023-2024 saja, 6 ulangan. Skripnya sementara dan tidak disimpan.

| Ide | Sharpe | Drawdown | Menang |
|---|---|---|---|
| agen sekarang | 1,60 | 15,9% | |
| keadaan koin lain dan Bitcoin sebagai fitur | 1,68 | 16,3% | 5/6 |
| data terbaru diberi bobot lebih | 1,61 | 15,3% | 3/6 |
| gerak tidak biasa lebih sering dipelajari | 1,36 | 20,8% | 0/6 |
| Nasdaq, VIX, EUR/USD, indeks fear and greed | 1,09 | 12,3% | 0/6 |

Tidak ada yang lolos. Keadaan koin lain paling mendekati dan belum diuji di 2021-2022.

## Batasan

- Beberapa ide diuji pada periode yang sama, jadi satu ide yang lolos tipis bisa saja kebetulan.
- Data 2025-2026 sudah terpakai saat memilih agen dan tidak dimuat di sini. Bukti yang bersih hanya dari simulasi berjalan
  mulai 2027.
- Koin dipilih dari yang likuid sekarang; pesanan dianggap selalu terisi penuh.

## Mengulang

```bash
make data
cd prediction_service
for s in 0 1 2 3 4 5; do for v in e0 stop laju bobot gamma; do echo "$v $s"; done; done \
  | nice xargs -P 10 -L 1 sh -c '.venv/bin/python lab.py run $0 $1 hasil'   # sekitar 20 menit di 16 inti
.venv/bin/python lab.py report hasil
```

`yakin` dan `jera` memakai hasil belajar `e0`, jadi ikut dinilai saat `e0` dijalankan.
