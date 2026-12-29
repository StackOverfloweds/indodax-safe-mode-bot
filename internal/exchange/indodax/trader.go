package indodax

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"safe-mode/internal/exchange"
)

const (
	orderPath = "/api/v2/order"
	// Order yang baru diterima kadang belum terlihat beberapa saat.
	freshFor     = 5 * time.Second
	freshRetry   = 400 * time.Millisecond
	historyRange = 7*24*time.Hour - time.Minute // batas bursa 7 hari
	historyLimit = 1000
)

// Trader memasang order sungguhan lewat Trade API v2.
type Trader struct {
	*Client
	Account

	mu    sync.Mutex
	fresh map[string]time.Time
}

var _ exchange.Exchange = (*Trader)(nil)

func NewTrader(market *Client, baseURL, key, secret string) *Trader {
	return &Trader{Client: market, Account: *NewAccount(baseURL, key, secret), fresh: map[string]time.Time{}}
}

func symbol(pair string) string { return strings.ToUpper(strings.ReplaceAll(pair, "_", "")) }

// Permissions membaca izin API key.
func (t *Trader) Permissions(ctx context.Context) (Permissions, error) {
	_, p, err := t.read(ctx)
	return p, err
}

// Balances menolak jawaban tanpa IDR agar saldo yang hilang tidak dianggap nol.
func (t *Trader) Balances(ctx context.Context) (map[string]exchange.Balance, error) {
	b, err := t.Account.Balances(ctx)
	if _, ok := b["idr"]; err == nil && !ok {
		return nil, errors.New("akun: saldo IDR tidak ada di jawaban bursa")
	}
	return b, err
}

func (t *Trader) Place(ctx context.Context, q exchange.OrderRequest) (string, error) {
	rules, err := t.Rules(ctx, q.Pair)
	if err != nil {
		return "", fmt.Errorf("%w: aturan pair: %v", exchange.ErrInvalidOrder, err)
	}
	if err := rules.Validate(q); err != nil {
		return "", err
	}
	p := url.Values{
		"symbol": {symbol(q.Pair)}, "side": {strings.ToUpper(string(q.Side))}, "type": {strings.ToUpper(string(q.Type))},
		"quantity": {exchange.FormatStep(q.Qty, rules.QtyStep)}, "newClientOrderId": {q.ClientID},
	}
	if q.Type == exchange.Limit {
		p.Set("price", exchange.FormatStep(q.Price, rules.PriceTick))
		p.Set("timeInForce", "GTC")
	}
	var r struct {
		OrderID  json.Number `json:"orderId"`
		ClientID string      `json:"clientOrderId"`
	}
	if err := t.p.do(ctx, http.MethodPost, orderPath, p, &r); err != nil {
		var api *exchange.APIError
		if errors.As(err, &api) && duplicate(api.Message) {
			return "", fmt.Errorf("%w: %s", exchange.ErrDuplicateID, q.ClientID)
		}
		return "", err
	}
	if r.OrderID == "" || r.ClientID != q.ClientID {
		return "", errors.New("order: jawaban bursa tidak cocok dengan order yang dikirim")
	}
	t.mu.Lock()
	for id, at := range t.fresh {
		if time.Since(at) > freshFor {
			delete(t.fresh, id)
		}
	}
	t.fresh[q.ClientID] = time.Now()
	t.mu.Unlock()
	return r.OrderID.String(), nil
}

// duplicate membedakan ID ganda dari alasan lain yang memakai kode -2010 yang sama.
func duplicate(msg string) bool {
	msg = strings.ToLower(msg)
	return strings.Contains(msg, "duplicate") || strings.Contains(msg, "already") || strings.Contains(msg, "unique")
}

// order adalah bentuk order di semua endpoint; riwayat menulis oriQty, bukan origQty.
type order struct {
	ID       any     `json:"orderId"`
	ClientID string  `json:"clientOrderId"`
	Symbol   string  `json:"symbol"`
	Side     string  `json:"side"`
	Type     string  `json:"type"`
	Status   string  `json:"status"`
	Price    any     `json:"price"`
	Qty      *number `json:"origQty"`
	HistQty  *number `json:"oriQty"`
	Filled   *number `json:"executedQty"`
}

