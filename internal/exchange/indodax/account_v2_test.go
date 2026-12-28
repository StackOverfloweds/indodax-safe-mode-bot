package indodax

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"safe-mode/internal/exchange"
)

// Contoh dari dokumentasi resmi Trade API v2.
func TestSignV2MatchesDocs(t *testing.T) {
	got := signV2("f60617a68fcce028f0a90bc9eb765d17379eb548cc935c01a7ee3186eecf870e9b68f27a31bcfe8d",
		"symbol=btcidr&limit=100&timestamp=1578304294000&recvWindow=5000")
	if got != "58b503019a8f2754af7097b4d981913a8dca9e5cb2b408061cbd48736a940558" {
		t.Error(got)
	}
}

func accountV2(t *testing.T, code int, body string) *AccountV2 {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/api/v2/account" || r.Header.Get("X-APIKEY") != "k" ||
			r.Header.Get("Sign") != signV2("s", r.URL.RawQuery) || r.URL.Query().Get("timestamp") == "" {
			t.Errorf("permintaan salah: %s %s", r.Method, r.URL)
		}
		w.WriteHeader(code)
		w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return NewAccountV2(srv.URL+"/", "k", "s")
}

func TestAccountV2(t *testing.T) {
	b, err := accountV2(t, 200, `{"canTrade":false,"balances":[{"asset":"IDR","free":"1500","locked":"20"},{"asset":"BTC","free":"0.5","locked":"0.00000000"}],"uid":1}`).Balances(ctx)
	if err != nil || len(b) != 2 || b["idr"] != (exchange.Balance{Free: 1500, Held: 20}) || b["btc"].Free != 0.5 {
		t.Errorf("%v %v", b, err)
	}
	if b, err := accountV2(t, 200, `{"balances":[]}`).Balances(ctx); err != nil || len(b) != 0 {
		t.Errorf("akun kosong: %v %v", b, err)
	}
	var api *exchange.APIError
	if _, err := accountV2(t, 401, `{"code":-1002,"msg":"Invalid credentials."}`).Balances(ctx); !errors.As(err, &api) || api.Code != "-1002" {
		t.Error(err)
	}
	for code, body := range map[int]string{200: `{"uid":77123}`, 403: `<html>77123`, 429: `{"code":-1003,"msg":"Too many requests."}`, 502: `77123`} {
		if _, err := accountV2(t, code, body).Balances(ctx); err == nil || errors.As(err, &api) || strings.Contains(err.Error(), "77123") {
			t.Errorf("HTTP %d: %v", code, err)
		}
	}
	a := NewAccountV2("http://127.0.0.1:1", "k", "s")
	if _, err := a.Balances(ctx); err == nil || strings.Contains(err.Error(), "timestamp") {
		t.Error(err)
	}
}
