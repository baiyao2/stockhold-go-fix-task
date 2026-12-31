// Package httpapi exposes the stockhold JSON API.
package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"example.com/stockhold/internal/inventory"
)

// Server adapts the inventory service to HTTP.
type Server struct {
	svc *inventory.Service
}

// New returns the HTTP handler for the service.
func New(svc *inventory.Service) http.Handler {
	s := &Server{svc: svc}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.handleHealth)
	mux.HandleFunc("GET /metrics", s.handleMetrics)
	mux.HandleFunc("POST /v1/stock", s.handleSetStock)
	mux.HandleFunc("GET /v1/stock/{sku}", s.handleGetStock)
	mux.HandleFunc("POST /v1/reservations", s.handleReserve)
	mux.HandleFunc("GET /v1/reservations/{id}", s.handleGetReservation)
	mux.HandleFunc("POST /v1/reservations/{id}/confirm", s.handleConfirm)
	mux.HandleFunc("POST /v1/reservations/{id}/release", s.handleRelease)
	return mux
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleMetrics(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; version=0.0.4")
	m := s.svc.Metrics()
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		fmt.Fprintf(&b, "%s %d\n", k, m[k])
	}
	_, _ = w.Write([]byte(b.String()))
}

func (s *Server) handleSetStock(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SKU    string `json:"sku"`
		OnHand int    `json:"on_hand"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if err := s.svc.SetStock(req.SKU, req.OnHand); err != nil {
		writeError(w, statusFor(err), err.Error())
		return
	}
	st, err := s.svc.Stock(req.SKU)
	if err != nil {
		writeError(w, statusFor(err), err.Error())
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleGetStock(w http.ResponseWriter, r *http.Request) {
	st, err := s.svc.Stock(r.PathValue("sku"))
	if err != nil {
		writeError(w, statusFor(err), err.Error())
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleReserve(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SKU            string `json:"sku"`
		Qty            int    `json:"qty"`
		TTLSeconds     int    `json:"ttl_seconds"`
		IdempotencyKey string `json:"idempotency_key"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	res, created, err := s.svc.Reserve(r.Context(), inventory.ReserveInput{
		SKU:            req.SKU,
		Qty:            req.Qty,
		TTL:            time.Duration(req.TTLSeconds) * time.Second,
		IdempotencyKey: req.IdempotencyKey,
	})
	if err != nil {
		writeError(w, statusFor(err), err.Error())
		return
	}
	code := http.StatusOK
	if created {
		code = http.StatusCreated
	}
	writeJSON(w, code, res)
}

func (s *Server) handleGetReservation(w http.ResponseWriter, r *http.Request) {
	res, err := s.svc.Get(r.PathValue("id"))
	if err != nil {
		writeError(w, statusFor(err), err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleConfirm(w http.ResponseWriter, r *http.Request) {
	res, err := s.svc.Confirm(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, statusFor(err), err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleRelease(w http.ResponseWriter, r *http.Request) {
	res, err := s.svc.Release(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, statusFor(err), err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// statusFor maps domain errors to HTTP status codes. It matches wrapped errors.
func statusFor(err error) int {
	if errors.Is(err, inventory.ErrExpired) {
		return http.StatusGone
	}
	if errors.Is(err, inventory.ErrInvalid) {
		return http.StatusBadRequest
	}
	if errors.Is(err, inventory.ErrNotFound) {
		return http.StatusNotFound
	}
	if errors.Is(err, inventory.ErrConflict) || errors.Is(err, inventory.ErrIdempotencyMismatch) {
		return http.StatusConflict
	}
	return http.StatusInternalServerError
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}