func (o order) parse(pair string) (exchange.Order, error) {
	out := exchange.Order{ID: fmt.Sprint(o.ID), ClientID: o.ClientID, Pair: pair, Side: exchange.Side(strings.ToLower(o.Side))}
	fail := func(what string) (exchange.Order, error) {
		return exchange.Order{}, fmt.Errorf("order %s: %s tidak dikenali", o.ClientID, what)
	}
	if !strings.EqualFold(o.Symbol, symbol(pair)) {
		return fail("pair")
	}
	if out.Side != exchange.Buy && out.Side != exchange.Sell {
		return fail("side")
	}
	switch strings.ToUpper(o.Status) {
	case "NEW", "PARTIALLY_FILLED":
		out.Status = exchange.Open
	case "FILLED":
		out.Status = exchange.Filled
	case "CANCELLED", "CANCELED", "REJECTED":
		out.Status = exchange.Cancelled
	default:
		return fail("status")
	}
	qty := o.Qty
	if qty == nil {
		qty = o.HistQty
	}
	if qty == nil || o.Filled == nil || *qty <= 0 || *o.Filled < 0 || *o.Filled > *qty*(1+1e-9) {
		return fail("jumlah")
	}
	out.Qty, out.FilledQty = float64(*qty), float64(*o.Filled)
	// Harga pada order market bukan harga transaksinya.
	if strings.EqualFold(o.Type, "LIMIT") {
		if p, err := strconv.ParseFloat(fmt.Sprint(o.Price), 64); err == nil && exchange.Positive(p) {
			out.Price = p
		}
	}
	return out, nil
}

func (t *Trader) OrderByClientID(ctx context.Context, pair, clientID string) (exchange.Order, error) {
	var r order
	for {
		r = order{}
		err := t.p.do(ctx, http.MethodGet, orderPath, url.Values{"symbol": {symbol(pair)}, "origClientOrderId": {clientID}}, &r)
		if err == nil {
			break
		}
		if !exchange.NotFound(err) {
			return exchange.Order{}, err
		}
		t.mu.Lock()
		fresh := time.Since(t.fresh[clientID]) < freshFor
		t.mu.Unlock()
		if fresh {
			if err := sleep(ctx, freshRetry); err != nil {
				return exchange.Order{}, err
			}
			continue
		}
		// "Tidak ditemukan" juga berarti "belum tersedia", jadi riwayat ikut diperiksa.
		old, herr := t.fromHistory(ctx, pair, clientID)
		if herr != nil {
			return exchange.Order{}, herr
		}
		if old == nil {
			return exchange.Order{}, err
		}
		r = *old
		break
	}
	if r.ClientID != clientID {
		return exchange.Order{}, fmt.Errorf("bursa mengembalikan order lain untuk %s", clientID)
	}
	o, err := r.parse(pair)
	if err == nil && o.Price == 0 && o.FilledQty > 0 {
		o.Price = t.averagePrice(ctx, pair, o)
	}
	return o, err
}

func (t *Trader) fromHistory(ctx context.Context, pair, clientID string) (*order, error) {
	var r struct {
		Data *[]order `json:"data"`
	}
	err := t.p.do(ctx, http.MethodGet, "/api/v2/order/histories", url.Values{"symbol": {symbol(pair)},
		"startTime": {strconv.FormatInt(time.Now().Add(-historyRange).UnixMilli(), 10)}, "limit": {strconv.Itoa(historyLimit)}}, &r)
	if err != nil {
		// Bukan bukti bahwa ordernya tidak ada atau ditolak.
		return nil, fmt.Errorf("riwayat order: %v", err)
	}
	if r.Data == nil {
		return nil, errors.New("riwayat order: daftar tidak ada")
	}
	for i, o := range *r.Data {
		if o.ClientID == clientID {
			return &(*r.Data)[i], nil
		}
	}
	if len(*r.Data) >= historyLimit {
		return nil, errors.New("riwayat order: terlalu panjang untuk memastikan order tidak ada")
	}
	return nil, nil
}

// averagePrice menghitung harga rata-rata dari transaksi, atau 0 bila belum lengkap.
func (t *Trader) averagePrice(ctx context.Context, pair string, o exchange.Order) float64 {
	var r struct {
		Data []struct {
			ClientID string `json:"clientOrderId"`
			Price    number `json:"price"`
			Qty      number `json:"qty"`
		} `json:"data"`
	}
	if t.p.do(ctx, http.MethodGet, "/api/v2/myTrades", url.Values{"symbol": {symbol(pair)}, "clientOrderId": {o.ClientID}}, &r) != nil {
		return 0
	}
	qty, value := 0.0, 0.0
	for _, f := range r.Data {
		if f.ClientID == o.ClientID {
			qty, value = qty+float64(f.Qty), value+float64(f.Qty*f.Price)
		}
	}
	if qty <= 0 || math.Abs(qty-o.FilledQty) > o.FilledQty*1e-6 {
		return 0
	}
	return value / qty
}

func (t *Trader) OpenOrders(ctx context.Context, pair string) ([]exchange.Order, error) {
	var r []order
	if err := t.p.do(ctx, http.MethodGet, "/api/v2/openOrders", url.Values{"symbol": {symbol(pair)}}, &r); err != nil {
		return nil, err
	}
	if r == nil {
		return nil, errors.New("openOrders: daftar order tidak ada")
	}
	out := make([]exchange.Order, 0, len(r))
	for _, o := range r {
		p, err := o.parse(pair)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

func (t *Trader) Cancel(ctx context.Context, pair, clientID string) error {
	var r struct{}
	return t.p.do(ctx, http.MethodDelete, orderPath, url.Values{"symbol": {symbol(pair)}, "origClientOrderId": {clientID}}, &r)
}
