# Strategi dan backtest

```bash
make backtest DAYS=365
bin/backtest -from 2025-01-01 -to 2026-01-01 -trades
```

Hanya memakai data publik dan tidak pernah memasang order, apa pun isi `.env`. Candle disimpan di
`data/candles`, jadi unduhan pertama untuk rentang panjang butuh satu sampai dua menit dan
selanjutnya cepat.

## Mengapa strategi lama diganti

Strategi lama (EMA/MACD/RSI, TP 7%, SL 4%) rugi pada 10 dari 10 koin, baik sebelum 2025 maupun
sesudahnya. Dua penyebab utamanya: terlalu sering transaksi sehingga biaya menumpuk, dan TP 7%
memotong keuntungan besar yang justru menutup kerugian-kerugian kecil.

## Cara memilih

Data: candle 4 jam BTC, ETH, XRP, DOGE, BNB, ADA, LTC, SOL, TRX, LINK sejak 2019. Data dibagi
sebelum strategi dibandingkan:

| Bagian | Dipakai untuk |
|---|---|
| sampai 2024 | Memilih strategi dan parameter |
| 2025 | Konfirmasi |
| 2026 | Ujian akhir, dibuka sekali setelah pilihan dikunci |

Semua varian pengikut tren yang dicoba (18 breakout dan 6 persilangan EMA) untung di 9-10 dari 10
koin pada data pemilihan. Yang dipakai adalah titik tengahnya, bukan angka terbaiknya.

## Hasil

Portofolio 10 koin, modal dibagi rata, biaya taker 0,2%, slippage 0,1%, pajak jual 0,21%.

| Periode | Strategi | Beli dan tahan | Drawdown strategi | Trade |
|---|---|---|---|---|
| 2020-2024 (data pemilihan) | +307,9% | +3.580% | 11,9% | 198 |
| 2025 | **-1,9%** | -20,0% | 6,4% | 40 |
| 2026 | **+4,4%** | -41,2% | 3,5% | 23 |

Yang bisa disimpulkan:

- Strategi ini menahan kerugian jauh lebih baik daripada menahan koin saat pasar turun.
- **Belum ada bukti bahwa strategi ini untung di masa depan.** Dua tahun terakhir hasilnya mendekati
  nol, dan jumlah trade-nya terlalu sedikit untuk disimpulkan.
- Saat pasar naik kuat, hasilnya jauh di bawah beli dan tahan.
- Koin dipilih dari yang likuid sekarang, sehingga hasil masa lalu cenderung terlihat lebih bagus.

Data 2025-2026 sudah terpakai. Perubahan strategi berikutnya harus dinilai pada data baru, misalnya
simulasi berjalan mulai 2027.

## Semua koin

Pada 29 Desember 2026 strategi yang sama diuji di 392 koin rupiah yang riwayatnya cukup, sebagai satu
dompet dengan nilai beli minimal Rp50.000. Angkanya rata-rata hasil per 6 bulan dari 10 periode yang
saling tumpang tindih, Januari 2025 sampai Desember 2026. Slippage 0,1% sampai 1,5% menurut keramaian koin.

| Koin yang boleh dibeli | Modal Rp50 ribu | Rp100 ribu | Rp250 ribu | Rp1 juta |
|---|---|---|---|---|
| 10 koin utama | -4,7% | +1,7% | +2,2% | -0,3% |
| Semua koin | -14,1% | -41,1% | -61,5% | -57,1% |
| **Utama + ramai (Rp500 jt/hari), stop maks 15%** | -1,3% | +2,1% | 0,0% | -1,1% |
| Utama + ramai (Rp500 jt/hari), stop maks 20% | -10,4% | -7,5% | -4,9% | -3,3% |

- Membeli semua koin merugi besar. Karena itu bot memakai saringan pada baris ketiga.
- **Koin tambahan tidak terbukti menambah untung.** Hasilnya setara dengan 10 koin utama; bedanya masih
  dalam batas kebetulan, dan saringannya dipilih dari data yang sama.
- Dengan modal Rp50 ribu hanya ada sekitar 2 trade per 6 bulan, dan periode terburuknya -26,7%.
- Koin yang sudah dihapus bursa tidak ikut diuji, sehingga hasil sebenarnya cenderung lebih buruk.
- Pengujian ini memakai simulasi terpisah, bukan `make backtest`, yang menguji tiap koin dengan modal sendiri.

## Asumsi backtest

- Sinyal dinilai saat candle tutup, dieksekusi pada pembukaan candle berikutnya.
- Bila stop dan take profit tersentuh dalam satu candle, stop yang dihitung.
- Order selalu terisi penuh; kedalaman pasar diabaikan.
