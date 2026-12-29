# Git flow

```
main  <-  1-staging-go  <-  2-ondev-go  <-  <no-issue>-feature-<nama>
rilis     checkpoint        integrasi       satu fitur
```

| Branch | Isi | Sumber merge |
|---|---|---|
| `main` | Kode siap pakai | PR dari `1-staging-go` |
| `1-staging-go` | Checkpoint sebelum rilis | PR dari `2-ondev-go` |
| `2-ondev-go` | Tempat semua fitur digabung | PR dari branch fitur |
| `<no>-feature-<nama>` | Satu fitur | dibuat dari `2-ondev-go` |

Angka di depan nama branch adalah nomor issue.

## Membuat fitur baru

```bash
gh issue create --label feature --assignee @me --title "feature: ..."
gh issue develop <no> --base 2-ondev-go --name <no>-feature-<nama> --checkout
# ... commit ...
gh pr create --base 2-ondev-go
```

GitHub hanya menutup issue otomatis saat kode masuk ke `main`. Issue fitur ditutup manual
setelah PR-nya masuk ke `2-ondev-go`.

## Promosi

```bash
gh pr create --base 1-staging-go --head 2-ondev-go   # checkpoint
gh pr create --base main --head 1-staging-go         # rilis
```

Pakai *merge commit* (bukan squash) untuk promosi agar riwayat ketiga branch tidak bercabang.

## Kontributor

Repo ini dikelola oleh satu orang. Pull request hanya bisa dibuat oleh collaborator.
