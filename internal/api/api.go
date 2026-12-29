// Package api menyediakan REST API untuk dashboard. Kontraknya ada di docs/openapi.yaml.
package api

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"safe-mode/internal/account"
	"safe-mode/internal/advisor"
	"safe-mode/internal/engine"
	"safe-mode/internal/exchange"
	"safe-mode/internal/mode"
	"safe-mode/internal/outlook"
	"safe-mode/internal/scan"
	"safe-mode/internal/store"
)

const (
	defaultTrades = 100
	maxTrades     = 1000
	maxPoints     = 1000
	maxAmount     = 1_000_000_000_000 // rupiah
)

// Bot adalah bagian engine yang dibutuhkan API.
type Bot interface {
	Status() engine.Status
	Candles(pair string) ([]exchange.Candle, bool)
	Trades() []store.Trade
	SetPaused(bool) error
	Ticks(pair string) ([]engine.Tick, bool)
	Events() []engine.Event
	Trace(after int64) engine.Trace
	Equity() []store.EquityPoint
	Recommend(account.Snapshot) engine.Recommendation
}

type candle struct {
	Time   int64   `json:"time"` // detik Unix, awal candle
	Open   float64 `json:"open"`
	High   float64 `json:"high"`
	Low    float64 `json:"low"`
	Close  float64 `json:"close"`
	Volume float64 `json:"volume"`
}

// tradeList memuat ringkasan seluruh riwayat, bukan hanya trade yang ditampilkan.
type tradeList struct {
	Total  int           `json:"total"`
	Wins   int           `json:"wins"`
	PnL    float64       `json:"pnl"`
	Trades []store.Trade `json:"trades"` // terbaru lebih dulu
}

// Modes mengganti mode bot saat berjalan.
type Modes interface {
	Info() mode.Info
	Change(ctx context.Context, to, confirm string) error
}

