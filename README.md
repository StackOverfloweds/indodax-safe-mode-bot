# Indodax Safe Mode Bot

Bot trading spot otomatis untuk Indodax, ditulis dalam Go. Mengutamakan pengamanan modal:
posisi dan order selalu bisa dicocokkan ulang setelah gangguan, dan mode bawaannya simulasi.

> **Strategi saat ini rugi di backtest** (lihat [docs/backtest.md](docs/backtest.md)).
> Gunakan mode simulasi. Trading kripto berisiko; keputusan memakai uang sungguhan ada pada Anda.

## Menjalankan

Butuh Go 1.23.7 ke atas.

```bash
git clone https://github.com/StackOverfloweds/indodax-safe-mode-bot.git
cd indodax-safe-mode-bot
cp .env.example .env
go run ./cmd/bot
```

Mode simulasi memakai harga pasar asli dengan saldo dan order virtual, tanpa API key.

### Mode live

Memasang order dengan uang sungguhan. Selain `DRY_RUN=false`, isi `API_KEY`, `API_SECRET`, dan
`LIVE_CONFIRM=SAYA_PAHAM_RISIKONYA`. Tanpa konfirmasi itu bot menolak berjalan. Jangan aktifkan
izin withdraw pada API key.

Semua pengaturan dijelaskan di [.env.example](.env.example).

## Cara kerja

Setiap beberapa detik, untuk tiap pair:

1. Baca harga, cocokkan order yang sedang berjalan, baca saldo.
2. **Punya posisi:** jual dengan market sell bila harga menyentuh TP, menyentuh SL, atau muncul
   *strong sell* saat posisi rugi (*smart exit*).
3. **Tidak punya posisi:** pasang dua limit buy (60% di 0,1% dan 40% di 0,3% di bawah bid) bila ada
   sinyal beli. Order yang tidak terisi dibatalkan setelah 15 menit.

Sinyal dihitung dari candle yang sudah tutup:

| Sinyal | Syarat |
|---|---|
| Strong buy | EMA5 > EMA10, histogram MACD > 0, RSI6 < 70 |
| Weak buy | EMA5 > EMA10, histogram MACD masih ≤ 0 tetapi naik, RSI6 < 70, harga di bawah titik tengah 24 jam |
| Strong sell | EMA5 < EMA10, histogram MACD < 0, RSI6 > 30 |

### Pengaman

- Kegagalan API tidak pernah mengubah catatan posisi.
- Setiap order punya ID unik yang disimpan sebelum dikirim, sehingga tidak terkirim dua kali.
- Bot hanya menjual koin yang dibelinya sendiri.
- Pembelian baru berhenti bila rugi terealisasi hari itu (WIB) mencapai `MAX_DAILY_LOSS_PERCENT`.
- Lonjakan harga di atas 10% harus terlihat dua kali sebelum dipercaya.

### Batasan

- **TP/SL dipantau bot, bukan dipasang di bursa. Saat bot mati, posisi tidak terlindungi.**
- SL dieksekusi sebagai market sell, jadi harga jual bisa lebih buruk dari batasnya.
- Simulasi selalu mengisi order secara penuh dan mengabaikan kedalaman pasar.

## API dashboard

Aktif bila `API_TOKEN` diisi (`openssl rand -hex 32`). Kontraknya: [docs/openapi.yaml](docs/openapi.yaml).

```bash
curl -H "Authorization: Bearer $API_TOKEN" http://127.0.0.1:8080/api/v1/status
```

API hanya bisa membaca keadaan bot dan menjeda atau melanjutkan pembelian baru; tidak ada endpoint
untuk memasang order. Alamat bawaannya hanya bisa diakses dari komputer yang sama. Bila ingin
dibuka ke jaringan, pasang reverse proxy HTTPS.

## Struktur

| Folder | Isi |
|---|---|
| `cmd/bot` | Program utama |
| `cmd/backtest` | Uji strategi pada data historis |
| `internal/config` | Konfigurasi dan validasinya |
| `internal/exchange` | Kontrak bursa, klien Indodax, bursa simulasi |
| `internal/indicator`, `internal/strategy` | Indikator dan sinyal |
| `internal/risk` | TP/SL, ukuran posisi, batas rugi |
| `internal/engine` | Siklus trading |
| `internal/store` | State dan riwayat trade di `data/` |
| `internal/api` | REST API untuk dashboard |
| `internal/notify` | Telegram |
| `prediction_service` | Eksperimen deep learning, **belum terhubung ke bot** |

## Pengembangan

```bash
go test -race ./...
```

Alur branch dan issue: [docs/git-flow.md](docs/git-flow.md).
