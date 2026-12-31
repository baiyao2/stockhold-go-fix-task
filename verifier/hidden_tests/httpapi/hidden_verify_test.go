package httpapi_test

// Hidden HTTP verifier tests: they drive the public JSON API over httptest and
// never touch internal fields, so any correct implementation passes.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"example.com/stockhold/internal/clock"
	"example.com/stockhold/internal/httpapi"
	"example.com/stockhold/internal/inventory"
)

func newTestServer(t *testing.T) (*httptest.Server, *clock.Fake) {
	t.Helper()
	clk := clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	svc := inventory.NewService(inventory.NewMemStore(), clk)
	srv := httptest.NewServer(httpapi.New(svc))
	t.Cleanup(srv.Close)
	return srv, clk
}

func doJSON(t *testing.T, method, url string, body any) (*http.Response, map[string]any) {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatalf("encode: %v", err)
		}
	}
	req, err := http.NewRequest(method, url, &buf)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp, out
}

func TestHiddenHTTP_ReserveReplayAndMismatch(t *testing.T) {
	srv, _ := newTestServer(t)
	doJSON(t, "POST", srv.URL+"/v1/stock", map[string]any{"sku": "sku-a", "on_hand": 10})
	body := map[string]any{"sku": "sku-a", "qty": 2, "ttl_seconds": 60, "idempotency_key": "http-key"}
	resp1, out1 := doJSON(t, "POST", srv.URL+"/v1/reservations", body)
	if resp1.StatusCode != 201 {
		t.Fatalf("first reserve status %d (%v)", resp1.StatusCode, out1)
	}
	resp2, out2 := doJSON(t, "POST", srv.URL+"/v1/reservations", body)
	if resp2.StatusCode != 200 {
		t.Fatalf("replay status %d (%v), want 200", resp2.StatusCode, out2)
	}
	if out1["id"] != out2["id"] {
		t.Fatalf("replay created a new reservation: %v vs %v", out1["id"], out2["id"])
	}
	bad := map[string]any{"sku": "sku-a", "qty": 5, "ttl_seconds": 60, "idempotency_key": "http-key"}
	resp3, out3 := doJSON(t, "POST", srv.URL+"/v1/reservations", bad)
	if resp3.StatusCode != 409 {
		t.Fatalf("mismatched replay status %d (%v), want 409", resp3.StatusCode, out3)
	}
	_, st := doJSON(t, "GET", srv.URL+"/v1/stock/sku-a", nil)
	if st["held"] != float64(2) {
		t.Fatalf("held should be 2, got %v", st["held"])
	}
}

func TestHiddenHTTP_ExpiredConfirmIsGone(t *testing.T) {
	srv, clk := newTestServer(t)
	doJSON(t, "POST", srv.URL+"/v1/stock", map[string]any{"sku": "sku-a", "on_hand": 5})
	resp, out := doJSON(t, "POST", srv.URL+"/v1/reservations", map[string]any{"sku": "sku-a", "qty": 2, "ttl_seconds": 10})
	if resp.StatusCode != 201 {
		t.Fatalf("reserve status %d (%v)", resp.StatusCode, out)
	}
	id, _ := out["id"].(string)
	clk.Advance(11 * time.Second)
	resp2, out2 := doJSON(t, "POST", srv.URL+"/v1/reservations/"+id+"/confirm", nil)
	if resp2.StatusCode != 410 {
		t.Fatalf("expired confirm status %d (%v), want 410", resp2.StatusCode, out2)
	}
	_, st := doJSON(t, "GET", srv.URL+"/v1/stock/sku-a", nil)
	if st["held"] != float64(0) || st["on_hand"] != float64(5) {
		t.Fatalf("stock after expired confirm: %v", st)
	}
	_, res := doJSON(t, "GET", srv.URL+"/v1/reservations/"+id, nil)
	if res["status"] != "expired" {
		t.Fatalf("reservation should be expired, got %v", res["status"])
	}
}

