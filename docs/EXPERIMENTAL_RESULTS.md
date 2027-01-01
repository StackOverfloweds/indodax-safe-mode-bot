# Hasil percobaan penguatan agen

Semua percobaan berjalan offline dan tidak mengubah bot. Alatnya `prediction_service/lab.py` dan `forecast_lab.py`; alasan
dan rumus tiap ide ada di [RL_RESEARCH.md](RL_RESEARCH.md).

**Ringkasan: 14 ide untuk agen dan 2 model perkiraan diuji, tidak ada yang dipasang.** VIX paling dekat dan menjadi kandidat
utama pada uji berjalan 2027.

## Kondisi pasar sebagai fitur agen

Cara uji dan syarat lolosnya sama dengan [enam ide pertama](#1-januari-2027-enam-ide-tidak-ada-yang-lolos). Nilai luar hanya
dipakai setelah benar-benar terbit. Rata-rata 6 ulangan:

| Fitur tambahan | Sharpe 2021-22 | Drawdown 2021-22 | Sharpe 2023-24 | Drawdown 2023-24 | Hasil 2023-24 | Menang | Lolos |
|---|---|---|---|---|---|---|---|
| e0, tanpa tambahan | 0,69 | 26,2% | 1,32 | 17,2% | +80,8% | | |
| vix: indeks ketakutan saham AS | 0,99 | 15,0% | 1,49 | 10,0% | +43,9% | 5/6 | **ya** |
| tetangga: Bitcoin dan koin lain | 0,97 | 20,4% | 1,54 | 19,2% | +106,6% | 5/6 | tidak |
| premi: harga Indodax dibanding dunia | 0,81 | 17,1% | 1,44 | 13,3% | +72,3% | 3/6 | tidak |
| funding: biaya posisi berjangka Bitcoin | 0,68 | 22,3% | 1,39 | 12,4% | +56,1% | 4/6 | tidak |
| takut: indeks fear and greed | 1,05 | 17,7% | 1,25 | 22,6% | +86,5% | 1/6 | tidak |
| nasdaq | 1,25 | 15,7% | 1,03 | 17,6% | +45,4% | 1/6 | tidak |
| euro: kurs EUR/USD | 0,02 | 21,6% | 1,61 | 18,7% | +97,3% | 6/6 | tidak |
| ramal: perkiraan peluang sebagai fitur | 0,35 | 24,7% | 1,15 | 20,3% | +65,4% | 1/6 | tidak |
| *strategi tren* | *1,53* | *9,7%* | *1,38* | *12,2%* | *+59,1%* | | |

`euro` menang 6 dari 6 di satu periode dan hampir nol di periode lain. Itulah alasan kedua periode wajib lolos.

### Ujian kedua untuk VIX

Dari 14 ide, satu bisa lolos karena kebetulan. Karena itu dua syarat tambahan di-commit sebelum dijalankan:

| Ujian | Hasil | Lolos |
|---|---|---|
| Syarat yang sama dengan bilangan acak baru (6-11) | Sharpe 0,64 menjadi 0,72 dan 1,28 menjadi 1,52; menang 6/6 | ya |
| Mengungguli ketiga VIX palsu, yaitu VIX yang tanggalnya digeser | asli 0,97 dan 1,48; palsu 0,86 dan 1,23; 0,86 dan 1,40; **0,71 dan 1,79** | **tidak** |

Satu VIX palsu sedikit lebih baik dari yang asli. Jadi belum terbukti bahwa informasi VIX yang membantu; bisa saja cukup
karena ada fitur lambat yang membuat agen lebih jarang membeli. VIX tidak dipasang.

## LightGBM dibanding jaringan peluang

Keduanya maju minggu demi minggu dengan jalur yang sama, 3 ulangan. *Kemampuan* adalah persen lebih baik dari menebak
rata-rata. Syarat mengganti: kemampuan rata-rata 4 jam, 1 hari, dan 7 hari naik minimal 0,5 poin dan arah tidak turun, di
kedua periode.

| Jangka | Periode | Jaringan sekarang | LightGBM | LightGBM + data dunia |
|---|---|---|---|---|
| 4 jam | 2021-22 | 5,0%, arah 0,519 | 5,4%, arah 0,541 | 4,6%, arah 0,530 |
| 4 jam | 2023-24 | 7,5%, arah 0,520 | 7,8%, arah 0,545 | 7,4%, arah 0,543 |
| 1 hari | 2021-22 | 0,6%, arah 0,526 | 0,7%, arah 0,533 | 0,2%, arah 0,534 |
| 1 hari | 2023-24 | 2,0%, arah 0,519 | 2,1%, arah 0,519 | 1,3%, arah 0,515 |
| 7 hari | 2021-22 | -0,4%, arah 0,532 | -0,4%, arah 0,540 | -0,8%, arah 0,501 |
| 7 hari | 2023-24 | -0,8%, arah 0,464 | -0,7%, arah 0,460 | -0,8%, arah 0,482 |

LightGBM sedikit lebih baik untuk 4 jam, tetapi kenaikannya di bawah syarat. Perkiraan 7 dan 30 hari tetap tidak berguna
dengan model apa pun. Model yang lebih besar (LSTM, TFT, N-BEATS) tidak dicoba: model GRU yang sudah ada tidak bisa
memperkirakan arah, dan server hanya punya satu inti CPU.

## Jeda setelah rugi

`MAX_LOSS_STREAK=4` dan `MAX_DRAWDOWN_PERCENT=15` dengan jeda 7 hari, diuji pada strategi tren dengan saldo Rp101.252 dan
Rp1.000.000 di kedua periode. Hasil dan drawdown hampir tidak berubah (paling banyak satu transaksi berbeda), karena strategi
tren jarang membeli. Batas ini pengaman untuk keadaan yang belum pernah terjadi, bukan penambah untung.

## Uji berjalan 2027

Kandidatnya dikunci pada 1 Januari 2027, jadi candle sesudahnya adalah ujian yang benar-benar bersih. Yang dibandingkan: agen
sekarang, `yakin`, `jera`, `vix`, `tetangga`, dan strategi tren. Kandidat utamanya `vix`.

Server mengerjakannya sendiri lewat `safe-mode-maju.timer` dan mengirim hasilnya ke Telegram:

- laporan pertama Jumat 15 Januari 2027 sekitar 09.00 WITA, lalu setiap Jumat;
- bila gagal, dicoba lagi besoknya dan gangguannya diberitahukan; bila prosesnya mati, bot memberi tahu laporannya tidak datang;
- prioritasnya paling rendah dan memorinya dibatasi, sehingga bot didahulukan;
- **tidak ada kandidat yang dipasang otomatis.**

Hasilnya mulai disimpulkan setelah 26 minggu, sekitar Juli 2027. Syaratnya ditetapkan sebelum ada hasil: Sharpe minimal 0,10 di
atas agen sekarang dan tidak kalah dari strategi tren, drawdown tidak lebih besar dari agen sekarang, untung, dan menang di
ketiga ulangan. Enam bulan tetap singkat, jadi yang lolos baru layak ditinjau, bukan langsung dipakai.

Hasil belajar tiap kandidat ada di `data/maju/otak` dan riwayat mingguannya di `data/maju/riwayat.jsonl`. Untuk menjalankannya
sendiri di komputer: `make maju`.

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

Tidak ada yang lolos.

## Batasan

- Beberapa ide diuji pada periode yang sama, jadi satu ide yang lolos tipis bisa saja kebetulan.
- Data 2025-2026 sudah terpakai saat memilih agen dan tidak dimuat di sini. Bukti yang bersih hanya dari simulasi berjalan
  mulai 2027.
- Koin dipilih dari yang likuid sekarang; pesanan dianggap selalu terisi penuh.

## Mengulang

```bash
make data
cd prediction_service
.venv/bin/python world.py ../data
for s in 0 1 2 3 4 5; do for v in e0 stop laju bobot gamma tetangga nasdaq vix euro takut funding premi ramal; do echo "$v $s"; done; done \
  | nice xargs -P 10 -L 1 sh -c '.venv/bin/python lab.py run $0 $1 hasil'   # sekitar 50 menit di 16 inti
.venv/bin/python lab.py report hasil
```

`yakin` dan `jera` memakai hasil belajar `e0`, jadi ikut dinilai saat `e0` dijalankan.
