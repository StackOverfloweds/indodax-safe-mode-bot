package history

import (
	"context"
	"os"
	"testing"
	"time"
)

func TestInvalidPairNeverTouchesDisk(t *testing.T) {
	dir := t.TempDir()
	for _, p := range []string{"../../x_idr", "a/b_idr", `a\b_idr`, "", "_idr", "BTC_idr", "btc_idr\n"} {
		if _, err := Load(context.Background(), nil, dir, p, 240, time.Now()); err == nil {
			t.Errorf("%q diterima", p)
		}
	}
	if files, _ := os.ReadDir(dir); len(files) != 0 {
		t.Errorf("file terbentuk: %v", files)
	}
}
