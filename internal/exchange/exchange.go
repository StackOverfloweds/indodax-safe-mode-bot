// Package exchange mendefinisikan tipe dan kontrak yang dipenuhi bursa asli maupun simulasi.
package exchange

import (
	"context"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type Side string

const (
	Buy  Side = "buy"
	Sell Side = "sell"
)

type OrderType string

const (
	Limit  OrderType = "limit"
	Market OrderType = "market"
)

type Status string

const (
	Open      Status = "open"
	Filled    Status = "filled"
	Cancelled Status = "cancelled"
)

type Ticker struct {
	Last, Bid, Ask, High, Low float64
	Time                      time.Time
}

// Quote adalah harga satu pasar rupiah, untuk menilai banyak koin sekaligus.
type Quote struct {
	Pair                   string
	Last, Bid, Ask, Volume float64 // Volume dalam IDR, 24 jam terakhir
}

type Candle struct {
	Time                           time.Time
	Open, High, Low, Close, Volume float64
}

// Balance memisahkan saldo bebas dari saldo yang tertahan order terbuka.
type Balance struct {
	Free, Held float64
}

func (b Balance) Total() float64 { return b.Free + b.Held }

// Rules adalah aturan perdagangan satu pair.
type Rules struct {
	Pair        string
	PriceTick   float64
	QtyStep     float64
	MinNotional float64 // IDR
	MinQty      float64
	MakerFee    float64 // pecahan, 0.001 = 0,1%
	TakerFee    float64
	SellTax     float64 // pecahan nilai jual
	Tradable    bool
}

// SellCost adalah total potongan saat menjual dengan market order.
func (r Rules) SellCost() float64 { return r.TakerFee + r.SellTax }

// OrderRequest selalu memakai jumlah koin. Market buy tidak didukung.
type OrderRequest struct {
	ClientID string
	Pair     string
	Side     Side
	Type     OrderType
	Price    float64 // hanya untuk limit
	Qty      float64
}

type Order struct {
	ID        string
	ClientID  string
	Pair      string
	Side      Side
	Price     float64 // 0 bila bursa tidak melaporkannya
	Qty       float64
	FilledQty float64
	Status    Status
}

type MarketData interface {
	Ticker(ctx context.Context, pair string) (Ticker, error)
	Candles(ctx context.Context, pair string, minutes, limit int) ([]Candle, error)
	Rules(ctx context.Context, pair string) (Rules, error)
}

type Exchange interface {
	MarketData
	// Balances memakai kode mata uang huruf kecil sebagai kunci.
	Balances(ctx context.Context) (map[string]Balance, error)
	// Place mengembalikan ID order. Bila Rejected(err) bernilai false, order mungkin
	// sudah diterima bursa; pastikan lewat OrderByClientID sebelum mengirim ulang.
	Place(ctx context.Context, req OrderRequest) (string, error)
	OrderByClientID(ctx context.Context, pair, clientID string) (Order, error)
	OpenOrders(ctx context.Context, pair string) ([]Order, error)
	Cancel(ctx context.Context, pair, clientID string) error
}

// APIError adalah penolakan yang dijawab langsung oleh bursa.
type APIError struct {
	Code, Message string
}

func (e *APIError) Error() string {
	if e.Code == "" {
		return "bursa menolak: " + e.Message
	}
	return fmt.Sprintf("bursa menolak (%s): %s", e.Code, e.Message)
}

// BlockedError berarti bursa sedang menolak semua permintaan data dari IP ini.
type BlockedError struct{ Until time.Time }

func (e *BlockedError) Error() string {
	return "API publik Indodax memblokir IP ini sampai " + e.Until.Local().Format("15:04:05")
}

var (
	// ErrDuplicateID berarti client_order_id sudah pernah diterima bursa.
	ErrDuplicateID = errors.New("client_order_id sudah dipakai")
	// ErrInvalidOrder berarti order ditolak sebelum dikirim.
	ErrInvalidOrder = errors.New("order tidak valid")
)

// Rejected bernilai true bila order pasti tidak diterima. Timeout, koneksi putus,
// error server, dan ErrDuplicateID bukan penolakan pasti.
func Rejected(err error) bool {
	if err == nil || errors.Is(err, ErrDuplicateID) {
		return false
	}
	var api *APIError
	return errors.Is(err, ErrInvalidOrder) || errors.As(err, &api)
}

// Late bernilai true bila bursa menolak karena permintaan terlambat sampai. Permintaannya
// pasti tidak diproses, dan ini bukan tanda API key salah.
func Late(err error) bool {
	var api *APIError
	return errors.As(err, &api) && api.Code == "-1021"
}

// NotFound bernilai true hanya bila bursa menyatakan order tidak ada. Penolakan lain,
// misalnya batas request atau kredensial, bukan bukti bahwa order tidak ada.
// Jawaban yang tidak dikenal membuat bot menunggu dan memberi tahu, bukan melupakan order.
func NotFound(err error) bool {
	var api *APIError
	if !errors.As(err, &api) {
		return false
	}
	if api.Code == "-2013" {
		return true
	}
	text := strings.ToLower(strings.ReplaceAll(api.Code+" "+api.Message, "_", " "))
	return strings.Contains(text, "order") &&
		(strings.Contains(text, "not found") || strings.Contains(text, "not exist"))
}

var clientIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,36}$`)

// Validate memeriksa order terhadap aturan pair sebelum dikirim.
func (r Rules) Validate(q OrderRequest) error {
	bad := func(format string, args ...any) error {
		return fmt.Errorf("%w: %s", ErrInvalidOrder, fmt.Sprintf(format, args...))
	}
	switch {
	case !clientIDPattern.MatchString(q.ClientID):
		return bad("client_order_id harus 1-36 karakter alfanumerik, _ atau -")
	case q.Pair != r.Pair:
		return bad("pair %q tidak cocok dengan aturan %q", q.Pair, r.Pair)
	case !r.Tradable:
		return bad("perdagangan %s sedang dihentikan bursa", q.Pair)
	case q.Side != Buy && q.Side != Sell:
		return bad("side %q", q.Side)
	case q.Type != Limit && q.Type != Market:
		return bad("tipe %q", q.Type)
	case q.Type == Market && q.Side == Buy:
		return bad("market buy tidak didukung")
	case !Positive(q.Qty) || q.Qty < r.MinQty:
		return bad("jumlah %v di bawah minimum %v", q.Qty, r.MinQty)
	case !aligned(q.Qty, r.QtyStep):
		return bad("jumlah %v bukan kelipatan %v", q.Qty, r.QtyStep)
	}
	if q.Type == Limit {
		if !Positive(q.Price) || !aligned(q.Price, r.PriceTick) {
			return bad("harga %v bukan kelipatan %v", q.Price, r.PriceTick)
		}
		if q.Price*q.Qty < r.MinNotional {
			return bad("nilai order Rp%.0f di bawah minimum Rp%.0f", q.Price*q.Qty, r.MinNotional)
		}
	}
	return nil
}

// FloorPrice membulatkan harga ke bawah ke kelipatan yang diizinkan.
func (r Rules) FloorPrice(p float64) float64 { return floorTo(p, r.PriceTick) }

// FloorQty membulatkan jumlah koin ke bawah ke kelipatan yang diizinkan.
func (r Rules) FloorQty(q float64) float64 { return floorTo(q, r.QtyStep) }

// Positive bernilai true untuk angka berhingga di atas nol.
func Positive(v float64) bool { return v > 0 && !math.IsInf(v, 0) }

// Epsilon relatif menyerap galat biner (0.3/0.1 = 2.9999...).
func steps(v, step float64) float64 { return math.Floor(v/step*(1+1e-12) + 1e-9) }

func floorTo(v, step float64) float64 {
	if !Positive(v) || !Positive(step) {
		return 0
	}
	f, _ := strconv.ParseFloat(FormatStep(steps(v, step)*step, step), 64)
	return f
}

func aligned(v, step float64) bool {
	return Positive(step) && math.Abs(v-floorTo(v, step)) <= step*1e-6
}

// FormatStep menulis angka desimal biasa dengan presisi sesuai step.
func FormatStep(v, step float64) string {
	s := strconv.FormatFloat(step, 'f', -1, 64)
	digits := 0
	if i := strings.IndexByte(s, '.'); i >= 0 {
		digits = len(s) - i - 1
	}
	return strconv.FormatFloat(v, 'f', digits, 64)
}

var pairPattern = regexp.MustCompile(`^[a-z0-9]+_idr$`)

// ValidPair memeriksa nama pair rupiah. Nama ini dipakai sebagai nama file, jadi nama
// dari luar wajib diperiksa.
func ValidPair(pair string) bool { return pairPattern.MatchString(pair) }

// Coin mengembalikan kode koin dari pair, misalnya "btc" dari "btc_idr".
func Coin(pair string) string {
	coin, _, _ := strings.Cut(pair, "_")
	return coin
}

// ClosedCandles membuang candle yang belum selesai pada waktu now.
func ClosedCandles(cs []Candle, minutes int, now time.Time) []Candle {
	n := len(cs)
	for n > 0 && cs[n-1].Time.Add(time.Duration(minutes)*time.Minute).After(now) {
		n--
	}
	return cs[:n]
}
