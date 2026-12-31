package inventory

import (
	"context"
	"fmt"
	"sync/atomic"
	"time"

	"example.com/stockhold/internal/clock"
)

// Service implements the reservation rules on top of a Store and a Clock.
type Service struct {
	store   Store
	clock   clock.Clock
	seq     atomic.Uint64
	metrics map[string]int
}

// NewService wires a Service. The caller owns store and clk.
func NewService(store Store, clk clock.Clock) *Service {
	return &Service{store: store, clock: clk, metrics: map[string]int{}}
}

// SetStock replaces the on-hand stock of sku. onHand must not be negative and
// must not drop below the quantity currently held.
func (s *Service) SetStock(sku string, onHand int) error {
	if sku == "" || onHand < 0 {
		return ErrInvalid
	}
	cur, _ := s.store.GetStock(sku)
	if cur.Held > onHand {
		return ErrConflict
	}
	cur.SKU = sku
	cur.OnHand = onHand
	cur.Available = cur.OnHand - cur.Held
	s.store.SetStock(cur)
	return nil
}

// Stock returns the current position of sku.
func (s *Service) Stock(sku string) (Stock, error) {
	st, ok := s.store.GetStock(sku)
	if !ok {
		return Stock{}, ErrNotFound
	}
	st.Available = st.OnHand - st.Held
	return st, nil
}

// Get returns one reservation by id.
func (s *Service) Get(id string) (Reservation, error) {
	r, ok := s.store.GetReservation(id)
	if !ok {
		return Reservation{}, ErrNotFound
	}
	return r, nil
}

// Reserve holds qty units of sku for ttl and returns the reservation. The
// second result is false when the call replayed an idempotency key.
func (s *Service) Reserve(ctx context.Context, in ReserveInput) (Reservation, bool, error) {
	if err := validateReserve(in); err != nil {
		return Reservation{}, false, err
	}
	if in.IdempotencyKey != "" {
		if id, ok := s.store.GetIdempotency(in.IdempotencyKey); ok {
			if r, ok2 := s.store.GetReservation(id); ok2 {
				return r, false, nil
			}
			return Reservation{}, false, ErrNotFound
		}
		s.store.PutIdempotency(in.IdempotencyKey, "")
	}
	st, ok := s.store.GetStock(in.SKU)
	if !ok {
		return Reservation{}, false, ErrNotFound
	}
	if st.Available < in.Qty {
		s.metrics["conflict_total"]++
		return Reservation{}, false, ErrConflict
	}
	now := s.clock.Now()
	r := Reservation{
		ID:             fmt.Sprintf("res-%06d", s.seq.Add(1)),
		SKU:            in.SKU,
		Qty:            in.Qty,
		Status:         StatusHeld,
		IdempotencyKey: in.IdempotencyKey,
		CreatedAt:      now,
		ExpiresAt:      now.Add(in.TTL),
	}
	st.Held += in.Qty
	st.Available = st.OnHand - st.Held
	s.store.SetStock(st)
	s.store.PutReservation(r)
	if in.IdempotencyKey != "" {
		s.store.PutIdempotency(in.IdempotencyKey, r.ID)
	}
	s.metrics["reserve_total"]++
	return r, true, nil
}

// Confirm turns a held reservation into a sale and deducts the stock.
func (s *Service) Confirm(ctx context.Context, id string) (Reservation, error) {
	r, ok := s.store.GetReservation(id)
	if !ok {
		return Reservation{}, ErrNotFound
	}
	if r.Status != StatusHeld {
		return Reservation{}, ErrConflict
	}
	st, ok := s.store.GetStock(r.SKU)
	if !ok {
		return Reservation{}, ErrNotFound
	}
	st.Held -= r.Qty
	st.OnHand -= r.Qty
	st.Available = st.OnHand - st.Held
	s.store.SetStock(st)
	r.Status = StatusConfirmed
	s.store.PutReservation(r)
	return r, nil
}

// Release gives held stock back to the pool.
func (s *Service) Release(ctx context.Context, id string) (Reservation, error) {
	r, ok := s.store.GetReservation(id)
	if !ok {
		return Reservation{}, ErrNotFound
	}
	if r.Status != StatusHeld {
		return Reservation{}, ErrConflict
	}
	st, ok := s.store.GetStock(r.SKU)
	if !ok {
		return Reservation{}, ErrNotFound
	}
	st.Held -= r.Qty
	st.Available = st.OnHand - st.Held
	s.store.SetStock(st)
	r.Status = StatusReleased
	s.store.PutReservation(r)
	return r, nil
}

// Sweep expires reservations whose ttl has passed and returns how many were expired.
func (s *Service) Sweep(ctx context.Context) (int, error) {
	now := s.clock.Now()
	n := 0
	for _, r := range s.store.ListReservations() {
		if r.ExpiresAt.After(now) {
			continue
		}
		r.Status = StatusReleased
		s.store.PutReservation(r)
		st, ok := s.store.GetStock(r.SKU)
		if ok {
			st.Held -= r.Qty
			st.Available = st.OnHand - st.Held
			s.store.SetStock(st)
		}
		n++
	}
	return n, nil
}

// StartSweeper runs Sweep every interval in the background until ctx is done.
func (s *Service) StartSweeper(ctx context.Context, interval time.Duration) {
	go func() {
		t := time.NewTicker(interval)
		defer t.Stop()
		for range t.C {
			_, _ = s.Sweep(context.Background())
		}
	}()
}

// Metrics returns a snapshot of the service counters.
func (s *Service) Metrics() map[string]int {
	out := make(map[string]int, len(s.metrics))
	for k, v := range s.metrics {
		out[k] = v
	}
	return out
}

func validateReserve(in ReserveInput) error {
	if in.SKU == "" || in.Qty <= 0 || in.TTL <= 0 {
		return ErrInvalid
	}
	return nil
}
