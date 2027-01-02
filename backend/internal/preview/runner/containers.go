package runner

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/config"
	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/data"
	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/runtime"
	"github.com/nayanjaiswal1/shiplog/backend/internal/runnerapi"
)

// Data containers (contract m3 §6.2): a task's own Postgres or MinIO in
// its namespace, set up with the same steps as on the shared servers. They
// are not in the cleanup ledger: they go with the namespace.
const (
	// DefaultPostgresImage and DefaultMinIOImage are the images of data
	// containers; {version} is data.postgres.version.
	DefaultPostgresImage = "postgres:{version}-bookworm"
	DefaultMinIOImage    = "quay.io/minio/minio:RELEASE.2025-04-22T22-12-26Z" // the deploy/data pin
	pgService            = "postgres"
	pgPort               = 5432
	pgMemoryMiB          = 512
	minioService         = "minio"
	minioPort            = 9000
	minioMemoryMiB       = 256
	minioRootUser        = "slroot"
	dataReadySecs        = 300 // a first image pull takes minutes
)

// dataContainers are the task's data containers by its plan.
func (r *Runner) dataContainers(t task, cfg *config.Config, p *taskPlan) []runtime.Service {
	var out []runtime.Service
	if pg := cfg.Data.Postgres; pg != nil && p.mode(runnerapi.ChoicePostgres) == runnerapi.ModeContainer {
		out = append(out, runtime.Service{
			Name: pgService, Image: strings.ReplaceAll(r.opt.PostgresImage, "{version}", strconv.Itoa(pg.Version)),
			NoCode: true, Port: pgPort, MemoryMiB: pgMemoryMiB, ReadySecs: dataReadySecs,
			// Its data shares the pod's small disk with the WAL (1 GB by default).
			Run: "exec docker-entrypoint.sh postgres -c listen_addresses='*' -c max_wal_size=128MB -c min_wal_size=32MB",
			Env: map[string]string{"PGDATA": "/tmp/pgdata", "POSTGRES_PASSWORD": runnerapi.Derive(t.key, "postgres-admin")},
		})
	}
	if cfg.Data.MinIO != nil && p.mode(runnerapi.ChoiceMinIO) == runnerapi.ModeContainer {
		out = append(out, runtime.Service{
			Name: minioService, Image: r.opt.MinIOImage, NoCode: true, Port: minioPort, MemoryMiB: minioMemoryMiB, ReadySecs: dataReadySecs,
			Run: "exec minio server /tmp/minio --address :9000",
			Env: map[string]string{"MINIO_ROOT_USER": minioRootUser, "MINIO_ROOT_PASSWORD": minioRootPassword(t)},
		})
	}
	return out
}

func minioRootPassword(t task) string { return runnerapi.Derive(t.key, "minio-admin")[:40] }

// startData runs the task's data containers and waits until they are
// ready; false when this pass ends (waiting, or the task failed).
func (r *Runner) startData(ctx context.Context, rt runtime.Runtime, t task, ts *taskState, base runtime.Spec, ns string) bool {
	g := ts.gen
	if g.dataSince.IsZero() {
		if err := r.ensureJobs(ctx, rt, t, ts, base); err != nil {
			r.passing(ctx, t, ts, fmt.Errorf("start the data containers: %w", err))
			return false
		}
		g.dataSince = time.Now()
	}
	st, err := rt.Status(ctx, ns)
	if err != nil {
		r.passing(ctx, t, ts, fmt.Errorf("read the preview status: %w", err))
		return false
	}
	if !st.Exists {
		g.dataSince = time.Time{} // removed behind our back: start again
		r.after(ctx, r.startRecheck, t.ID, ts)
		return false
	}
	if len(st.Problems) > 0 {
		r.fail(ctx, t, ts, strings.Join(st.Problems, "; "))
		return false
	}
	var late []string
	waiting := false
	for _, s := range g.dataSvcs {
		if st.Ready[s.Name] {
			continue
		}
		waiting = true
		if time.Since(g.dataSince) > time.Duration(s.ReadySecs)*time.Second {
			late = append(late, fmt.Sprintf("%s: not ready after %ds", s.Name, s.ReadySecs))
		}
	}
	switch {
	case len(late) > 0:
		r.fail(ctx, t, ts, strings.Join(append(late, st.Waiting...), "; "))
		return false
	case waiting:
		if !live(ts.state) && r.reportStep(ctx, t, ts, "Starting the data containers", "") {
			return false
		}
		r.after(ctx, r.startRecheck, t.ID, ts)
		return false
	}
	g.dataUp = true
	return true
}

// containerPG opens the admin pool of the task's Postgres container; the
// values it gives services and Jobs name it as they reach it, postgres:5432.
func (r *Runner) containerPG(ctx context.Context, rt runtime.Runtime, t task, ts *taskState, ns string) (data.Postgres, func(), error) {
	pw := runnerapi.Derive(t.key, "postgres-admin")
	ts.hide("postgres admin password", pw)
	u := url.URL{Scheme: "postgres", User: url.UserPassword("postgres", pw), Host: rt.Address(ns, pgService, pgPort), Path: "/postgres", RawQuery: "sslmode=disable"}
	pg, closer, err := r.newPG(ctx, u.String())
	if err != nil {
		return nil, nil, fmt.Errorf("connect to the task's Postgres: %w", err)
	}
	return inTaskPG{pg}, closer, nil
}

// containerMinIO makes the admin client of the task's MinIO container.
func (r *Runner) containerMinIO(rt runtime.Runtime, t task, ts *taskState, ns string) (data.MinIO, error) {
	pw := minioRootPassword(t)
	ts.hide("minio admin password", pw)
	mn, err := r.newMinIO(rt.Address(ns, minioService, minioPort), minioRootUser, pw)
	if err != nil {
		return nil, fmt.Errorf("connect to the task's MinIO: %w", err)
	}
	return inTaskMinIO{mn}, nil
}

// inTaskPG gives services and Jobs the address they reach the container at.
type inTaskPG struct{ data.Postgres }

func (p inTaskPG) BeginTemplate(ctx context.Context, name string, ext []string) (config.PostgresValues, error) {
	v, err := p.Postgres.BeginTemplate(ctx, name, ext)
	v.Host, v.Port = pgService, pgPort
	return v, err
}

func (p inTaskPG) EnsureTask(ctx context.Context, instance, taskID, template, password string) (config.PostgresValues, error) {
	v, err := p.Postgres.EnsureTask(ctx, instance, taskID, template, password)
	v.Host, v.Port = pgService, pgPort
	return v, err
}

// inTaskMinIO gives services the endpoint they reach the container at.
type inTaskMinIO struct{ data.MinIO }

func (m inTaskMinIO) EnsureTask(ctx context.Context, instance, taskID, secretKey string) (config.MinIOValues, bool, error) {
	v, seeded, err := m.MinIO.EnsureTask(ctx, instance, taskID, secretKey)
	v.Endpoint, v.Secure = net.JoinHostPort(minioService, strconv.Itoa(minioPort)), false
	return v, seeded, err
}

// newPostgres and newMinIO are the production data clients.
func newPostgres(ctx context.Context, adminURL string) (data.Postgres, func(), error) {
	p, err := data.NewPostgres(ctx, adminURL)
	if err != nil {
		return nil, nil, err
	}
	return p, p.Close, nil
}

func newMinIO(endpoint, accessKey, secretKey string) (data.MinIO, error) {
	return data.NewMinIO(endpoint, accessKey, secretKey, false)
}
