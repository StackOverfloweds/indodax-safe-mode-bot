# Backtest

```bash
go run ./cmd/backtest -days 365            # memakai TRADING_PAIRS, TIMEFRAME_MINUTES, dst.
go run ./cmd/backtest -days 90 -trades     # rincian setiap trade
```

Hanya memakai data publik dan tidak pernah memasang order, apa pun isi `.env`.

## Hasil strategi saat ini

`btc_idr`, TP 7%, SL 4%, split 60/40, tanpa cooldown khusus di luar default, slippage 0,05%,
biaya maker 0,1% dan taker 0,2%, dijalankan 28 Desember 2026.

| Timeframe | Periode | Strategi | Beli dan tahan | Drawdown maks | Trade (menang) |
|---|---|---|---|---|---|
| 15 menit | 90 hari | -46,13% | -41,23% | 49,60% | 143 (7) |
| 15 menit | 365 hari | -74,48% | -39,85% | 76,26% | 459 (28) |
| 1 jam | 365 hari | -47,43% | -39,85% | 59,51% | 181 (19) |
| 4 jam | 365 hari | -25,91% | -39,85% | 35,36% | 69 (12) |

**Strategi ini belum layak dipakai dengan uang sungguhan.** Sebagian besar posisi ditutup
smart exit dalam keadaan rugi, dan biaya transaksi memperbesar kerugiannya.

## Asumsi

- Sinyal hanya memakai candle yang sudah tutup.
- Limit buy terisi penuh bila harga menembusnya; antrean order diabaikan.
- Bila TP dan SL sama-sama tersentuh dalam satu candle, SL yang dihitung.
- Bot memantau harga setiap beberapa detik, backtest hanya per candle, jadi hasilnya tidak identik.

Jangan memilih parameter dari hasil terbaik pada periode yang sama. Uji pada periode lain
yang tidak dipakai saat menyetel.
