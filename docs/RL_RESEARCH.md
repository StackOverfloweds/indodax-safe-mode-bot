# Dasar penguatan agen

Agen dasarnya dijelaskan di [prediction_service](../prediction_service/README.md). Semua ide di sini mati secara bawaan dan
hanya ada di `prediction_service/lab.py`. Hasilnya di [EXPERIMENTAL_RESULTS.md](EXPERIMENTAL_RESULTS.md).

## Rujukan

S. Datta dan S. Madria, "Prioritized Content Determination and Dissemination using Reinforcement Learning in DTNs", IEEE
Transactions on Network Science and Engineering, 2021, DOI 10.1109/TNSE.2021.3072911.

Jurnal ini membahas penerusan pesan antar perangkat saat jaringan terputus-putus, bukan pasar. Yang dipakai hanya idenya.

| Konsep jurnal | Padanan | Status |
|---|---|---|
| Laju belajar 1/kunjungan | `laju` | Diubah |
| Bobot minat tumbuh dan meluruh | `bobot` | Diubah |
| Faktor diskonto menurut pengalaman | `gamma` | Diubah |
| Epsilon menurun | | Tidak dipakai |
| Kemacetan mengurangi imbalan | | Jumlah koin dan nilai beli sudah dibatasi bot |
| Topik hangat (TF-IDF) | | Menunggu arsip berita dengan waktu terbit asli |

`stop`, `yakin`, dan `jera` adalah pengembangan sendiri.

## Rumus

**Perubahan pasar** `D` (0 sampai 1): jarak rata-rata fitur pasar 7 hari terakhir dari setahun terakhir, dibandingkan dengan
semua jarak sebelumnya. Nol kecuali termasuk 20% paling tidak biasa.

**`laju`**: `lr = lr0 * (0,5 + 0,5 / sqrt(1 + n/26)) * (1 + D)`, `n` = jumlah pelajaran. Kunjungan per tindakan tidak
dipakai karena akibat memegang dan tidak memegang dipelajari dari setiap candle, sehingga jumlahnya selalu sama.

**`gamma`**: `clip(0,99 - 0,02 D; 0,97; 0,99)`.

**`bobot`**: `w += clip(0,1 (I - w); ±0,05)`, lalu dinormalkan. `I` adalah korelasi fitur dengan gerak 7 hari berikutnya
yang tandanya sama di dua paruh tahun terakhir, dibatasi 0,5 sampai 1,5. Rata-rata bobot 1, bukan jumlahnya: jumlah 1 akan
mengecilkan semua masukan 16 kali.

**`stop`**: nilai memegang dihitung untuk posisi yang baru dibeli. Bila stop kena sebelum agen sendiri ingin menjual,
akibatnya adalah rugi sampai stop, lalu berada di luar pasar.

**`yakin`**: membeli hanya bila 80% jaringan setuju.

**`jera`**: rugi dicatat menurut keadaan saat membeli (gejolak, tren 200 hari, gerak 7 hari) dalam satuan risiko. Di
keadaan serupa syarat beli naik sampai 4 kali, koin yang baru rugi dijeda 7 hari, dan empat rugi beruntun memperketat semua
koin 1,5 kali selama paling lama 30 hari. Catatannya luruh separuh tiap 180 hari.

## Yang sengaja tidak dilakukan

- **Membeli secara acak untuk mencoba-coba.** Akibat kedua tindakan sudah diketahui dari riwayat, jadi tidak ada yang
  dipelajari dari tindakan acak.
- **Mengurangi imbalan karena rugi beruntun.** Rugi sudah mengurangi imbalan. Menghitungnya dua kali membuat "tidak pernah
  membeli" tampak paling baik. Hukuman rugi yang lebih berat juga sudah diuji dan tidak lolos. Karena itu `jera` bekerja pada
  syarat beli, bukan pada imbalan.
