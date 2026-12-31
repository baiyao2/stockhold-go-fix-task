package inventory

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"example.com/stockhold/internal/clock"
)

// Service implements the reservation rules on top of a Store and a Clock.
// All state transitions are serialized by mu so read-modify-write sequences
// (stock check -> hold, hold -> confirm, sweep -> expire) are atomic.
type Service struct {
	mu      sync.Mutex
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
	s.mu.Lock()
	defer s.mu.Unlock()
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
	s.mu.Lock()
	defer s.mu.Unlock()
	st, ok := s.store.GetStock(sku)
	if !ok {
		return Stock{}, ErrNotFound
	}
	st.Available = st.OnHand - st.Held
	return st, nil
}

// Get returns one reservation by id.
func (s *Service) Get(id string) (Reservation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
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
	s.mu.Lock()
	defer s.mu.Unlock()
	if in.IdempotencyKey != "" {
		if id, ok := s.store.GetIdempotency(in.IdempotencyKey); ok {
			if r, ok2 := s.store.GetReservation(id); ok2 {
				if r.SKU != in.SKU || r.Qty != in.Qty {
					return Reservation{}, false, ErrIdempotencyMismatch
				}
				return r, false, nil
			}
		}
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
// A hold whose ttl has passed can no longer be confirmed: it is expired and
// its stock is returned once, then ErrExpired is reported.
func (s *Service) Confirm(ctx context.Context, id string) (Reservation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.store.GetReservation(id)
	if !ok {
		return Reservation{}, ErrNotFound
	}
	if r.Status != StatusHeld {
		return Reservation{}, ErrConflict
	}
	if !r.ExpiresAt.After(s.clock.Now()) {
		s.releaseHeld(r, StatusExpired)
		return Reservation{}, ErrExpired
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

// Release gives held stock back to the pool. Only a held reservation can be
// released, and only once.
func (s *Service) Release(ctx context.Context, id string) (Reservation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.store.GetReservation(id)
	if !ok {
		return Reservation{}, ErrNotFound
	}
	if r.Status != StatusHeld {
		return Reservation{}, ErrConflict
	}
	s.releaseHeld(r, StatusReleased)
	got, _ := s.store.GetReservation(id)
	return got, nil
}

// Sweep expires reservations whose ttl has passed and returns how many were expired.
// Only held reservations are touched, so confirmed sales are never rolled back and
// a second sweep over the same data is a no-op.
func (s *Service) Sweep(ctx context.Context) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.clock.Now()
	n := 0
	for _, r := range s.store.ListReservations() {
		if r.Status != StatusHeld || r.ExpiresAt.After(now) {
			continue
		}
		s.releaseHeld(r, StatusExpired)
		n++
	}
	return n, nil
}

// releaseHeld returns the held quantity of r once and moves it to status.
// The caller must hold s.mu.
func (s *Service) releaseHeld(r Reservation, status Status) {
	if st, ok := s.store.GetStock(r.SKU); ok {
		st.Held -= r.Qty
		if st.Held < 0 {
			st.Held = 0
		}
		st.Available = st.OnHand - st.Held
		s.store.SetStock(st)
	}
	r.Status = status
	s.store.PutReservation(r)
}

// StartSweeper runs Sweep every interval in the background until ctx is done.
func (s *Service) StartSweeper(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = time.Second
	}
	go func() {
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				_, _ = s.Sweep(ctx)
			}
		}
	}()
}

// Metrics returns a snapshot of the service counters.
func (s *Service) Metrics() map[string]int {
	s.mu.Lock()
	defer s.mu.Unlock()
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
