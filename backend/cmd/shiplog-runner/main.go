// Command shiplog-runner runs one workspace's live previews in a Kubernetes
// cluster. It polls the shiplog API for work (the API never calls it), serves
// preview traffic, serves task code to task pods, and answers health probes.
// Every setting comes from the environment; see contracts.md.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/nayanjaiswal1/kit/envconf"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/nayanjaiswal1/shiplog/backend/internal/coding/agents"
	"github.com/nayanjaiswal1/shiplog/backend/internal/coding/gateway"
	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/data"
	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/proxy"
	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/runner"
	"github.com/nayanjaiswal1/shiplog/backend/internal/runnerapi"
)

var version = "dev"

type settings struct {
	apiURL, token, previewURL       string
	namespace, service              string
	maxTasks                        int
	taskMemoryMiB, taskCPUMilli     int
	dataDir                         string
	codeCacheMiB                    int
	proxyAddr, codeAddr, healthAddr string
	codePort                        int
	kubeconfig                      string
	defaultImage                    string
	postgresURL                     string
	minioURL, minioKey, minioSecret string
	dataNamespace                   string
	gatewayAddr                     string
	gatewayPort                     int
	agentImage                      string
	agentMemoryMiB                  int
	turnTimeout                     time.Duration
	storageClass                    string
	maxMemoryMiB                    int
	postgresImage, minioImage       string
	// Milestone 6.
	repoCacheMiB      int
	imageMaxAge       time.Duration
	poolSize, poolMax int
}

// defaultImage is the toolchain image for configs without an image.
const defaultImage = "ghcr.io/nayanjaiswal1/shiplog-toolchain:main"

// agentImage is the toolchain plus the pinned coding agent CLIs.
const agentImage = "ghcr.io/nayanjaiswal1/shiplog-agent:main"

