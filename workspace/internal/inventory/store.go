package inventory

import "sync"

// Store is the persistence boundary of the service.
type Store interface {
	GetStock(sku string) (Stock, bool)
	SetStock(st Stock)
	GetReservation(id string) (Reservation, bool)
	PutReservation(r Reservation)
	ListReservations() []Reservation
	GetIdempotency(key string) (string, bool)
	PutIdempotency(key, id string)
}

// MemStore is the in-memory Store used by the service and by the tests.
// Every method is safe for concurrent use on its own, but a read followed by a
// write is not atomic: callers that need a transaction must serialize it.
type MemStore struct {
	mu           sync.RWMutex
	stock        map[string]Stock
	reservations map[string]Reservation
	idempotency  map[string]string
	order        []string
}

// NewMemStore returns an empty MemStore.
func NewMemStore() *MemStore {
	return &MemStore{
		stock:        map[string]Stock{},
		reservations: map[string]Reservation{},
		idempotency:  map[string]string{},
	}
}

func (m *MemStore) GetStock(sku string) (Stock, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	st, ok := m.stock[sku]
	return st, ok
}

func (m *MemStore) SetStock(st Stock) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.stock[st.SKU] = st
}

func (m *MemStore) GetReservation(id string) (Reservation, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	r, ok := m.reservations[id]
	return r, ok
}

func (m *MemStore) PutReservation(r Reservation) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.reservations[r.ID]; !exists {
		m.order = append(m.order, r.ID)
	}
	m.reservations[r.ID] = r
}

func (m *MemStore) ListReservations() []Reservation {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]Reservation, 0, len(m.order))
	for _, id := range m.order {
		out = append(out, m.reservations[id])
	}
	return out
}

func (m *MemStore) GetIdempotency(key string) (string, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	id, ok := m.idempotency[key]
	return id, ok
}

func (m *MemStore) PutIdempotency(key, id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.idempotency[key] = id
}
