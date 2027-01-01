# Indodax Safe Mode Bot

Bot trading spot otomatis untuk Indodax, ditulis dalam Go. Mengutamakan pengamanan modal:
posisi dan order selalu bisa dicocokkan ulang setelah gangguan, dan mode bawaannya simulasi.

> **Strategi belum terbukti menghasilkan untung.** Di data yang tidak dipakai saat menyetel hasilnya
> -1,9% (2025) dan +4,4% (2026); lihat [docs/strategi.md](docs/strategi.md). Gunakan mode simulasi.
> Trading kripto berisiko; keputusan memakai uang sungguhan ada pada Anda.

## Menjalankan

Butuh Go 1.23.7 ke atas dan `make` (Linux atau macOS).

```bash
git clone https://github.com/StackOverfloweds/indodax-safe-mode-bot.git
cd indodax-safe-mode-bot
make setup     # membuat .env mode simulasi dan build
make start     # berjalan di latar belakang
make status
make logs
make stop      # membatalkan order beli yang belum terisi, lalu berhenti
```

`make paper` memaksa mode simulasi apa pun isi `.env`. Daftar lengkap: `make`.

Mode simulasi memakai harga pasar asli dengan saldo dan order virtual, tanpa API key.

Bila `API_KEY` dan `API_SECRET` diisi, dashboard juga menampilkan saldo akun Indodax asli. Bot hanya
membacanya tiap menit; selama simulasi tidak ada order yang dikirim. Pakai key
[Trade API v2](https://indodax.com/trade_api) dengan izin Reading saja.

### Mode live

Memasang order dengan uang sungguhan. Isi `API_KEY` dan `API_SECRET`, pilih mode ini dari dashboard, lalu
ketik `SAYA PAHAM RESIKONYA`. Jangan aktifkan
izin withdraw pada API key. Key-nya dari
[Trade API v2](https://indodax.com/trade_api) dengan izin Reading dan Spot Trading; key API lama tidak berlaku.

### Ganti mode dari dashboard

| Mode | Perilaku |
|---|---|
| Pantau | Menilai pasar tanpa membeli. Memakai catatan simulasi; posisi simulasi yang ada tetap dijaga |
| Simulasi | Membeli dan menjual dengan saldo virtual |
| Uang sungguhan | Memasang order asli di Indodax |

- Mode uang sungguhan butuh API key yang terbukti bisa trading dan kalimat konfirmasi yang diketik. `LIVE_CONFIRM` di
  `.env` hanya dipakai bila bot langsung dimulai dengan `DRY_RUN=false`.
- Mode uang sungguhan tidak bisa ditinggalkan selama bot masih punya posisi atau order, karena stop loss dijaga bot.
- **Pilihan bertahan setelah restart**, termasuk uang sungguhan. `DRY_RUN` hanya menentukan mode awal; mengubahnya
  di `.env` membatalkan pilihan dari dashboard. `make paper` selalu simulasi.

Semua pengaturan dijelaskan di [.env.example](.env.example).

## Cara kerja

Strateginya mengikuti tren pada candle 4 jam di sepuluh koin likuid, ditambah koin lain yang lolos [pemindai](#pemindai-semua-koin). Setiap beberapa detik, untuk tiap pair:

1. Baca harga, cocokkan order yang sedang berjalan, baca saldo.
2. **Punya posisi:** jual dengan market sell bila harga menyentuh stop loss, atau tren berakhir.
3. **Tidak punya posisi:** beli bila muncul sinyal beli baru.

| Keputusan | Syarat |
|---|---|
| Beli | Candle tutup di atas harga tertinggi 30 hari dan di atas rata-rata 200 hari |
| Jual (tren berakhir) | Candle tutup di bawah harga terendah 10 hari |
| Stop loss | 5 kali ATR (rentang gerak rata-rata) di bawah harga beli |

Modal dibagi rata menurut jumlah koin yang boleh dipegang: paling banyak 10, dan setiap jatah minimal
Rp50.000 (modal Rp250.000 berarti 5 koin). Ukuran posisi dihitung agar stop loss merugikan sekitar 4%
dari jatah koin itu, tetapi tidak pernah di bawah Rp50.000; koin yang lebih bergejolak dibeli lebih sedikit. Sinyal jarang muncul: beberapa kali per koin per tahun.

### Pemindai semua koin

Bot menilai semua koin rupiah di Indodax dengan strategi yang sama, setiap candle 4 jam tutup. Koin di
luar daftar utama hanya boleh dibeli bila **semua** syarat ini terpenuhi:

- transaksi minimal Rp500 juta per hari (median 30 hari),
- jarak stop loss paling jauh 15% dari harga,
- selisih harga beli dan jual paling lebar 1%,
- riwayat harga minimal 200 hari dan pasarnya tidak dihentikan bursa.

Saringan ini penting: tanpanya strategi yang sama rugi besar, lihat [docs/strategi.md](docs/strategi.md#semua-koin).
`SCAN_COINS=watch` membuat bot hanya menampilkan (selalu begitu selama `RL_CONSENT=true` dan agen berjalan), `off` mematikannya. Pemindaian pertama butuh belasan menit.

### Pengaman

- Kegagalan API tidak pernah mengubah catatan posisi.
- Setiap order punya ID unik yang disimpan sebelum dikirim, sehingga tidak terkirim dua kali.
- Bot hanya menjual koin yang dibelinya sendiri.
- Pembelian baru berhenti bila rugi terealisasi hari itu (WIB) mencapai `MAX_DAILY_LOSS_PERCENT`.
- Opsional: jeda pembelian setelah rugi beruntun atau drawdown (`MAX_LOSS_STREAK`, `MAX_DRAWDOWN_PERCENT`), dan batas
  selisih harga (`MAX_SPREAD_PERCENT`). Bawaannya mati.
- Sinyal jual yang muncul saat bot mati tetap dijalankan begitu bot hidup lagi.
- Permintaan ke bursa dijaga jauh di bawah batasnya; lihat [Batas permintaan](#batas-permintaan-indodax).
- Lonjakan harga di atas 10% harus terlihat dua kali sebelum dipercaya.

### Batas permintaan Indodax

Indodax mengizinkan 180 permintaan per menit untuk satu IP dan memblokir pelanggar sekitar 30 menit.
Selama diblokir bot tidak bisa membaca harga, **jadi stop loss tidak terpantau.** Pencegahannya:

- Harga semua pair diambil dalam satu permintaan. Pemakaian normal sekitar 7 permintaan per menit.
- Pemindai koin menunggu giliran di jatah yang sama, dan candle disimpan di `data/candles` agar tidak diunduh ulang.
- Bot, backtest, dan `make data` berbagi satu jatah, maksimal 100 per menit, lewat `data/ratelimit`.
- Bila tetap terblokir, bot berhenti meminta sampai waktunya habis (juga setelah restart), mengirim satu
  pemberitahuan, lalu melanjutkan dengan laju separuh selama satu jam.

Jatah ini berlaku per folder `data`. Program lain, browser, atau salinan bot di folder lain dengan IP
yang sama tidak ikut terhitung.

### Batasan

- **Stop loss dipantau bot, bukan dipasang di bursa. Saat bot mati, posisi tidak terlindungi.**
- Stop loss dieksekusi sebagai market sell, jadi harga jual bisa lebih buruk dari batasnya.
- Simulasi selalu mengisi order secara penuh dan mengabaikan kedalaman pasar.

## Agen yang belajar sendiri (opsional)

[prediction_service](prediction_service/README.md) menjalankan agen reinforcement learning. Agen menilai
sendiri kapan membeli, menahan, dan menjual koin utama, lalu belajar dari akibatnya setiap minggu.

```bash
make setup-dl  # Python dan pustakanya
make train-rl  # unduh riwayat dan latih agen, sekitar 5 menit
make restart
```

- **Simulasi:** keputusan agen langsung dijalankan (`RL_MODE=decide`).
- **Live:** agen baru memutuskan sendiri bila lulus syarat. Saat ini belum, jadi sinyal beli dan jual datang dari
  strategi tren, tetapi **setiap pembelian wajib disetujui agen** (`RL_CONSENT=true`). Agen yang tidak menjawab
  dianggap menolak, dan koin di luar daftar utama hanya dipantau. Stop loss dan penjualan tidak menunggu agen.
- Pada 2023-2026 syarat persetujuan ini menghasilkan +60,7% dibanding +74,5% tanpa persetujuan; pada dua tahun terakhir
  +1,7% dibanding +2,0%. Dipilih agar tidak ada pembelian yang belum dinilai agen, bukan karena hasilnya lebih baik.
- Stop loss, ukuran posisi, jumlah koin, dan batas rugi harian selalu ditentukan bot, bukan agen.
- Pada 2025-2026 agen menghasilkan +7,7% dibanding +2,0% dari strategi tren, tetapi penurunan
  terdalamnya 14,8% dibanding 6,9%. Belum terbukti lebih baik.
- Empat belas penguatan agen sudah diuji dan belum ada yang dipasang: [hasil percobaan](docs/EXPERIMENTAL_RESULTS.md).

### Bila server mati

Hasil belajar disimpan di disk setiap selesai belajar. Saat menyala lagi, agen memuatnya, bot mengunduh
candle yang terlewat, lalu agen mengejar pelajarannya. Deploy otomatis juga memasang dua layanan:

- `safe-mode-cadangan.timer` menyalin model dan riwayat candle setiap hari ke `cadangan-belajar/`
  (lima terakhir disimpan), hanya bila semuanya utuh.
- `safe-mode-pulihkan.service` berjalan sebelum bot dan agen, lalu mengganti file yang hilang atau rusak.

Cadangannya ada di disk yang sama, jadi tidak melindungi dari disk rusak. Di komputer sendiri:
`make cadangan` dan `make pulihkan`.

### Peringkat peluang koin

`make train-forecast` menambah perkiraan peluang untung, datar, dan rugi setiap koin untuk 15 menit
sampai 30 hari ke depan. Setiap perkiraan dinilai setelah waktunya lewat, lalu dipelajari.

- Bila jatah koin terbatas, koin utama dengan peluang 1 hari tertinggi dibeli lebih dulu.
- Peringkat tidak pernah memicu beli atau jual.
- **Yang bisa diperkirakan terutama besar gerakannya. Arahnya hampir tidak lebih baik dari tebakan**, dan
  perkiraan 7 serta 30 hari tidak terbukti sama sekali. Rapornya ada di
  [prediction_service](prediction_service/README.md#peringkat-peluang).

Model prediksi gejolak (`make train`) tetap tersedia sebagai informasi tambahan.

## Notifikasi Telegram (opsional)

1. Buat bot lewat [@BotFather](https://t.me/BotFather), buka bot itu, lalu tekan **Start**.
2. Isi `TELEGRAM_BOT_TOKEN` dan `TELEGRAM_CHAT_ID` di `.env`, lalu coba: `bin/bot -tes-notifikasi`.
3. Mulai ulang bot.

Pesan dikirim saat koin terbeli atau terjual, ada masalah, mode berganti, dan bot menyala atau berhenti.
Telegram yang tidak menjawab tidak menghambat trading. Di server, `safe-mode-pantau.timer` memeriksa bot setiap dua
menit dari luar prosesnya dan memberi tahu bila bot mati atau macet, atau server baru menyala lagi.

**Laporan per jam** (tanpa bunyi, `HOURLY_REPORT=false` untuk mematikan) berisi perkembangan belajar, perkiraan satu jam
ke depan, dan hasil perkiraan sebelumnya. Tiap jam model mendapat hadiah bila arah lebih banyak koin yang benar, atau
hukuman bila lebih banyak yang salah: 10 poin per koin selisihnya, jadi tebakan acak rata-rata 0 poin. Poin ini hanya
rapor di pesan; pelatihan model memakai penilaiannya sendiri. Perkiraan ini tidak memicu beli atau jual. Sampai Desember
2026 arahnya belum lebih baik dari tebakan acak, sedangkan peluang gerak besarnya cukup sesuai kenyataan.

**Berita ramai** di laporan itu berasal dari `safe-mode-berita.timer`, yang setiap 30 menit membaca judul dari The Block,
Cointelegraph, Decrypt, Federal Reserve, dan SEC. Judul dikelompokkan dan diberi skor menurut lonjakan, jumlah sumber,
kebaruan, dan kaitannya dengan koin utama. Berita **tidak memengaruhi beli atau jual**; arsipnya di `data/berita` dipakai
untuk mengukur dampaknya setelah datanya cukup (`python berita.py dampak`).

**Uji berjalan** tiap Jumat membandingkan kandidat penguatan agen pada data mulai 2027. Ujinya dikerjakan `safe-mode-maju.timer`
di server dan tidak memengaruhi beli atau jual; lihat [hasil percobaan](docs/EXPERIMENTAL_RESULTS.md#uji-berjalan-2027).

**Jam pengiriman** diatur `NOTIFY_HOURS` (bawaan 7-22). Di luar jam itu hanya pesan bahaya yang dikirim: bot mati atau
macet (dan saat pulih), serta masalah pada mode uang sungguhan ketika bot memegang koin atau batas rugi harian tercapai.
Kejadian lain dan hasil perkiraannya dirangkum di laporan pertama pagi.

**Server mati total** tidak bisa mengirim pesan sendiri. Buat pemantau di luar server, misalnya di
[healthchecks.io](https://healthchecks.io), sambungkan ke Telegram, lalu isi alamat ping-nya di `HEARTBEAT_URL`.
Server menghubunginya setiap dua menit; pemantau itu memberi tahu bila server berhenti menghubungi.

## Dashboard

Tampilan webnya ada di repo [indodax-safe-mode-dashboard](https://github.com/StackOverfloweds/indodax-safe-mode-dashboard).
`make token` menampilkan token yang dimasukkan di sana.

### API

Aktif bila `API_TOKEN` diisi (`openssl rand -hex 32`). Kontraknya: [docs/openapi.yaml](docs/openapi.yaml);
kontrak dengan agen AI ada di [docs/kontrak-agen](docs/kontrak-agen).

```bash
curl -H "Authorization: Bearer $API_TOKEN" http://127.0.0.1:8080/api/v1/status
```

API hanya bisa membaca keadaan bot dan menjeda atau melanjutkan pembelian baru; tidak ada endpoint
untuk memasang order. Alamat bawaannya hanya bisa diakses dari komputer yang sama. Bila ingin
dibuka ke jaringan, pasang reverse proxy HTTPS.

## Deploy otomatis

Push ke `main` membangun bot dan memasangnya ke server lewat `.github/workflows/deploy.yml` dan
`deploy/install.sh`. `.env`, `data/`, dan model di server tidak disentuh. Layanan hanya dimulai ulang bila
programnya berubah, dan versi lama dipasang kembali bila versi baru tidak berjalan dalam 90 detik.

Secrets: `TAILSCALE_AUTHKEY`, `SERVER_HOST`, `SERVER_USER`, `SERVER_SSH_KEY`, `SERVER_PORT`. Di server, bot dan
layanan agen berjalan sebagai layanan systemd pengguna: `safe-mode-bot` dan `safe-mode-agent`.

## Struktur

| Folder | Isi |
|---|---|
| `cmd/bot` | Program utama |
| `cmd/backtest` | Uji strategi pada data historis |
| `internal/config` | Konfigurasi dan validasinya |
| `internal/exchange` | Kontrak bursa, klien Indodax, bursa simulasi |
| `internal/strategy` | Sinyal |
| `internal/history` | Cache candle di `data/candles` |
| `internal/ratelimit` | Jatah permintaan yang dipakai bersama |
| `internal/risk` | Stop loss, ukuran posisi, batas rugi |
| `internal/engine` | Siklus trading |
| `internal/store` | State dan riwayat trade di `data/` |
| `internal/api` | REST API untuk dashboard |
| `internal/forward` | Pesan hasil uji berjalan mingguan |
| `internal/hourly` | Laporan per jam: belajar, perkiraan, dan hasilnya |
| `internal/notify` | Notifikasi Telegram |
| `internal/watch` | Pemantau yang berjalan di luar proses bot |
| `internal/webclient` | Klien HTTP yang pulih setelah jaringan berpindah |
| `internal/advisor` | Klien layanan prediksi |
| `prediction_service` | Layanan prediksi deep learning (Python) |

## Pengembangan

```bash
make test
make backtest DAYS=365
```

Alur branch dan issue: [docs/git-flow.md](docs/git-flow.md).