func load() (settings, error) {
	var e envconf.Reader
	s := settings{
		apiURL:         e.Required("SHIPLOG_URL"),
		token:          e.Required("SHIPLOG_RUNNER_TOKEN"),
		previewURL:     e.Required("SHIPLOG_PREVIEW_URL"),
		namespace:      e.Required("SHIPLOG_RUNNER_NAMESPACE"),
		service:        e.String("SHIPLOG_RUNNER_SERVICE", "shiplog-runner"),
		maxTasks:       e.Int("SHIPLOG_MAX_TASKS", 5),
		taskMemoryMiB:  e.Int("SHIPLOG_TASK_MEMORY_MIB", 4096),
		taskCPUMilli:   e.Int("SHIPLOG_TASK_CPU_MILLI", 4000),
		dataDir:        e.String("SHIPLOG_DATA_DIR", "/var/lib/shiplog-runner"),
		codeCacheMiB:   e.Int("SHIPLOG_CODE_CACHE_MIB", 6144),
		proxyAddr:      e.String("SHIPLOG_PROXY_ADDR", ":8080"),
		codeAddr:       e.String("SHIPLOG_CODE_ADDR", ":8081"),
		healthAddr:     e.String("SHIPLOG_HEALTH_ADDR", ":8082"),
		kubeconfig:     e.String("KUBECONFIG", ""),
		defaultImage:   e.String("SHIPLOG_DEFAULT_IMAGE", defaultImage),
		postgresURL:    e.String("SHIPLOG_POSTGRES_ADMIN_URL", ""),
		minioURL:       e.String("SHIPLOG_MINIO_URL", ""),
		minioKey:       e.String("SHIPLOG_MINIO_ACCESS_KEY", ""),
		minioSecret:    e.String("SHIPLOG_MINIO_SECRET_KEY", ""),
		dataNamespace:  "shiplog-data",
		gatewayAddr:    e.String("SHIPLOG_GATEWAY_ADDR", ":8083"),
		agentImage:     e.String("SHIPLOG_AGENT_IMAGE", agentImage),
		agentMemoryMiB: e.Int("SHIPLOG_AGENT_MEMORY_MIB", 1536),
		storageClass:   e.String("SHIPLOG_STORAGE_CLASS", ""),
		maxMemoryMiB:   e.Int("SHIPLOG_MAX_MEMORY_MIB", 0),
		postgresImage:  e.String("SHIPLOG_POSTGRES_IMAGE", runner.DefaultPostgresImage),
		minioImage:     e.String("SHIPLOG_MINIO_IMAGE", runner.DefaultMinIOImage),
		repoCacheMiB:   e.Int("SHIPLOG_REPO_CACHE_MIB", 4096),
		poolSize:       e.Int("SHIPLOG_POOL_SIZE", 1),
		poolMax:        e.Int("SHIPLOG_POOL_MAX", 4),
	}
	if s.repoCacheMiB < 256 {
		e.Fail("SHIPLOG_REPO_CACHE_MIB: want at least 256, got %d", s.repoCacheMiB)
	}
	if s.poolSize < 0 || s.poolSize > 3 {
		e.Fail("SHIPLOG_POOL_SIZE: want 0 (off) to 3, got %d", s.poolSize)
	}
	if s.poolMax < 0 || s.poolMax > 20 {
		e.Fail("SHIPLOG_POOL_MAX: want 0 to 20, got %d", s.poolMax)
	}
	age := e.String("SHIPLOG_IMAGE_MAX_AGE", runner.DefaultImageMaxAge.String())
	if d, err := time.ParseDuration(age); err != nil || d < time.Hour {
		e.Fail("SHIPLOG_IMAGE_MAX_AGE: want a duration of at least 1h, such as 168h, got %q", age)
	} else {
		s.imageMaxAge = d
	}
	if s.maxMemoryMiB < 0 {
		e.Fail("SHIPLOG_MAX_MEMORY_MIB: want 0 (no limit) or more, got %d", s.maxMemoryMiB)
	}
	if !strings.Contains(s.postgresImage, "{version}") || !imageRef(strings.ReplaceAll(s.postgresImage, "{version}", "17")) {
		e.Fail("SHIPLOG_POSTGRES_IMAGE: want an image reference with {version}, such as %s, got %q", runner.DefaultPostgresImage, s.postgresImage)
	}
	if !imageRef(s.minioImage) {
		e.Fail("SHIPLOG_MINIO_IMAGE: %q is not an image reference, such as %s", s.minioImage, runner.DefaultMinIOImage)
	}
	turn := e.String("SHIPLOG_TURN_TIMEOUT", runner.DefaultTurnTimeout.String())
	if d, err := time.ParseDuration(turn); err != nil || d <= 0 || d > runner.MaxTurnTimeout {
		e.Fail("SHIPLOG_TURN_TIMEOUT: want a duration such as 60m, at most %s, got %q", runner.MaxTurnTimeout, turn)
	} else {
		s.turnTimeout = d
	}
	if !imageRef(s.agentImage) {
		e.Fail("SHIPLOG_AGENT_IMAGE: %q is not an image reference, such as %s", s.agentImage, agentImage)
	}
	if s.agentMemoryMiB < 256 {
		e.Fail("SHIPLOG_AGENT_MEMORY_MIB: want at least 256, got %d", s.agentMemoryMiB)
	}
	if s.storageClass != "" && len(validation.IsDNS1123Subdomain(s.storageClass)) > 0 {
		e.Fail("SHIPLOG_STORAGE_CLASS: %q is not a storage class name", s.storageClass)
	}
	// Set but empty turns the data egress rule off.
	if v, ok := os.LookupEnv("SHIPLOG_DATA_NAMESPACE"); ok {
		s.dataNamespace = strings.TrimSpace(v)
	}
	if s.dataNamespace != "" && len(validation.IsDNS1123Label(s.dataNamespace)) > 0 {
		e.Fail("SHIPLOG_DATA_NAMESPACE: %q is not a DNS label", s.dataNamespace)
	}
	if !imageRef(s.defaultImage) {
		e.Fail("SHIPLOG_DEFAULT_IMAGE: %q is not an image reference, such as %s", s.defaultImage, defaultImage)
	}
	if s.postgresURL != "" {
		u, err := url.Parse(s.postgresURL)
		if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") || u.Hostname() == "" || u.User == nil {
			// The URL holds a password: never echo it.
			e.Fail("SHIPLOG_POSTGRES_ADMIN_URL: want postgres://user:password@host:port/postgres")
		}
	}
	switch {
	case s.minioURL != "":
		u, err := url.Parse(s.minioURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.Port() == "" ||
			strings.Trim(u.Path, "/") != "" || u.User != nil || u.RawQuery != "" {
			e.Fail("SHIPLOG_MINIO_URL: want http(s)://host:port, got %q", s.minioURL)
		}
		if s.minioKey == "" || s.minioSecret == "" {
			e.Fail("SHIPLOG_MINIO_ACCESS_KEY and SHIPLOG_MINIO_SECRET_KEY are required with SHIPLOG_MINIO_URL")
		}
	case s.minioKey != "" || s.minioSecret != "":
		e.Fail("SHIPLOG_MINIO_ACCESS_KEY and SHIPLOG_MINIO_SECRET_KEY need SHIPLOG_MINIO_URL")
	}
	if s.apiURL != "" && !httpURL(s.apiURL) {
		e.Fail("SHIPLOG_URL: want an http(s) URL, got %q", s.apiURL)
	}
	if s.token != "" && (!strings.HasPrefix(s.token, runnerapi.TokenPrefix) || len(s.token) < len(runnerapi.TokenPrefix)+16) {
		e.Fail("SHIPLOG_RUNNER_TOKEN: not a runner token (it starts with %q)", runnerapi.TokenPrefix)
	}
	if s.previewURL != "" {
		if err := runnerapi.CheckPreviewURL(s.previewURL); err != nil {
			e.Fail("SHIPLOG_PREVIEW_URL: %v", err)
		}
	}
	for k, v := range map[string]string{"SHIPLOG_RUNNER_NAMESPACE": s.namespace, "SHIPLOG_RUNNER_SERVICE": s.service} {
		if v != "" && len(validation.IsDNS1123Label(v)) > 0 {
			e.Fail("%s: %q is not a DNS label", k, v)
		}
	}
	if s.maxTasks < 0 || s.maxTasks > runnerapi.MaxRunnerTasks {
		e.Fail("SHIPLOG_MAX_TASKS: want 0..%d, got %d", runnerapi.MaxRunnerTasks, s.maxTasks)
	}
	if s.taskMemoryMiB < 256 {
		e.Fail("SHIPLOG_TASK_MEMORY_MIB: want at least 256, got %d", s.taskMemoryMiB)
	}
	if minCache := (2*runner.MaxCode + runner.MaxPrepared) >> 20; s.codeCacheMiB < minCache {
		e.Fail("SHIPLOG_CODE_CACHE_MIB: want at least %d (two code archives and one prepared archive), got %d", minCache, s.codeCacheMiB)
	}
	if s.taskCPUMilli < 100 {
		e.Fail("SHIPLOG_TASK_CPU_MILLI: want at least 100, got %d", s.taskCPUMilli)
	}
	for k, v := range map[string]string{"SHIPLOG_PROXY_ADDR": s.proxyAddr, "SHIPLOG_CODE_ADDR": s.codeAddr, "SHIPLOG_HEALTH_ADDR": s.healthAddr,
		"SHIPLOG_GATEWAY_ADDR": s.gatewayAddr} {
		if _, err := port(v); err != nil {
			e.Fail("%s: %v", k, err)
		}
	}
	s.codePort, _ = port(s.codeAddr)
	s.gatewayPort, _ = port(s.gatewayAddr)
	return s, e.Err()
}

