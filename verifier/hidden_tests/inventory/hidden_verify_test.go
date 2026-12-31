package inventory_test

// Hidden verifier tests for the stockhold bug-fixing task.
// They only use the exported service API and the injectable clock, so any
// correct implementation passes regardless of how it is structured inside.

import (
	"context"
	"errors"
	"runtime"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"example.com/stockhold/internal/clock"
	"example.com/stockhold/internal/inventory"
)

func newSvc(t *testing.T) (*inventory.Service, *clock.Fake) {
	t.Helper()
	clk := clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	svc := inventory.NewService(inventory.NewMemStore(), clk)
	return svc, clk
}

func mustSetStock(t *testing.T, svc *inventory.Service, sku string, n int) {
	t.Helper()
	if err := svc.SetStock(sku, n); err != nil {
		t.Fatalf("SetStock(%s, %d): %v", sku, n, err)
	}
}

func mustReserve(t *testing.T, svc *inventory.Service, sku string, qty int, ttl time.Duration, key string) inventory.Reservation {
	t.Helper()
	r, _, err := svc.Reserve(context.Background(), inventory.ReserveInput{SKU: sku, Qty: qty, TTL: ttl, IdempotencyKey: key})
	if err != nil {
		t.Fatalf("Reserve(%s, %d): %v", sku, qty, err)
	}
	return r
}

// TestHidden_ConcurrentReserveNoOversell: concurrent holds must never oversell.
func TestHidden_ConcurrentReserveNoOversell(t *testing.T) {
	svc, _ := newSvc(t)
	mustSetStock(t, svc, "sku-a", 5)
	var wg sync.WaitGroup
	var ok atomic.Int64
	for i := 0; i < 40; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, _, err := svc.Reserve(context.Background(), inventory.ReserveInput{
				SKU: "sku-a", Qty: 1, TTL: time.Minute, IdempotencyKey: "k-" + strconv.Itoa(i),
			})
			if err == nil {
				ok.Add(1)
			}
		}(i)
	}
	wg.Wait()
	st, err := svc.Stock("sku-a")
	if err != nil {
		t.Fatalf("Stock: %v", err)
	}
	if ok.Load() > 5 {
		t.Fatalf("oversold: %d reservations succeeded for stock 5", ok.Load())
	}
	if st.Held != int(ok.Load()) || st.Held > 5 || st.Available < 0 {
		t.Fatalf("bad stock after concurrent reserves: %+v (successful=%d)", st, ok.Load())
	}
	if st.Available != st.OnHand-st.Held {
		t.Fatalf("available mismatch: %+v", st)
	}
}

// TestHidden_IdempotentReplayReturnsSameReservation: same key + same body holds once.
func TestHidden_IdempotentReplayReturnsSameReservation(t *testing.T) {
	svc, _ := newSvc(t)
	mustSetStock(t, svc, "sku-a", 10)
	in := inventory.ReserveInput{SKU: "sku-a", Qty: 3, TTL: time.Minute, IdempotencyKey: "same-key"}
	r1, created1, err := svc.Reserve(context.Background(), in)
	if err != nil || !created1 {
		t.Fatalf("first reserve: err=%v created=%v", err, created1)
	}
	r2, created2, err := svc.Reserve(context.Background(), in)
	if err != nil {
		t.Fatalf("replay: %v", err)
	}
	if created2 {
		t.Fatalf("replay must not create a new reservation")
	}
	if r2.ID != r1.ID {
		t.Fatalf("replay returned different id: %s vs %s", r2.ID, r1.ID)
	}
	st, _ := svc.Stock("sku-a")
	if st.Held != 3 {
		t.Fatalf("held should be 3 after replay, got %d", st.Held)
	}
}

// TestHidden_IdempotencyMismatch: same key with a different body is rejected.
func TestHidden_IdempotencyMismatch(t *testing.T) {
	svc, _ := newSvc(t)
	mustSetStock(t, svc, "sku-a", 10)
	mustReserve(t, svc, "sku-a", 2, time.Minute, "key-x")
	_, _, err := svc.Reserve(context.Background(), inventory.ReserveInput{SKU: "sku-a", Qty: 4, TTL: time.Minute, IdempotencyKey: "key-x"})
	if !errors.Is(err, inventory.ErrIdempotencyMismatch) {
		t.Fatalf("want ErrIdempotencyMismatch, got %v", err)
	}
	st, _ := svc.Stock("sku-a")
	if st.Held != 2 {
		t.Fatalf("held should stay 2, got %d", st.Held)
	}
}

