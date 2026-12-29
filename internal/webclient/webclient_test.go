package webclient

import (
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// server mendukung HTTP/2 dan berhenti menjawab sambungan yang sudah ditandai mati.
func server(t *testing.T) (srv *httptest.Server, kill func()) {
	var mu sync.Mutex
	last, dead := "", ""
	srv = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		last = r.RemoteAddr
		stuck := last == dead
		mu.Unlock()
		if stuck {
			<-r.Context().Done()
			return
		}
		io.WriteString(w, r.RemoteAddr+" "+r.Proto)
	}))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv, func() { mu.Lock(); dead = last; mu.Unlock() }
}

func get(c *http.Client, url string) (string, error) {
	resp, err := c.Get(url)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	return string(b), err
}

func trust(c *http.Client, srv *httptest.Server) *http.Client {
	c.Transport.(*http.Transport).TLSClientConfig = srv.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	c.Transport.(*http.Transport).TLSClientConfig.NextProtos = nil
	return c
}

func TestDeadConnectionIsReplaced(t *testing.T) {
	srv, kill := server(t)
	c := trust(New(300*time.Millisecond, true), srv)
	first, err := get(c, srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if again, _ := get(c, srv.URL); again != first {
		t.Errorf("sambungan sehat tidak dipakai ulang: %s lalu %s", first, again)
	}
	kill()
	if _, err := get(c, srv.URL); err == nil {
		t.Fatal("sambungan mati seharusnya kehabisan waktu")
	}
	if _, err := get(c, srv.URL); err != nil {
		t.Errorf("masih memakai sambungan mati: %v", err)
	}
}

// Pembanding: klien HTTP/2 biasa terus gagal. Bila test ini gagal, pustaka Go sudah
// menanganinya sendiri dan paket ini mungkin tidak diperlukan lagi.
func TestHTTP2KeepsDeadConnection(t *testing.T) {
	srv, kill := server(t)
	c := srv.Client()
	c.Timeout = 300 * time.Millisecond
	if _, err := get(c, srv.URL); err != nil {
		t.Fatal(err)
	}
	kill()
	for range 3 {
		if _, err := get(c, srv.URL); err == nil {
			t.Fatal("HTTP/2 pulih sendiri")
		}
	}
}

func TestNoReuse(t *testing.T) {
	srv, _ := server(t)
	c := trust(New(time.Second, false), srv)
	a, err := get(c, srv.URL)
	if b, _ := get(c, srv.URL); err != nil || a == b {
		t.Errorf("sambungan dipakai ulang: %s, %v", a, err)
	}
}