func TestHiddenHTTP_ReleaseTwiceConflict(t *testing.T) {
	srv, _ := newTestServer(t)
	doJSON(t, "POST", srv.URL+"/v1/stock", map[string]any{"sku": "sku-a", "on_hand": 5})
	_, out := doJSON(t, "POST", srv.URL+"/v1/reservations", map[string]any{"sku": "sku-a", "qty": 1, "ttl_seconds": 60})
	id, _ := out["id"].(string)
	resp1, _ := doJSON(t, "POST", srv.URL+"/v1/reservations/"+id+"/release", nil)
	if resp1.StatusCode != 200 {
		t.Fatalf("release status %d", resp1.StatusCode)
	}
	resp2, _ := doJSON(t, "POST", srv.URL+"/v1/reservations/"+id+"/release", nil)
	if resp2.StatusCode != 409 {
		t.Fatalf("second release status %d, want 409", resp2.StatusCode)
	}
	_, st := doJSON(t, "GET", srv.URL+"/v1/stock/sku-a", nil)
	if st["held"] != float64(0) || st["available"] != float64(5) {
		t.Fatalf("stock after double release: %v", st)
	}
}

func TestHiddenHTTP_ValidationAndNotFound(t *testing.T) {
	srv, _ := newTestServer(t)
	doJSON(t, "POST", srv.URL+"/v1/stock", map[string]any{"sku": "sku-a", "on_hand": 5})
	resp, _ := doJSON(t, "POST", srv.URL+"/v1/reservations", map[string]any{"sku": "sku-a", "qty": 0, "ttl_seconds": 60})
	if resp.StatusCode != 400 {
		t.Fatalf("qty 0 status %d, want 400", resp.StatusCode)
	}
	resp2, _ := doJSON(t, "POST", srv.URL+"/v1/reservations", map[string]any{"sku": "nope", "qty": 1, "ttl_seconds": 60})
	if resp2.StatusCode != 404 {
		t.Fatalf("unknown sku status %d, want 404", resp2.StatusCode)
	}
	resp3, _ := doJSON(t, "GET", srv.URL+"/v1/reservations/res-999999", nil)
	if resp3.StatusCode != 404 {
		t.Fatalf("unknown reservation status %d, want 404", resp3.StatusCode)
	}
}

func TestHiddenHTTP_ConcurrentNoOversell(t *testing.T) {
	srv, _ := newTestServer(t)
	doJSON(t, "POST", srv.URL+"/v1/stock", map[string]any{"sku": "sku-a", "on_hand": 4})
	var wg sync.WaitGroup
	var okCount atomic.Int64
	for i := 0; i < 24; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			body, _ := json.Marshal(map[string]any{"sku": "sku-a", "qty": 1, "ttl_seconds": 60, "idempotency_key": fmt.Sprintf("c-%d", i)})
			resp, err := http.Post(srv.URL+"/v1/reservations", "application/json", bytes.NewReader(body))
			if err == nil {
				resp.Body.Close()
				if resp.StatusCode == 201 {
					okCount.Add(1)
				}
			}
		}(i)
	}
	wg.Wait()
	if okCount.Load() > 4 {
		t.Fatalf("oversold over HTTP: %d created for stock 4", okCount.Load())
	}
	_, st := doJSON(t, "GET", srv.URL+"/v1/stock/sku-a", nil)
	if st["held"].(float64) > 4 || st["available"].(float64) < 0 {
		t.Fatalf("bad stock after concurrent HTTP reserves: %v", st)
	}
}

func TestHiddenHTTP_MetricsEndpoint(t *testing.T) {
	srv, _ := newTestServer(t)
	doJSON(t, "POST", srv.URL+"/v1/stock", map[string]any{"sku": "sku-a", "on_hand": 3})
	doJSON(t, "POST", srv.URL+"/v1/reservations", map[string]any{"sku": "sku-a", "qty": 1, "ttl_seconds": 60})
	resp, err := http.Get(srv.URL + "/metrics")
	if err != nil {
		t.Fatalf("metrics: %v", err)
	}
	defer resp.Body.Close()
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(resp.Body)
	text := buf.String()
	if !strings.Contains(text, "reserve_total 1") {
		t.Fatalf("metrics missing reserve_total: %q", text)
	}
}
