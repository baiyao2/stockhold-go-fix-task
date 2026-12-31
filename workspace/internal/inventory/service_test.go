package inventory_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"example.com/stockhold/internal/clock"
	"example.com/stockhold/internal/inventory"
)

func newTestService() (*inventory.Service, *clock.Fake) {
	clk := clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	return inventory.NewService(inventory.NewMemStore(), clk), clk
}

func TestSetStockAndStock(t *testing.T) {
	svc, _ := newTestService()
	if err := svc.SetStock("sku-a", 10); err != nil {
		t.Fatalf("SetStock: %v", err)
	}
	st, err := svc.Stock("sku-a")
	if err != nil {
		t.Fatalf("Stock: %v", err)
	}
	if st.OnHand != 10 || st.Held != 0 || st.Available != 10 {
		t.Fatalf("unexpected stock: %+v", st)
	}
	if _, err := svc.Stock("missing"); !errors.Is(err, inventory.ErrNotFound) {
		t.Fatalf("want ErrNotFound for missing sku, got %v", err)
	}
	if err := svc.SetStock("", 1); !errors.Is(err, inventory.ErrInvalid) {
		t.Fatalf("want ErrInvalid for empty sku, got %v", err)
	}
	if err := svc.SetStock("sku-a", -1); !errors.Is(err, inventory.ErrInvalid) {
		t.Fatalf("want ErrInvalid for negative stock, got %v", err)
	}
}

func TestReserveConfirmHappyPath(t *testing.T) {
	svc, _ := newTestService()
	_ = svc.SetStock("sku-a", 10)
	r, created, err := svc.Reserve(context.Background(), inventory.ReserveInput{SKU: "sku-a", Qty: 3, TTL: time.Minute})
	if err != nil || !created {
		t.Fatalf("Reserve: err=%v created=%v", err, created)
	}
	if r.Status != inventory.StatusHeld || r.ID == "" {
		t.Fatalf("unexpected reservation: %+v", r)
	}
	st, _ := svc.Stock("sku-a")
	if st.Held != 3 || st.Available != 7 {
		t.Fatalf("stock after reserve: %+v", st)
	}
	got, err := svc.Confirm(context.Background(), r.ID)
	if err != nil {
		t.Fatalf("Confirm: %v", err)
	}
	if got.Status != inventory.StatusConfirmed {
		t.Fatalf("status after confirm: %q", got.Status)
	}
	st, _ = svc.Stock("sku-a")
	if st.OnHand != 7 || st.Held != 0 || st.Available != 7 {
		t.Fatalf("stock after confirm: %+v", st)
	}
	if _, err := svc.Confirm(context.Background(), "res-999999"); !errors.Is(err, inventory.ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
}

func TestReserveRejectsInvalidInput(t *testing.T) {
	svc, _ := newTestService()
	_ = svc.SetStock("sku-a", 10)
	cases := []inventory.ReserveInput{
		{SKU: "", Qty: 1, TTL: time.Minute},
		{SKU: "sku-a", Qty: 0, TTL: time.Minute},
		{SKU: "sku-a", Qty: -2, TTL: time.Minute},
		{SKU: "sku-a", Qty: 1, TTL: 0},
	}
	for _, in := range cases {
		if _, _, err := svc.Reserve(context.Background(), in); !errors.Is(err, inventory.ErrInvalid) {
			t.Fatalf("Reserve(%+v): want ErrInvalid, got %v", in, err)
		}
	}
}

func TestReserveConflictWhenInsufficient(t *testing.T) {
	svc, _ := newTestService()
	_ = svc.SetStock("sku-a", 2)
	if _, _, err := svc.Reserve(context.Background(), inventory.ReserveInput{SKU: "sku-a", Qty: 3, TTL: time.Minute}); !errors.Is(err, inventory.ErrConflict) {
		t.Fatalf("want ErrConflict, got %v", err)
	}
	if _, _, err := svc.Reserve(context.Background(), inventory.ReserveInput{SKU: "missing", Qty: 1, TTL: time.Minute}); !errors.Is(err, inventory.ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
}

func TestReleaseHappyPath(t *testing.T) {
	svc, _ := newTestService()
	_ = svc.SetStock("sku-a", 4)
	r, _, err := svc.Reserve(context.Background(), inventory.ReserveInput{SKU: "sku-a", Qty: 2, TTL: time.Minute})
	if err != nil {
		t.Fatalf("Reserve: %v", err)
	}
	got, err := svc.Release(context.Background(), r.ID)
	if err != nil {
		t.Fatalf("Release: %v", err)
	}
	if got.Status != inventory.StatusReleased {
		t.Fatalf("status after release: %q", got.Status)
	}
	st, _ := svc.Stock("sku-a")
	if st.Held != 0 || st.Available != 4 {
		t.Fatalf("stock after release: %+v", st)
	}
}

func TestIdempotentReplaySameReservation(t *testing.T) {
	svc, _ := newTestService()
	_ = svc.SetStock("sku-a", 10)
	in := inventory.ReserveInput{SKU: "sku-a", Qty: 2, TTL: time.Minute, IdempotencyKey: "key-1"}
	r1, created1, err := svc.Reserve(context.Background(), in)
	if err != nil || !created1 {
		t.Fatalf("first reserve: err=%v created=%v", err, created1)
	}
	r2, created2, err := svc.Reserve(context.Background(), in)
	if err != nil {
		t.Fatalf("replay: %v", err)
	}
	if created2 || r2.ID != r1.ID {
		t.Fatalf("replay should return the same reservation: created=%v id=%s vs %s", created2, r2.ID, r1.ID)
	}
	st, _ := svc.Stock("sku-a")
	if st.Held != 2 {
		t.Fatalf("held should be 2 after replay, got %d", st.Held)
	}
}
