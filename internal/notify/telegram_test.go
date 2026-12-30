package notify

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestTelegram(t *testing.T) {
	var mu sync.Mutex
	var got []string
	codes := []int{502, 200, 429, 200, 403, 200} // pesan 1 dan 2 dicoba lagi, pesan 3 tidak
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m struct {
			ChatID string `json:"chat_id"`
			Text   string `json:"text"`
			Quiet  bool   `json:"disable_notification"`
		}
		_ = json.NewDecoder(r.Body).Decode(&m)
		mu.Lock()
		defer mu.Unlock()
		if r.URL.Path != "/botrahasia/sendMessage" || m.ChatID != "42" || m.Quiet != (m.Text == "d") {
			t.Errorf("permintaan %s %+v", r.URL.Path, m)
		}
		got = append(got, m.Text)
		w.WriteHeader(codes[len(got)-1])
	}))
	defer srv.Close()
	b := NewTelegram(srv.URL, "rahasia", "42")
	b.waits = []time.Duration{time.Millisecond}
	for _, m := range []string{"a", "b", "c"} {
		b.Notify(m)
	}
	b.Silent("d")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	b.Close(ctx)
	if s := strings.Join(got, ""); s != "aabbcd" {
		t.Errorf("terkirim %q", s)
	}
}

func TestErrorsNeverShowTheToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(400)
		_, _ = w.Write([]byte(`{"ok":false,"description":"Bad Request: chat not found"}`))
	}))
	b := NewTelegram(srv.URL, "rahasia", "42")
	err := b.Send(context.Background(), "x")
	if err == nil || !strings.Contains(err.Error(), "chat not found") || !strings.Contains(err.Error(), "tekan Start") {
		t.Errorf("alasan tidak diteruskan: %v", err)
	}
	srv.Close()
	for _, u := range []string{srv.URL, "http://a b"} {
		if err := NewTelegram(u, "rahasia", "42").Send(context.Background(), "x"); err == nil || strings.Contains(err.Error(), "rahasia") {
			t.Errorf("%v", err)
		}
	}
}

func TestOffWithoutSettings(t *testing.T) {
	for _, b := range []*Telegram{NewTelegram(API, "", "42"), NewTelegram(API, "x", "")} {
		if b != nil {
			t.Error("seharusnya nonaktif")
		}
		b.Notify("aman")
		b.Close(context.Background())
	}
}

func TestNotifyNeverWaits(t *testing.T) {
	hang := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-hang }))
	defer srv.Close()
	defer close(hang)
	b := NewTelegram(srv.URL, "x", "1")
	done := make(chan struct{})
	go func() {
		for range 200 {
			b.Notify("x")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		b.Close(ctx)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Notify menunggu Telegram")
	}
}
