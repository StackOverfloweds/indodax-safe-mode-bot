package advisor

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"
)

// Setiap field jawaban agen pada docs/kontrak-agen harus sampai ke bot. Isi contohnya tidak ada yang kosong,
// jadi field yang kosong di sini berarti namanya tidak lagi cocok.
func TestAgentContract(t *testing.T) {
	srv := httptest.NewServer(http.StripPrefix("/v1/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, "../../docs/kontrak-agen/"+r.URL.Path+".json")
	})))
	defer srv.Close()
	a, ctx := NewAgent(srv.URL), context.Background()

	d, err := a.Decide(ctx, candles(Candles+5))
	if err != nil {
		t.Fatal(err)
	}
	filled(t, "Decision", reflect.ValueOf(d))
	s, err := a.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	s.Mode, s.Deciding, s.Consent, s.Recent.Year = "decide", true, true, "-" // diisi bot, bukan agen
	filled(t, "Status", reflect.ValueOf(s))
	f, err := a.Forecast(ctx, []string{"a_idr"})
	if err != nil {
		t.Fatal(err)
	}
	filled(t, "Forecast", reflect.ValueOf(f))
}

func filled(t *testing.T, name string, v reflect.Value) {
	if v.IsZero() || (v.Kind() == reflect.Slice && v.Len() == 0) {
		t.Errorf("%s kosong", name)
		return
	}
	switch {
	case v.Kind() == reflect.Pointer:
		filled(t, name, v.Elem())
	case v.Kind() == reflect.Slice:
		for i := range v.Len() {
			filled(t, name, v.Index(i))
		}
	case v.Kind() == reflect.Struct && v.Type() != reflect.TypeOf(time.Time{}):
		for i := range v.NumField() {
			filled(t, name+"."+v.Type().Field(i).Name, v.Field(i))
		}
	}
}
