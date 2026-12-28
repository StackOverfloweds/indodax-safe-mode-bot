package notify

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestSendAndClose(t *testing.T) {
	var path, body string
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		path, body = r.URL.Path, string(b)
	}))
	defer srv.Close()
	tg := NewTelegram(srv.URL, "TOKEN", "42")
	tg.Notify("halo")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	tg.Close(ctx)
	if path != "/botTOKEN/sendMessage" || !strings.Contains(body, `"halo"`) {
		t.Errorf("%s %s", path, body)
	}
}

func TestErrorHidesToken(t *testing.T) {
	tg := &Telegram{endpoint: "http://127.0.0.1:1/botRAHASIA/sendMessage", http: http.DefaultClient}
	if err := tg.send("x"); err == nil || strings.Contains(err.Error(), "RAHASIA") {
		t.Errorf("err=%v", err)
	}
}

func TestNilIsSafe(t *testing.T) {
	var tg *Telegram
	tg.Notify("x")
	tg.Close(context.Background())
}
