package inventory

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"example.com/stockhold/internal/clock"
)

// Service is an alternative correct implementation used to prove the hidden
// tests accept a different design: it uses a sync.RWMutex (readers run
// concurrently), wraps domain errors with fmt.Errorf("%w"), and formats
// reservation ids as "hold-NNNNNN" instead of "res-NNNNNN".
type Service struct {
	mu      sync.RWMutex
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
		return fmt.Errorf("set stock %q: %w", sku, ErrInvalid)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, _ := s.store.GetStock(sku)
	if cur.Held > onHand {
		return fmt.Errorf("set stock %q to %d below held %d: %w", sku, onHand, cur.Held, ErrConflict)
	}
	cur.SKU = sku
	cur.OnHand = onHand
	cur.Available = onHand - cur.Held
	s.store.SetStock(cur)
	return nil
}

// Stock returns the current position of sku.
func (s *Service) Stock(sku string) (Stock, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	st, ok := s.store.GetStock(sku)
	if !ok {
		return Stock{}, fmt.Errorf("stock %q: %w", sku, ErrNotFound)
	}
	st.Available = st.OnHand - st.Held
	return st, nil
}

// Get returns one reservation by id.
func (s *Service) Get(id string) (Reservation, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	r, ok := s.store.GetReservation(id)
	if !ok {
		return Reservation{}, fmt.Errorf("reservation %q: %w", id, ErrNotFound)
	}
	return r, nil
}

// Reserve holds qty units of sku for ttl and returns the reservation. The
// second result is false when the call replayed an idempotency key.
func (s *Service) Reserve(ctx context.Context, in ReserveInput) (Reservation, bool, error) {
	if in.SKU == "" || in.Qty <= 0 || in.TTL <= 0 {
		return Reservation{}, false, fmt.Errorf("reserve %+v: %w", in, ErrInvalid)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if in.IdempotencyKey != "" {
		if id, ok := s.store.GetIdempotency(in.IdempotencyKey); ok {
			if r, ok2 := s.store.GetReservation(id); ok2 {
				if r.SKU != in.SKU || r.Qty != in.Qty {
					return Reservation{}, false, fmt.Errorf("idempotency key %q: %w", in.IdempotencyKey, ErrIdempotencyMismatch)
				}
				return r, false, nil
			}
		}
	}
	st, ok := s.store.GetStock(in.SKU)
	if !ok {
		return Reservation{}, false, fmt.Errorf("stock %q: %w", in.SKU, ErrNotFound)
	}
	if st.OnHand-st.Held < in.Qty {
		s.metrics["conflict_total"]++
		return Reservation{}, false, fmt.Errorf("reserve %d of %s: %w", in.Qty, in.SKU, ErrConflict)
	}
	now := s.clock.Now()
	r := Reservation{
		ID:             fmt.Sprintf("hold-%06d", s.seq.Add(1)),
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
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.store.GetReservation(id)
	if !ok {
		return Reservation{}, fmt.Errorf("reservation %q: %w", id, ErrNotFound)
	}
	if r.Status != StatusHeld {
		return Reservation{}, fmt.Errorf("confirm %q from %s: %w", id, r.Status, ErrConflict)
	}
	if s.overdue(r) {
		s.finishLocked(r, StatusExpired)
		return Reservation{}, fmt.Errorf("confirm %q: %w", id, ErrExpired)
	}
	st, ok := s.store.GetStock(r.SKU)
	if !ok {
		return Reservation{}, fmt.Errorf("stock %q: %w", r.SKU, ErrNotFound)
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
// released, and only once. An overdue hold that has not been swept yet is
// released normally.
func (s *Service) Release(ctx context.Context, id string) (Reservation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.store.GetReservation(id)
	if !ok {
		return Reservation{}, fmt.Errorf("reservation %q: %w", id, ErrNotFound)
	}
	if r.Status != StatusHeld {
		return Reservation{}, fmt.Errorf("release %q from %s: %w", id, r.Status, ErrConflict)
	}
	s.finishLocked(r, StatusReleased)
	got, _ := s.store.GetReservation(id)
	return got, nil
}

// Sweep expires reservations whose ttl has passed and returns how many were expired.
func (s *Service) Sweep(ctx context.Context) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, r := range s.store.ListReservations() {
		if r.Status == StatusHeld && s.overdue(r) {
			s.finishLocked(r, StatusExpired)
			n++
		}
	}
	return n, nil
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
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(map[string]int, len(s.metrics))
	for k, v := range s.metrics {
		out[k] = v
	}
	return out
}

// overdue reports whether r has passed its ttl on the injected clock.
func (s *Service) overdue(r Reservation) bool {
	return !r.ExpiresAt.After(s.clock.Now())
}

// finishLocked returns the held quantity once and moves r to status.
// The caller must hold s.mu for writing.
func (s *Service) finishLocked(r Reservation, status Status) {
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
