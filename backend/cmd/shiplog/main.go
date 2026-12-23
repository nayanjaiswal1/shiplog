// Command shiplog runs the shiplog server, or checks a shiplog.yml.
//
//	shiplog serve          start the API and MCP server (default)
//	shiplog worker         run only background work: sync jobs, test replays, reconcile
//	shiplog check [file]   validate a shiplog.yml (default ./shiplog.yml)
//	shiplog local-runner <name>
//	                       create the install's local runner, or give it a new
//	                       token; prints {"token","instance"} as one JSON line
package main

import (
	"context"
	"encoding/json"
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
	case "local-runner":
		if len(os.Args) != 3 {
			err = errors.New("usage: shiplog local-runner <name>")
			break
		}
		err = localRunner(os.Args[2])
	case "check":
		file := "shiplog.yml"
		if len(os.Args) > 2 {
			file = os.Args[2]
		}
		err = check(file)
	default:
		err = fmt.Errorf("unknown command %q (want serve, worker, check or local-runner)", cmd)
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

// localRunner makes the install runner the local install's cluster runs
// (contracts m7 §3.5). Only stdout's one JSON line is meant for the
// installer; logs and errors go to stderr. No HTTP route reaches it: only
// someone who can exec in the API container can call it.
func localRunner(name string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	app, err := newApp(ctx) // migrates under the same advisory lock as serve
	if err != nil {
		return err
	}
	defer app.close()
	token, instance, err := app.tasks.EnsureLocalRunner(ctx, name)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(struct {
		Token    string `json:"token"`
		Instance string `json:"instance"`
	}{token, instance})
}

// setupPoll is how often a process in setup mode looks for the GitHub App
// the setup page stored; a variable so tests need not wait.
//
// ponytail: a 5 s poll per process; a LISTEN/NOTIFY on the insert would make
// the worker (and other API replicas) restart at once too.
var setupPoll = 5 * time.Second

// run serves until a signal. In setup mode it builds the app again once the
// GitHub App is stored (contracts m7 §3.1), so it restarts in process into
// ready mode with no container restart.
func run(worker bool) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	for {
		restart, err := serve(ctx, worker)
		if err != nil || !restart {
			return err
		}
		slog.Info("GitHub App stored: restarting in ready mode")
	}
}

// serve starts the API server, or with worker only the background work and
// the health endpoints. Workers claim jobs with SKIP LOCKED, so any number
// can run. It reports true when it stopped to restart out of setup mode.
func serve(ctx context.Context, worker bool) (bool, error) {
	app, err := newApp(ctx)
	if err != nil {
		return false, err
	}
	defer app.close()
	handler := app.healthRoutes()
	if !worker {
		// AI test runs live in the API process: a run left "running" by a
		// previous process is dead. ponytail: so the API runs one replica; a
		// run heartbeat would let replicas sweep each other's dead runs.
		if err := app.qa.FailInterrupted(ctx); err != nil {
			return false, err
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
			"public_url", app.cfg.PublicURL, "github", app.setup.Source, "setup_mode", app.setup.SetupMode,
			"github_oauth", app.cfg.OAuthEnabled(), "github_app", app.cfg.AppEnabled(), "dev_login", app.cfg.DevLoginEnabled())
		errc <- srv.ListenAndServe()
	}()
	shutdown := func() error {
		c, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		return srv.Shutdown(c)
	}
	select {
	case err := <-errc:
		if !errors.Is(err, http.ErrServerClosed) {
			return false, err
		}
		return false, nil
	case <-app.restart:
		// Nobody could sign in yet, so there is no traffic to drain.
		return true, shutdown()
	case <-ctx.Done():
	}
	app.draining.Store(true)
	slog.Info("shutting down", "drain", drainDelay.String())
	time.Sleep(drainDelay)
	return false, shutdown()
}

// watchSetup signals a restart once the GitHub App row exists, whichever
// process stored it.
func (a *app) watchSetup(ctx context.Context) {
	tick := time.NewTicker(setupPoll)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		ok, err := a.setup.Store.Exists(ctx)
		if err != nil {
			slog.Error("setup: look for the GitHub App", "error", err)
			continue
		}
		if ok {
			a.setup.Restart()
			return
		}
	}
}
