package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"net"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"sync"
	"syscall"
	"time"

	"platrium/internal/app"
	"platrium/internal/config"
	"platrium/internal/worker"
)

// @title           Platrium Core API
// @version         1.0.0
// @description     Core API for Platrium artifact management.
// @host            localhost:3000
// @BasePath        /
func main() {
	cfg := app.Settings()
	var edition edition
	a, err := app.Start(context.Background(), cfg, "platrium-engine", edition.extend)
	if err != nil {
		log.Fatal(err)
	}
	defer a.Close()

	router, _, err := newRouter(a, &edition)
	if err != nil {
		log.Fatal(err)
	}

	address := fmt.Sprintf(":%d", cfg.Port)
	listener, err := net.Listen("tcp", address)
	if err != nil {
		log.Fatalf("Server failed to start: %v", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// A standalone engine has the worker in it. In a cluster it is separate.
	working, stopWorking := context.WithCancel(context.Background())
	var worked sync.WaitGroup
	if cfg.Deployment == config.Standalone {
		worked.Go(func() { worker.New(a.Jobs).Run(a.Audit.Background(working)) })
	}

	stopMeasuring := a.MeasureInstallation()

	server := &http.Server{Handler: router}
	answered := make(chan struct{})
	go func() {
		defer close(answered)
		<-ctx.Done()
		stop() // a second Ctrl+C doesn't wait
		log.Println("stopping")
		finishing, cancel := context.WithTimeout(context.Background(), finishTimeout)
		defer cancel()
		if err := server.Shutdown(finishing); err != nil {
			log.Printf("some requests were cut off: %v", err)
			server.Close()
		}
	}()
	log.Printf("Server listening on %s", address)
	if err := server.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
		log.Fatalf("Server failed: %v", err)
	}
	// An upload may wait for a job, so the jobs stop after the requests. They write how
	// far they came, so the stores close last.
	<-answered
	stopMeasuring()
	stopWorking()
	worked.Wait()
}

// finishTimeout is how long requests may go on once the engine was told to stop.
const finishTimeout = 30 * time.Second

// HealthHandler godoc
// @Summary      Health Check
// @Description  Check if the core is running
// @Produce      json
// @Success      200  {object}  map[string]string
// @Router       /health [get]
func HealthHandler(w http.ResponseWriter, r *http.Request) {
	json.NewEncoder(w).Encode(map[string]string{"message": "Platrium Engine is running"})
}

// readyHandler says whether this engine can do its work, for load balancers: it answers
// 503 while a store can't be reached. HealthHandler only says that the process is alive,
// since starting it again wouldn't help then.
func readyHandler(a *app.App) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		problems := a.Unreachable(r.Context())
		for name, err := range problems {
			log.Printf("health: %s: %v", name, err) // it may name hosts, so it stays here
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		if len(problems) > 0 {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
		json.NewEncoder(w).Encode(map[string]any{"ready": len(problems) == 0, "unreachable": append([]string{}, slices.Sorted(maps.Keys(problems))...)})
	}
}
