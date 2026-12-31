// Command stockhold runs the stock reservation HTTP service.
package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"example.com/stockhold/internal/clock"
	"example.com/stockhold/internal/httpapi"
	"example.com/stockhold/internal/inventory"
)

func main() {
	addr := flag.String("addr", ":8080", "listen address")
	sweepEvery := flag.Duration("sweep-interval", 100*time.Millisecond, "how often overdue holds are expired")
	flag.Parse()

	svc := inventory.NewService(inventory.NewMemStore(), clock.Real{})
	// Seed a demo SKU so the API can be tried with curl right away.
	_ = svc.SetStock("demo-sku", 10)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	svc.StartSweeper(ctx, *sweepEvery)

	srv := &http.Server{Addr: *addr, Handler: httpapi.New(svc), ReadHeaderTimeout: 5 * time.Second}
	go func() {
		log.Printf("stockhold listening on %s", *addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("listen: %v", err)
		}
	}()
	<-ctx.Done()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutdownCtx)
	log.Printf("stockhold stopped")
}
