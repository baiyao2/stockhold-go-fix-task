// Package inventory implements the stock reservation domain of the stockhold service.
package inventory

import (
	"errors"
	"time"
)

// Status is the lifecycle state of a reservation.
type Status string

const (
	StatusHeld      Status = "held"
	StatusConfirmed Status = "confirmed"
	StatusReleased  Status = "released"
	StatusExpired   Status = "expired"
)

// Stock is the stock position of one SKU.
type Stock struct {
	SKU       string `json:"sku"`
	OnHand    int    `json:"on_hand"`
	Held      int    `json:"held"`
	Available int    `json:"available"`
}

// Reservation is a hold on stock for one order line.
type Reservation struct {
	ID             string    `json:"id"`
	SKU            string    `json:"sku"`
	Qty            int       `json:"qty"`
	Status         Status    `json:"status"`
	IdempotencyKey string    `json:"-"`
	CreatedAt      time.Time `json:"created_at"`
	ExpiresAt      time.Time `json:"expires_at"`
}

// ReserveInput is the request to hold stock.
type ReserveInput struct {
	SKU            string
	Qty            int
	TTL            time.Duration
	IdempotencyKey string
}

// Domain errors returned by the service. Callers match them with errors.Is.
var (
	ErrNotFound            = errors.New("inventory: not found")
	ErrConflict            = errors.New("inventory: conflict")
	ErrInvalid             = errors.New("inventory: invalid argument")
	ErrExpired             = errors.New("inventory: reservation expired")
	ErrIdempotencyMismatch = errors.New("inventory: idempotency key reused with a different request")
)
