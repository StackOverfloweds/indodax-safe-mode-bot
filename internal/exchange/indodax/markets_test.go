package indodax

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestMarketsSkipsBadNames(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, `{"tickers":{"../../x_idr":{"last":"1","buy":"1","sell":"1","vol_idr":"9"},"btc_usdt":{"last":"1"},
			"eth_idr":{"last":"2","buy":"1","sell":"3","vol_idr":"5"},"btc_idr":{"last":"2","buy":"1","sell":"3","vol_idr":"7"}}}`)
	}))
	defer srv.Close()
	got, err := New(srv.URL).Markets(context.Background())
	if err != nil || len(got) != 2 || got[0].Pair != "btc_idr" || got[1].Pair != "eth_idr" {
		t.Errorf("%+v %v", got, err)
	}
}