// imageRef is a loose check of an image reference: the cluster refuses a
// wrong one at pull time, this catches typos such as spaces at start.
func imageRef(v string) bool {
	return v != "" && len(v) <= 255 && !strings.ContainsAny(v, " \t\r\n\"'$") && !strings.HasPrefix(v, "-")
}

func httpURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

func port(addr string) (int, error) {
	_, p, err := net.SplitHostPort(addr)
	if err != nil {
		return 0, fmt.Errorf("want host:port, got %q", addr)
	}
	n, err := strconv.Atoi(p)
	if err != nil || n < 1 || n > 65535 {
		return 0, fmt.Errorf("bad port in %q", addr)
	}
	return n, nil
}

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, nil)))
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "shiplog-runner:", err)
		os.Exit(1)
	}
}

func run() error {
	s, err := load()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	newRuntime, err := newKube(s)
	if err != nil {
		return err
	}
	pg, mn, err := dataServers(ctx, s)
	if err != nil {
		return err
	}
	if p, ok := pg.(*data.PG); ok {
		defer p.Close()
	}
	routes := proxy.NewTable()
	api := runner.NewClient(s.apiURL, s.token)
	gw := gateway.New(api.Usage, slog.Default())
	r, err := runner.New(runner.Options{
		API:           api,
		NewRuntime:    newRuntime,
		Routes:        routes,
		Version:       version,
		PreviewURL:    s.previewURL,
		MaxTasks:      s.maxTasks,
		TaskMemoryMiB: s.taskMemoryMiB,
		MaxMemoryMiB:  s.maxMemoryMiB,
		PostgresImage: s.postgresImage,
		MinIOImage:    s.minioImage,
		TaskCPUMilli:  s.taskCPUMilli,
		DataDir:       s.dataDir,
		CodeCacheMiB:  s.codeCacheMiB,
		CodeBase:      fmt.Sprintf("http://%s.%s.svc:%d", s.service, s.namespace, s.codePort),
		DefaultImage:  s.defaultImage,
		Postgres:      pg,
		MinIO:         mn,
		// The registry of coding agents, by provider name.
		Agents:         agents.All(),
		Gateway:        gw,
		GatewayBase:    fmt.Sprintf("http://%s.%s.svc:%d", s.service, s.namespace, s.gatewayPort),
		AgentImage:     s.agentImage,
		AgentMemoryMiB: s.agentMemoryMiB,
		TurnTimeout:    s.turnTimeout,
		RepoCacheMiB:   s.repoCacheMiB,
		ImageMaxAge:    s.imageMaxAge,
		PoolSize:       s.poolSize,
		PoolMax:        s.poolMax,
	})

	if err != nil {
		return err
	}

	servers := []*http.Server{
		// No read or write timeout on the proxy: WebSockets and dev-server
		// streams stay open.
		{Addr: s.proxyAddr, Handler: proxy.New(routes, strings.HasPrefix(s.previewURL, "https://")), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute},
		{Addr: s.codeAddr, Handler: r.CodeHandler(), ReadHeaderTimeout: 10 * time.Second, WriteTimeout: 10 * time.Minute},
		{Addr: s.healthAddr, Handler: r.HealthHandler(), ReadHeaderTimeout: 5 * time.Second, WriteTimeout: 10 * time.Second},
		// No write timeout: model answers stream for minutes.
		{Addr: s.gatewayAddr, Handler: gw, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute},
	}
	errc := make(chan error, len(servers))
	for _, srv := range servers {
		go func() {
			if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
				errc <- fmt.Errorf("listen %s: %w", srv.Addr, err)
			}
		}()
	}
	slog.Info("shiplog-runner starting", "version", version, "api", s.apiURL, "proxy", s.proxyAddr, "code", s.codeAddr, "health", s.healthAddr,
		"gateway", s.gatewayAddr, "agent_image", s.agentImage, "turn_timeout", s.turnTimeout.String(),
		"max_tasks", s.maxTasks, "default_image", s.defaultImage, "postgres", pg != nil, "minio", mn != nil, "data_namespace", s.dataNamespace)

	rctx, cancel := context.WithCancel(ctx)
	defer cancel()
	gwDone := make(chan struct{})
	go func() {
		defer close(gwDone)
		gw.Run(rctx) // reports usage every 10 s, and once more at the end
	}()
	runc := make(chan error, 1)
	go func() { runc <- r.Run(rctx) }()
	ran := false
	select {
	case err = <-errc:
	case err = <-runc:
		ran = true
	case <-ctx.Done():
	}
	cancel()
	if !ran {
		// Run stops its loops and waits for task work to end.
		if rerr := <-runc; err == nil {
			err = rerr
		}
	}
	<-gwDone
	slog.Info("shutting down")
	shutdown, done := context.WithTimeout(context.Background(), 20*time.Second)
	defer done()
	for _, srv := range servers {
		_ = srv.Shutdown(shutdown)
	}
	return err
}

// dataServers connects to the shared Postgres and MinIO that are set; a
// nil one is not configured. Their checks run in the runner, after the
// isolation check.
func dataServers(ctx context.Context, s settings) (data.Postgres, data.MinIO, error) {
	var (
		pg data.Postgres
		mn data.MinIO
	)
	if s.postgresURL != "" {
		p, err := data.NewPostgres(ctx, s.postgresURL)
		if err != nil {
			return nil, nil, fmt.Errorf("shared Postgres: %w", err)
		}
		pg = p
	}
	if s.minioURL != "" {
		var m *data.S3
		u, err := url.Parse(s.minioURL)
		if err == nil {
			m, err = data.NewMinIO(u.Host, s.minioKey, s.minioSecret, u.Scheme == "https")
		}
		if err != nil {
			if p, ok := pg.(*data.PG); ok {
				p.Close()
			}
			return nil, nil, fmt.Errorf("shared MinIO (SHIPLOG_MINIO_URL): %w", err)
		}
		mn = m
	}
	return pg, mn, nil
}