// TestHidden_IdempotencyAfterFailedReserve: a failed reserve must not burn the key.
func TestHidden_IdempotencyAfterFailedReserve(t *testing.T) {
	svc, _ := newSvc(t)
	mustSetStock(t, svc, "sku-a", 1)
	_, _, err := svc.Reserve(context.Background(), inventory.ReserveInput{SKU: "sku-a", Qty: 5, TTL: time.Minute, IdempotencyKey: "retry-key"})
	if !errors.Is(err, inventory.ErrConflict) {
		t.Fatalf("want ErrConflict, got %v", err)
	}
	mustSetStock(t, svc, "sku-a", 5)
	r, created, err := svc.Reserve(context.Background(), inventory.ReserveInput{SKU: "sku-a", Qty: 5, TTL: time.Minute, IdempotencyKey: "retry-key"})
	if err != nil || !created {
		t.Fatalf("retry with the same key after restock: err=%v created=%v", err, created)
	}
	if r.Status != inventory.StatusHeld {
		t.Fatalf("unexpected status %q", r.Status)
	}
}

// TestHidden_ConfirmExpiredFails: confirming an overdue hold fails with ErrExpired,
// marks it expired and frees the stock exactly once.
func TestHidden_ConfirmExpiredFails(t *testing.T) {
	svc, clk := newSvc(t)
	mustSetStock(t, svc, "sku-a", 4)
	r := mustReserve(t, svc, "sku-a", 2, 10*time.Second, "")
	clk.Advance(11 * time.Second)
	_, err := svc.Confirm(context.Background(), r.ID)
	if !errors.Is(err, inventory.ErrExpired) {
		t.Fatalf("want ErrExpired, got %v", err)
	}
	got, err := svc.Get(r.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Status != inventory.StatusExpired {
		t.Fatalf("status should be expired, got %q", got.Status)
	}
	st, _ := svc.Stock("sku-a")
	if st.OnHand != 4 || st.Held != 0 || st.Available != 4 {
		t.Fatalf("stock after expired confirm: %+v", st)
	}
	if n, err := svc.Sweep(context.Background()); err != nil || n != 0 {
		t.Fatalf("sweep after expired confirm: n=%d err=%v", n, err)
	}
	st2, _ := svc.Stock("sku-a")
	if st2 != st {
		t.Fatalf("stock changed by extra sweep: %+v vs %+v", st2, st)
	}
}

// TestHidden_SweepExpiresOnlyOverdueHolds: sweep expires held overdue reservations,
// leaves confirmed sales alone and is idempotent.
func TestHidden_SweepExpiresOnlyOverdueHolds(t *testing.T) {
	svc, clk := newSvc(t)
	mustSetStock(t, svc, "sku-a", 10)
	a := mustReserve(t, svc, "sku-a", 2, 10*time.Second, "")
	b := mustReserve(t, svc, "sku-a", 3, 10*time.Second, "")
	if _, err := svc.Confirm(context.Background(), b.ID); err != nil {
		t.Fatalf("confirm b: %v", err)
	}
	clk.Advance(11 * time.Second)
	n, err := svc.Sweep(context.Background())
	if err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if n != 1 {
		t.Fatalf("want 1 expired, got %d", n)
	}
	ga, _ := svc.Get(a.ID)
	gb, _ := svc.Get(b.ID)
	if ga.Status != inventory.StatusExpired {
		t.Fatalf("a should be expired, got %q", ga.Status)
	}
	if gb.Status != inventory.StatusConfirmed {
		t.Fatalf("b must stay confirmed, got %q", gb.Status)
	}
	st, _ := svc.Stock("sku-a")
	if st.OnHand != 7 || st.Held != 0 || st.Available != 7 {
		t.Fatalf("stock after sweep: %+v", st)
	}
	n2, _ := svc.Sweep(context.Background())
	if n2 != 0 {
		t.Fatalf("second sweep expired %d, want 0", n2)
	}
	st2, _ := svc.Stock("sku-a")
	if st2 != st {
		t.Fatalf("stock changed on second sweep: %+v vs %+v", st2, st)
	}
}

// TestHidden_ReleaseOnlyOnce: release is valid only from held, and only once.
func TestHidden_ReleaseOnlyOnce(t *testing.T) {
	svc, _ := newSvc(t)
	mustSetStock(t, svc, "sku-a", 5)
	r := mustReserve(t, svc, "sku-a", 2, time.Minute, "")
	if _, err := svc.Release(context.Background(), r.ID); err != nil {
		t.Fatalf("first release: %v", err)
	}
	if _, err := svc.Release(context.Background(), r.ID); !errors.Is(err, inventory.ErrConflict) {
		t.Fatalf("second release: want ErrConflict, got %v", err)
	}
	st, _ := svc.Stock("sku-a")
	if st.Held != 0 || st.OnHand != 5 || st.Available != 5 {
		t.Fatalf("stock after double release: %+v", st)
	}
	c := mustReserve(t, svc, "sku-a", 1, time.Minute, "")
	if _, err := svc.Confirm(context.Background(), c.ID); err != nil {
		t.Fatalf("confirm: %v", err)
	}
	if _, err := svc.Release(context.Background(), c.ID); !errors.Is(err, inventory.ErrConflict) {
		t.Fatalf("release after confirm: want ErrConflict, got %v", err)
	}
	st2, _ := svc.Stock("sku-a")
	if st2.OnHand != 4 || st2.Held != 0 {
		t.Fatalf("stock after release of confirmed: %+v", st2)
	}
}

// TestHidden_ConfirmOnlyOnce: a sale is deducted once even if confirm is retried.
func TestHidden_ConfirmOnlyOnce(t *testing.T) {
	svc, _ := newSvc(t)
	mustSetStock(t, svc, "sku-a", 5)
	r := mustReserve(t, svc, "sku-a", 2, time.Minute, "")
	if _, err := svc.Confirm(context.Background(), r.ID); err != nil {
		t.Fatalf("first confirm: %v", err)
	}
	if _, err := svc.Confirm(context.Background(), r.ID); !errors.Is(err, inventory.ErrConflict) {
		t.Fatalf("second confirm: want ErrConflict, got %v", err)
	}
	st, _ := svc.Stock("sku-a")
	if st.OnHand != 3 || st.Held != 0 || st.Available != 3 {
		t.Fatalf("stock after double confirm: %+v", st)
	}
}

// TestHidden_SweeperStopsOnCancel: the background sweeper exits on ctx cancel and
// still expires overdue holds using the injected clock while running.
func TestHidden_SweeperStopsOnCancel(t *testing.T) {
	svc, clk := newSvc(t)
	mustSetStock(t, svc, "sku-a", 1)
	runtime.GC()
	time.Sleep(20 * time.Millisecond)
	base := runtime.NumGoroutine()
	for i := 0; i < 12; i++ {
		ctx, cancel := context.WithCancel(context.Background())
		svc.StartSweeper(ctx, 5*time.Millisecond)
		cancel()
	}
	deadline := time.Now().Add(2 * time.Second)
	for runtime.NumGoroutine() > base+2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := runtime.NumGoroutine(); got > base+2 {
		t.Fatalf("sweeper goroutines leaked: base=%d after=%d", base, got)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	svc.StartSweeper(ctx, 5*time.Millisecond)
	r := mustReserve(t, svc, "sku-a", 1, 10*time.Second, "")
	clk.Advance(11 * time.Second)
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		g, err := svc.Get(r.ID)
		if err == nil && g.Status == inventory.StatusExpired {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("running sweeper did not expire the overdue hold")
}

// TestHidden_StockInvariantsMixedWorkload: mixed concurrent workload keeps stock invariants.
func TestHidden_StockInvariantsMixedWorkload(t *testing.T) {
	svc, clk := newSvc(t)
	mustSetStock(t, svc, "sku-a", 20)
	mustSetStock(t, svc, "sku-b", 20)
	var wg sync.WaitGroup
	for i := 0; i < 24; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			sku := "sku-a"
			if i%2 == 1 {
				sku = "sku-b"
			}
			ctx := context.Background()
			r, _, err := svc.Reserve(ctx, inventory.ReserveInput{
				SKU: sku, Qty: 1 + i%3, TTL: time.Duration(5+i%7) * time.Second, IdempotencyKey: "m-" + strconv.Itoa(i),
			})
			if err != nil {
				return
			}
			switch i % 4 {
			case 0:
				_, _ = svc.Confirm(ctx, r.ID)
			case 1:
				_, _ = svc.Release(ctx, r.ID)
			}
		}(i)
	}
	wg.Wait()
	clk.Advance(time.Hour)
	_, _ = svc.Sweep(context.Background())
	for _, sku := range []string{"sku-a", "sku-b"} {
		st, err := svc.Stock(sku)
		if err != nil {
			t.Fatalf("Stock(%s): %v", sku, err)
		}
		if st.Held < 0 || st.Available < 0 || st.OnHand < 0 {
			t.Fatalf("negative stock for %s: %+v", sku, st)
		}
		if st.Available != st.OnHand-st.Held {
			t.Fatalf("available mismatch for %s: %+v", sku, st)
		}
	}
}
