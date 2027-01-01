package hourly

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNews(t *testing.T) {
	dir := t.TempDir()
	r, st := Reporter{Dir: dir}, &state{}
	read := func(now time.Time) string {
		var b strings.Builder
		r.news(&b, st, now)
		return b.String()
	}
	if got := read(ten); got != "" {
		t.Fatalf("tanpa file harus kosong: %q", got)
	}
	s := fmt.Sprintf(`{"waktu":%d,"kejadian":[
		{"skor":0.9,"judul":"Hack <b>besar</b>","tautan":"a","sumber":["Decrypt","SEC"]},
		{"skor":0.7,"judul":"Dua","tautan":"b","sumber":["SEC"]},
		{"skor":0.6,"judul":"Tiga","tautan":"c","sumber":["SEC"]},
		{"skor":0.4,"judul":"Sepi","tautan":"d","sumber":["SEC"]}]}`, ten.Unix())
	path := filepath.Join(dir, "berita", "terkini.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := read(ten.Add(3 * time.Hour)); got != "" {
		t.Errorf("berita basi tetap dikirim: %s", got)
	}
	first := read(ten.Add(time.Minute))
	if !strings.Contains(first, "Hack &lt;b&gt;besar&lt;/b&gt; <i>Decrypt, SEC</i>") || !strings.Contains(first, "Dua") || strings.Contains(first, "Tiga") {
		t.Errorf("laporan pertama: %s", first)
	}
	second := read(ten.Add(time.Hour))
	if !strings.Contains(second, "Tiga") || strings.Contains(second, "Dua") || strings.Contains(second, "Sepi") {
		t.Errorf("berita yang sama dikirim lagi: %s", second)
	}
	if got := read(ten.Add(time.Hour)); got != "" {
		t.Errorf("harus kosong bila tidak ada yang baru: %s", got)
	}
}
