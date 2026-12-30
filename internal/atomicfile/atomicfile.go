// Package atomicfile menulis file JSON tanpa risiko isi terpotong saat proses mati.
package atomicfile

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// WriteJSON menulis ke file sementara, fsync, lalu rename ke tujuan.
func WriteJSON(path string, v any) (err error) {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			tmp.Close()
			os.Remove(tmp.Name())
		}
	}()
	if _, err = tmp.Write(data); err != nil {
		return err
	}
	if err = tmp.Sync(); err != nil {
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	if err = os.Rename(tmp.Name(), path); err != nil {
		return err
	}
	SyncDir(dir)
	return nil
}

// SyncDir memastikan pergantian nama file bertahan bila listrik mati. Tidak semua sistem
// mendukungnya, dan isi filenya sendiri sudah aman, jadi kegagalannya diabaikan.
func SyncDir(dir string) {
	if d, err := os.Open(dir); err == nil {
		d.Sync()
		d.Close()
	}
}

// ReadJSON membaca file JSON; error os.ErrNotExist diteruskan apa adanya.
func ReadJSON(path string, v any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, v)
}
