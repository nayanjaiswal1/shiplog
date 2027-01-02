// Command shiplog runs the shiplog server, or checks a shiplog.yml.
//
//	shiplog serve          start the API and MCP server (default)
//	shiplog worker         run only background work: sync jobs, test replays, reconcile
//	shiplog check [file]   validate a shiplog.yml (default ./shiplog.yml)
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/nayanjaiswal1/shiplog/backend/internal/manifest"
)

func main() {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, nil)))
	cmd := "serve"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	var err error
	switch cmd {
	case "serve":
		err = run(false)
	case "worker":
		err = run(true)
	case "check":
		file := "shiplog.yml"
		if len(os.Args) > 2 {
			file = os.Args[2]
		}
		err = check(file)
	default:
		err = fmt.Errorf("unknown command %q (want serve, worker or check)", cmd)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func check(file string) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	ps, err := manifest.Parse(file, f)
	if err != nil {
		return err
	}
	for _, p := range ps {
		fmt.Printf("%s\t%s\t%d repo(s)\n", p.Slug, p.Name, len(p.Repos))
	}
	return nil
}

// drainDelay keeps serving after SIGTERM while /readyz reports 503, so the
// load balancer stops routing here before connections close.
const drainDelay = 5 * time.Second

// run starts the API server, or with worker only the background work and the
// health endpoints. Workers claim jobs with SKIP LOCKED, so any number can run.
func run(worker bool) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	app, err := newApp(ctx)
	if err != nil {
		return err
	}
	defer app.close()
	handler := app.healthRoutes()
	if !worker {
		// AI test runs live in the API process: a run left "running" by a
		// previous process is dead. ponytail: so the API runs one replica; a
		// run heartbeat would let replicas sweep each other's dead runs.
		if err := app.qa.FailInterrupted(ctx); err != nil {
			return err
		}
		handler = app.routes()
	}
	app.start(ctx)

	srv := &http.Server{
		Addr:              app.cfg.Addr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      2 * time.Minute,
		IdleTimeout:       2 * time.Minute,
	}
	// Shutdown does not cancel request contexts; runner long polls would
	// outlive its budget, so they are answered as soon as it starts.
	srv.RegisterOnShutdown(app.tasks.StopPolls)
	errc := make(chan error, 1)
	go func() {
		slog.Info("shiplog listening", "addr", app.cfg.Addr, "worker", worker, "version", version,
			"public_url", app.cfg.PublicURL, "github_oauth", app.cfg.OAuthEnabled(), "github_app", app.cfg.AppEnabled(), "dev_login", app.cfg.DevLoginEnabled())
		errc <- srv.ListenAndServe()
	}()
	select {
	case err := <-errc:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case <-ctx.Done():
	}
	app.draining.Store(true)
	slog.Info("shutting down", "drain", drainDelay.String())
	time.Sleep(drainDelay)
	shutdown, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	return srv.Shutdown(shutdown)
}
