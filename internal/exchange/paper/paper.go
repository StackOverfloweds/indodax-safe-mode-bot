// Package paper adalah bursa simulasi: harga pasar asli, saldo dan order virtual.
package paper

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"sync"

	"safe-mode/internal/atomicfile"
	"safe-mode/internal/exchange"
)

// Order selesai yang lebih lama dari ini dibuang dari file state.
const keepOrders = 500

type state struct {
	NextID   int64
	Balances map[string]exchange.Balance
	Orders   []exchange.Order
}

func (s state) clone() state {
	b := make(map[string]exchange.Balance, len(s.Balances))
	for k, v := range s.Balances {
		b[k] = v
	}
	s.Balances = b
	s.Orders = append([]exchange.Order(nil), s.Orders...)
	return s
}

// Exchange memenuhi exchange.Exchange tanpa pernah mengirim order ke bursa.
// Penyederhanaan: order selalu terisi penuh dan kedalaman pasar diabaikan.
type Exchange struct {
	exchange.MarketData
	path string
	mu   sync.Mutex
	st   state
}

var _ exchange.Exchange = (*Exchange)(nil)

// New memuat state dari path, atau memulai dengan saldo idr bila file belum ada.
func New(md exchange.MarketData, path string, idr float64) (*Exchange, error) {
	e := &Exchange{MarketData: md, path: path}
	err := atomicfile.ReadJSON(path, &e.st)
	if errors.Is(err, os.ErrNotExist) {
		e.st = state{NextID: 1, Balances: map[string]exchange.Balance{"idr": {Free: idr}}}
		return e, atomicfile.WriteJSON(path, e.st)
	}
	if err != nil {
		return nil, fmt.Errorf("membaca state simulasi: %w", err)
	}
	if e.st.Balances == nil || e.st.NextID < 1 {
		return nil, fmt.Errorf("state simulasi %s rusak", path)
	}
	return e, nil
}

// commit menyimpan ke disk lebih dulu agar memori dan file tidak pernah berbeda.
func (e *Exchange) commit(s state) error {
	if err := atomicfile.WriteJSON(e.path, s); err != nil {
		return err
	}
	e.st = s
	return nil
}

// Ticker mengambil harga asli lalu mengisi order limit yang tersentuh harga itu.
func (e *Exchange) Ticker(ctx context.Context, pair string) (exchange.Ticker, error) {
	t, err := e.MarketData.Ticker(ctx, pair)
	if err != nil {
		return t, err
	}
	r, err := e.Rules(ctx, pair)
	if err != nil {
		return t, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	s, changed := e.st.clone(), false
	for i := range s.Orders {
		o := &s.Orders[i]
		if o.Pair != pair || o.Status != exchange.Open {
			continue
		}
		if (o.Side == exchange.Buy && t.Ask <= o.Price) || (o.Side == exchange.Sell && t.Bid >= o.Price) {
			s.release(o)
			s.fill(o, o.Price, r.MakerFee, r.SellTax)
			changed = true
		}
	}
	if changed {
		err = e.commit(s)
	}
	return t, err
}

func (e *Exchange) Balances(context.Context) (map[string]exchange.Balance, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.st.clone().Balances, nil
}

func (e *Exchange) Place(ctx context.Context, q exchange.OrderRequest) (string, error) {
	r, err := e.Rules(ctx, q.Pair)
	if err != nil {
		return "", fmt.Errorf("%w: aturan pair: %v", exchange.ErrInvalidOrder, err)
	}
	if err := r.Validate(q); err != nil {
		return "", err
	}
	t, err := e.MarketData.Ticker(ctx, q.Pair)
	if err != nil {
		return "", err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.st.find(q.ClientID) >= 0 {
		return "", fmt.Errorf("%w: %s", exchange.ErrDuplicateID, q.ClientID)
	}
	s := e.st.clone()
	o := exchange.Order{ID: strconv.FormatInt(s.NextID, 10), ClientID: q.ClientID, Pair: q.Pair,
		Side: q.Side, Price: q.Price, Qty: q.Qty, Status: exchange.Open}
	s.NextID++

	price, crosses := t.Bid, q.Type == exchange.Market || t.Bid >= q.Price
	if q.Side == exchange.Buy {
		price, crosses = t.Ask, t.Ask <= q.Price
	}
	if crosses {
		o.Price = price
	}
	cur, amount := cost(o)
	if s.Balances[cur].Free < amount {
		return "", &exchange.APIError{Code: "insufficient_balance", Message: "saldo " + cur + " tidak cukup"}
	}
	if crosses {
		s.fill(&o, price, r.TakerFee, r.SellTax)
	} else {
		b := s.Balances[cur]
		s.Balances[cur] = exchange.Balance{Free: b.Free - amount, Held: b.Held + amount}
	}
	s.Orders = append(s.Orders, o)
	s.prune()
	if err := e.commit(s); err != nil {
		return "", err
	}
	return o.ID, nil
}

func (e *Exchange) OrderByClientID(_ context.Context, pair, clientID string) (exchange.Order, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if i := e.st.find(clientID); i >= 0 && e.st.Orders[i].Pair == pair {
		return e.st.Orders[i], nil
	}
	return exchange.Order{}, notFound()
}

func (e *Exchange) OpenOrders(_ context.Context, pair string) ([]exchange.Order, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := []exchange.Order{}
	for _, o := range e.st.Orders {
		if o.Pair == pair && o.Status == exchange.Open {
			out = append(out, o)
		}
	}
	return out, nil
}

func (e *Exchange) Cancel(_ context.Context, pair, clientID string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	i := e.st.find(clientID)
	if i < 0 || e.st.Orders[i].Pair != pair || e.st.Orders[i].Status != exchange.Open {
		return notFound()
	}
	s := e.st.clone()
	s.release(&s.Orders[i])
	s.Orders[i].Status = exchange.Cancelled
	return e.commit(s)
}

func notFound() error {
	return &exchange.APIError{Code: "order_not_found", Message: "order tidak ditemukan"}
}

func (s *state) find(clientID string) int {
	for i, o := range s.Orders {
		if o.ClientID == clientID {
			return i
		}
	}
	return -1
}

func cost(o exchange.Order) (string, float64) {
	if o.Side == exchange.Buy {
		return "idr", o.Price * o.Qty
	}
	return exchange.Coin(o.Pair), o.Qty
}

// release memindahkan dana order terbuka dari tertahan ke bebas.
func (s *state) release(o *exchange.Order) {
	cur, amount := cost(*o)
	b := s.Balances[cur]
	s.Balances[cur] = exchange.Balance{Free: b.Free + amount, Held: max(0, b.Held-amount)}
}

func (s *state) fill(o *exchange.Order, price, fee, tax float64) {
	coin := exchange.Coin(o.Pair)
	c, idr := s.Balances[coin], s.Balances["idr"]
	if o.Side == exchange.Buy {
		idr.Free = max(0, idr.Free-price*o.Qty)
		c.Free += o.Qty * (1 - fee)
	} else {
		c.Free = max(0, c.Free-o.Qty)
		idr.Free += price * o.Qty * (1 - fee - tax)
	}
	s.Balances[coin], s.Balances["idr"] = c, idr
	o.Price, o.FilledQty, o.Status = price, o.Qty, exchange.Filled
}

func (s *state) prune() {
	drop := len(s.Orders) - keepOrders
	kept := s.Orders[:0]
	for _, o := range s.Orders {
		if drop > 0 && o.Status != exchange.Open {
			drop--
			continue
		}
		kept = append(kept, o)
	}
	s.Orders = kept
}
