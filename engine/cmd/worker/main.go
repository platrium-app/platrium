// Command worker runs the background jobs of a cluster. Any number of them may run at once.
// A standalone engine has the worker in it.
package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"syscall"

	"platrium/internal/app"
	"platrium/internal/config"
	"platrium/internal/worker"
)

func main() {
	cfg := app.Settings()
	if cfg.Deployment != config.Cluster {
		log.Fatal("a standalone engine runs the background jobs itself. A worker of its own needs PLATRIUM_DEPLOYMENT_TYPE=cluster")
	}
	a, err := app.Start(context.Background(), cfg, "platrium-worker", extend)
	if err != nil {
		log.Fatal(err)
	}
	defer a.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	context.AfterFunc(ctx, func() {
		stop() // a second Ctrl+C doesn't wait
		log.Println("stopping")
	})
	log.Println("worker started")
	worker.New(a.Jobs).Run(a.Audit.Background(ctx))
}