// Handler membangun seluruh rute. Semua kecuali /health membutuhkan bearer token.
func Handler(bot Bot, acct func() account.Snapshot, coins func() scan.Result, agent func() advisor.AgentStatus, chances func() outlook.Board, modes Modes, token string, origins []string) http.Handler {
	private := http.NewServeMux()
	private.HandleFunc("GET /api/v1/status", func(w http.ResponseWriter, _ *http.Request) {
		reply(w, http.StatusOK, bot.Status())
	})
	private.HandleFunc("GET /api/v1/candles", func(w http.ResponseWriter, r *http.Request) {
		cs, ok := bot.Candles(r.URL.Query().Get("pair"))
		if !ok {
			fail(w, http.StatusNotFound, "pair tidak dijalankan bot ini")
			return
		}
		out := make([]candle, len(cs))
		for i, c := range cs {
			out[i] = candle{c.Time.Unix(), c.Open, c.High, c.Low, c.Close, c.Volume}
		}
		reply(w, http.StatusOK, out)
	})
	private.HandleFunc("GET /api/v1/trades", func(w http.ResponseWriter, r *http.Request) {
		limit := defaultTrades
		if v := r.URL.Query().Get("limit"); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 || n > maxTrades {
				fail(w, http.StatusBadRequest, "limit harus 1 sampai "+strconv.Itoa(maxTrades))
				return
			}
			limit = n
		}
		reply(w, http.StatusOK, summarize(bot.Trades(), limit))
	})
	private.HandleFunc("GET /api/v1/ticks", func(w http.ResponseWriter, r *http.Request) {
		ts, ok := bot.Ticks(r.URL.Query().Get("pair"))
		if !ok {
			fail(w, http.StatusNotFound, "pair tidak dijalankan bot ini")
			return
		}
		reply(w, http.StatusOK, append([]engine.Tick{}, ts...))
	})
	private.HandleFunc("GET /api/v1/events", func(w http.ResponseWriter, _ *http.Request) {
		out := append([]engine.Event{}, bot.Events()...)
		slices.Reverse(out)
		reply(w, http.StatusOK, out)
	})
	private.HandleFunc("GET /api/v1/trace", func(w http.ResponseWriter, r *http.Request) {
		after := int64(0)
		if v := r.URL.Query().Get("after"); v != "" {
			n, err := strconv.ParseInt(v, 10, 64)
			if err != nil || n < 0 {
				fail(w, http.StatusBadRequest, "after harus bilangan bulat, minimal 0")
				return
			}
			after = n
		}
		t := bot.Trace(after)
		t.Steps = append([]engine.Step{}, t.Steps...)
		reply(w, http.StatusOK, t)
	})
	private.HandleFunc("GET /api/v1/equity", func(w http.ResponseWriter, _ *http.Request) {
		reply(w, http.StatusOK, thin(bot.Equity(), maxPoints))
	})
	private.HandleFunc("GET /api/v1/account", func(w http.ResponseWriter, _ *http.Request) {
		reply(w, http.StatusOK, acct())
	})
	private.HandleFunc("GET /api/v1/agent", func(w http.ResponseWriter, _ *http.Request) {
		reply(w, http.StatusOK, agent())
	})
	private.HandleFunc("GET /api/v1/outlook", func(w http.ResponseWriter, _ *http.Request) {
		reply(w, http.StatusOK, chances())
	})
	private.HandleFunc("GET /api/v1/scan", func(w http.ResponseWriter, _ *http.Request) {
		reply(w, http.StatusOK, coins())
	})
	private.HandleFunc("GET /api/v1/recommendation", func(w http.ResponseWriter, r *http.Request) {
		a := acct()
		if v := r.URL.Query().Get("amount"); v != "" {
			n, err := strconv.ParseInt(v, 10, 64)
			if err != nil || n < 1 || n > maxAmount {
				fail(w, http.StatusBadRequest, "amount harus bilangan bulat rupiah, 1 sampai "+strconv.Itoa(maxAmount))
				return
			}
			// Uang baru: koin yang sudah dimiliki tidak ikut dihitung.
			a = account.Snapshot{State: account.OK, UpdatedAt: time.Now(), Assets: []account.Asset{{Asset: "idr", Free: float64(n), Price: 1}}}
		}
		reply(w, http.StatusOK, bot.Recommend(a))
	})
	private.HandleFunc("GET /api/v1/mode", func(w http.ResponseWriter, _ *http.Request) {
		reply(w, http.StatusOK, modes.Info())
	})
	private.HandleFunc("POST /api/v1/mode", func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Mode    string `json:"mode"`
			Confirm string `json:"confirm"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&q); err != nil {
			fail(w, http.StatusBadRequest, "permintaan tidak dikenali")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 7*time.Second)
		defer cancel()
		if err := modes.Change(ctx, q.Mode, q.Confirm); err != nil {
			log.Printf("api: pergantian ke mode %q ditolak: %v", q.Mode, err)
			fail(w, http.StatusConflict, err.Error())
			return
		}
		reply(w, http.StatusOK, modes.Info())
	})
	for path, paused := range map[string]bool{"pause": true, "resume": false} {
		private.HandleFunc("POST /api/v1/entries/"+path, func(w http.ResponseWriter, _ *http.Request) {
			if err := bot.SetPaused(paused); err != nil {
				log.Printf("api: %v", err)
				fail(w, http.StatusInternalServerError, "gagal menyimpan perubahan")
				return
			}
			log.Printf("api: pembelian baru dijeda=%v", paused)
			reply(w, http.StatusOK, map[string]bool{"paused": paused})
		})
	}

	root := http.NewServeMux()
	root.HandleFunc("GET /api/v1/health", func(w http.ResponseWriter, _ *http.Request) {
		reply(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	root.Handle("/", requireToken(token, private))
	return cors(origins, root)
}

// thin menyisakan paling banyak limit titik dengan jarak merata; titik terakhir selalu ikut.
func thin(ps []store.EquityPoint, limit int) []store.EquityPoint {
	step := max(1, (len(ps)+limit-1)/limit)
	out := []store.EquityPoint{}
	for i := (len(ps) - 1) % step; i >= 0 && i < len(ps); i += step {
		out = append(out, ps[i])
	}
	return out
}

func summarize(all []store.Trade, limit int) tradeList {
	l := tradeList{Total: len(all), Trades: make([]store.Trade, 0, min(limit, len(all)))}
	for i := len(all) - 1; i >= 0; i-- {
		l.PnL += all[i].PnL
		if all[i].PnL > 0 {
			l.Wins++
		}
		if len(l.Trades) < limit {
			l.Trades = append(l.Trades, all[i])
		}
	}
	return l
}

func requireToken(token string, next http.Handler) http.Handler {
	want := sha256.Sum256([]byte(token))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		sum := sha256.Sum256([]byte(got))
		if token == "" || !ok || subtle.ConstantTimeCompare(sum[:], want[:]) != 1 {
			w.Header().Set("WWW-Authenticate", "Bearer")
			fail(w, http.StatusUnauthorized, "token tidak valid")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func cors(origins []string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Cache-Control", "no-store")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Add("Vary", "Origin")
		origin := r.Header.Get("Origin")
		allowed := origin != "" && slices.Contains(origins, strings.ToLower(origin))
		if allowed {
			h.Set("Access-Control-Allow-Origin", origin)
		}
		if r.Method == http.MethodOptions {
			if allowed {
				h.Set("Access-Control-Allow-Methods", "GET, POST")
				h.Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
				h.Set("Access-Control-Max-Age", "600")
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func reply(w http.ResponseWriter, code int, v any) {
	body, err := json.Marshal(v)
	if err != nil {
		log.Printf("api: %v", err)
		code, body = http.StatusInternalServerError, []byte(`{"error":"kesalahan internal"}`)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	w.Write(body)
}

func fail(w http.ResponseWriter, code int, msg string) {
	reply(w, code, map[string]string{"error": msg})
}

// Serve berjalan sampai ctx selesai. Port dibuka sebelum fungsi ini kembali, sehingga
// alamat yang salah langsung ketahuan.
func Serve(ctx context.Context, addr string, h http.Handler) (<-chan struct{}, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	if ip := ln.Addr().(*net.TCPAddr).IP; !ip.IsLoopback() {
		log.Printf("PERHATIAN: API terbuka di %s tanpa TLS; pasang reverse proxy HTTPS di depannya", ln.Addr())
	}
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second,
		WriteTimeout: 15 * time.Second, IdleTimeout: time.Minute, MaxHeaderBytes: 16 << 10}
	done := make(chan struct{})
	go func() {
		<-ctx.Done()
		c, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		srv.Shutdown(c)
		close(done)
	}()
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("api berhenti: %v", err)
		}
	}()
	return done, nil
}
