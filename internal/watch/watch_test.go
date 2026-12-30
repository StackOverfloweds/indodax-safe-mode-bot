package watch

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestWatch(t *testing.T) {
	now := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)
	count, age, code, hits := 5, time.Second, 200, 0
	healAt := 0 // sehat lagi setelah sekian panggilan
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		if r.Header.Get("Authorization") != "Bearer tok" {
			t.Error("token tidak dikirim")
		}
		c := code
		if healAt > 0 && hits >= healAt {
			c = 200
		}
		w.WriteHeader(c)
		at := now.Add(-age).Format(time.RFC3339)
		fmt.Fprintf(w, `{"started_at":%q,"cycle":{"count":%d,"finished_at":%q}}`, at, count, at)
	}))
	defer srv.Close()
	var sent []string
	var broken error
	w := Watch{URL: srv.URL, Token: "tok", Dir: t.TempDir(), Tries: 3, Now: func() time.Time { return now },
		Send: func(_ context.Context, m string) error {
			if broken == nil {
				sent = append(sent, m)
			}
			return broken
		}}
	step := func(name string, want ...string) {
		t.Helper()
		sent, hits = nil, 0
		if err := w.Run(context.Background()); (err != nil) != (broken != nil) {
			t.Fatalf("%s: %v", name, err)
		}
		if len(sent) != len(want) {
			t.Fatalf("%s: terkirim %q", name, sent)
		}
		for i := range want {
			if !strings.Contains(sent[i], want[i]) {
				t.Errorf("%s: %q tidak memuat %q", name, sent[i], want[i])
			}
		}
	}
	step("sehat")
	code, healAt = 502, 3
	step("restart singkat dimaafkan")
	healAt, broken = 0, errors.New("telegram mati")
	step("pesan gagal")
	broken = nil
	step("dicoba lagi", "BAHAYA")
	now = now.Add(2 * time.Minute)
	step("tidak diulang terus")
	now = now.Add(remind)
	step("diingatkan", "BAHAYA")
	code = 200
	step("pulih", "berjalan lagi\nSebelumnya bermasalah sekitar 6 jam 2 menit")
	step("tenang")
	age = 10 * time.Minute
	step("macet", "berhenti sejak 10 menit")
	age = time.Second
	step("pulih lagi", "berjalan lagi")
	count = 0
	step("baru menyala")
	srv.Close()
	step("mati", "tidak menjawab")
}
