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

	"github.com/akam1o/arca-fabric/internal/controller"
)

func main() {
	var (
		listen = flag.String("listen", "0.0.0.0:8080", "HTTP listen address")
		state  = flag.String("state", "/var/lib/arca-fabric/state.json", "persistent state file (empty for memory)")
		token  = flag.String("token", os.Getenv("FABRIC_TOKEN"), "optional bearer token")
	)
	flag.Parse()

	store, err := controller.OpenStore(*state)
	if err != nil {
		log.Fatalf("open store: %v", err)
	}
	srv := &http.Server{
		Addr:              *listen,
		Handler:           controller.NewServer(store, *token),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}()
	log.Printf("arca-fabric controller listening on %s (state=%s)", *listen, *state)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}
