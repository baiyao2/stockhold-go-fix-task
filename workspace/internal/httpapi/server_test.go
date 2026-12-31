package httpapi_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"example.com/stockhold/internal/clock"
	"example.com/stockhold/internal/httpapi"
	"example.com/stockhold/internal/inventory"
)

func newServer(t *testing.T) *httptest.Server {
	t.Helper()
	clk := clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	svc := inventory.NewService(inventory.NewMemStore(), clk)
	srv := httptest.NewServer(httpapi.New(svc))
	t.Cleanup(srv.Close)
	return srv
}

func call(t *testing.T, method, url string, body any) (*http.Response, map[string]any) {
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

func TestHealthz(t *testing.T) {
	srv := newServer(t)
	resp, out := call(t, "GET", srv.URL+"/healthz", nil)
	if resp.StatusCode != 200 || out["status"] != "ok" {
		t.Fatalf("healthz: %d %v", resp.StatusCode, out)
	}
}

func TestReserveConfirmReleaseFlow(t *testing.T) {
	srv := newServer(t)
	resp, out := call(t, "POST", srv.URL+"/v1/stock", map[string]any{"sku": "sku-a", "on_hand": 5})
	if resp.StatusCode != 200 || out["available"] != float64(5) {
		t.Fatalf("set stock: %d %v", resp.StatusCode, out)
	}
	resp, out = call(t, "POST", srv.URL+"/v1/reservations", map[string]any{"sku": "sku-a", "qty": 2, "ttl_seconds": 60})
	if resp.StatusCode != 201 {
		t.Fatalf("reserve: %d %v", resp.StatusCode, out)
	}
	id, _ := out["id"].(string)
	if id == "" || out["status"] != "held" {
		t.Fatalf("unexpected reservation body: %v", out)
	}
	resp, out = call(t, "GET", srv.URL+"/v1/reservations/"+id, nil)
	if resp.StatusCode != 200 || out["id"] != id {
		t.Fatalf("get reservation: %d %v", resp.StatusCode, out)
	}
	resp, out = call(t, "POST", srv.URL+"/v1/reservations/"+id+"/confirm", nil)
	if resp.StatusCode != 200 || out["status"] != "confirmed" {
		t.Fatalf("confirm: %d %v", resp.StatusCode, out)
	}
	_, st := call(t, "GET", srv.URL+"/v1/stock/sku-a", nil)
	if st["on_hand"] != float64(3) || st["held"] != float64(0) || st["available"] != float64(3) {
		t.Fatalf("stock after confirm: %v", st)
	}
	resp, out = call(t, "POST", srv.URL+"/v1/reservations", map[string]any{"sku": "sku-a", "qty": 1, "ttl_seconds": 60})
	if resp.StatusCode != 201 {
		t.Fatalf("reserve 2: %d %v", resp.StatusCode, out)
	}
	id2, _ := out["id"].(string)
	resp, out = call(t, "POST", srv.URL+"/v1/reservations/"+id2+"/release", nil)
	if resp.StatusCode != 200 || out["status"] != "released" {
		t.Fatalf("release: %d %v", resp.StatusCode, out)
	}
	_, st = call(t, "GET", srv.URL+"/v1/stock/sku-a", nil)
	if st["available"] != float64(3) || st["held"] != float64(0) {
		t.Fatalf("stock after release: %v", st)
	}
}

func TestValidationAndNotFound(t *testing.T) {
	srv := newServer(t)
	call(t, "POST", srv.URL+"/v1/stock", map[string]any{"sku": "sku-a", "on_hand": 5})
	resp, _ := call(t, "POST", srv.URL+"/v1/reservations", map[string]any{"sku": "sku-a", "qty": 0, "ttl_seconds": 60})
	if resp.StatusCode != 400 {
		t.Fatalf("qty 0: want 400, got %d", resp.StatusCode)
	}
	resp, _ = call(t, "POST", srv.URL+"/v1/reservations", map[string]any{"sku": "missing", "qty": 1, "ttl_seconds": 60})
	if resp.StatusCode != 404 {
		t.Fatalf("missing sku: want 404, got %d", resp.StatusCode)
	}
	resp, _ = call(t, "GET", srv.URL+"/v1/reservations/res-404404", nil)
	if resp.StatusCode != 404 {
		t.Fatalf("missing reservation: want 404, got %d", resp.StatusCode)
	}
	req, _ := http.NewRequest("POST", srv.URL+"/v1/reservations", bytes.NewReader([]byte("{not json")))
	req.Header.Set("Content-Type", "application/json")
	bad, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("bad json request: %v", err)
	}
	bad.Body.Close()
	if bad.StatusCode != 400 {
		t.Fatalf("bad json: want 400, got %d", bad.StatusCode)
	}
}
