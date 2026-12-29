// Package webclient membuat klien HTTP yang pulih sendiri setelah jaringan berpindah.
package webclient

import (
	"crypto/tls"
	"net"
	"net/http"
	"time"
)

// New membuat klien HTTP/1.1. HTTP/2 sengaja tidak dipakai: semua permintaan lewat satu
// sambungan yang tidak ditutup saat kehabisan waktu, sehingga setelah Wi-Fi berpindah bot
// terus memakai sambungan mati sampai belasan menit. Di HTTP/1.1, sambungan yang gagal
// langsung dibuang. Tanpa reuse, setiap permintaan memakai sambungan baru.
func New(timeout time.Duration, reuse bool) *http.Client {
	return &http.Client{Timeout: timeout, Transport: &http.Transport{
		Proxy:               http.ProxyFromEnvironment,
		DialContext:         (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 15 * time.Second}).DialContext,
		TLSHandshakeTimeout: 5 * time.Second,
		IdleConnTimeout:     30 * time.Second,
		DisableKeepAlives:   !reuse,
		TLSNextProto:        map[string]func(string, *tls.Conn) http.RoundTripper{}, // mematikan HTTP/2
	}}
}
