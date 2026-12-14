// Command shiplog runs the shiplog server, or checks a shiplog.yml.
//
//	shiplog serve          start the API and MCP server (default)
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
		err = serve()
	case "check":
		file := "shiplog.yml"
		if len(os.Args) > 2 {
			file = os.Args[2]
		}
		err = check(file)
	default:
		err = fmt.Errorf("unknown command %q (want serve or check)", cmd)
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

func serve() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	app, err := newApp(ctx)
	if err != nil {
		return err
	}
	defer app.close()

	srv := &http.Server{
		Addr:              app.cfg.Addr,
		Handler:           app.routes(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      2 * time.Minute,
		IdleTimeout:       2 * time.Minute,
	}
	errc := make(chan error, 1)
	go func() {
		slog.Info("shiplog listening", "addr", app.cfg.Addr, "github_oauth", app.cfg.OAuthEnabled(), "dev_login", app.cfg.DevLoginEnabled())
		errc <- srv.ListenAndServe()
	}()
	select {
	case err := <-errc:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return srv.Shutdown(shutdown)
}
