package runner

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/config"
	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/data"
	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/runtime"
	"github.com/nayanjaiswal1/shiplog/backend/internal/runnerapi"
)

// Milestone 1b steps: project secrets, prepare, and the task's data.
const (
	prepareTimeout  = 30 * 60 // seconds
	templateTimeout = 20 * 60
	jobReserveMiB   = 256 // kept out of a Job's memory
	// minJobMiB is the least memory a Job runs with beside the services the
	// task already runs; with less left, those services stop while it runs.
	minJobMiB      = 512
	maxSeedFiles   = 1000
	maxSeedBytes   = 200 << 20
	redisMemoryMiB = 128
	redisPort      = 6379
	redisReadySecs = 60
	// unpackTimeout bounds how long unpacking holds back ready_timeout.
	unpackTimeout = 30 * time.Minute
)

// keys of one generation of a task, computed once from its code archive.
type keys struct {
	shared   bool
	prepare  string // "" without prepare
	template string // TemplateName, "" without data.postgres
}

// gen is what the steps of one generation found so far. It is dropped
// when the generation changes, so a new generation starts over.
type gen struct {
	n        int64
	secrets  map[string]string // nil until fetched
	keys     *keys
	minio    *config.MinIOValues
	postgres *config.PostgresValues
	prepared bool
	// Milestone 3: the task's memory, its data containers and where its
	// data lives.
	memMiB                int
	dataSvcs              []runtime.Service
	dataSince             time.Time // the data containers were applied
	dataUp                bool      // ...and found ready
	sharedPG, sharedMinIO bool      // on the shared servers: in the cleanup ledger
	done                  bool      // every step passed; values is final
	// image is how the project image was had (milestone 6, the ready
	// event): "reused", "built", or "" without prepare.
	image string

	values config.Values
}

// steps runs the 1b steps of the task's generation and returns the values
// for its services. ok is false when this pass ends here: a Job or another
// preview is awaited (a recheck is set) or the task failed.
func (r *Runner) steps(ctx context.Context, rt runtime.Runtime, t task, ts *taskState, cfg *config.Config, hash, inst, ns string) (config.Values, bool) {
	if ts.gen == nil || ts.gen.n != t.Generation {
		ts.gen = &gen{n: t.Generation, memMiB: t.Settings.MemoryMiB}
	}
	g := ts.gen
	if g.done {
		return g.values, true
	}

	// 1. Project secrets; a fork PR preview gets none (milestone 5).
	if names := cfg.SecretNames(); len(names) > 0 && g.secrets == nil && t.Fork {
		g.secrets = make(map[string]string, len(names))
		for _, n := range names {
			g.secrets[n] = ""
		}
		if !ts.forkNoted {
			if err := r.opt.API.Report(ctx, t.ID, runnerapi.StateReport{State: ts.state, Detail: ts.detail,
				Events: []runnerapi.Event{{At: time.Now().UTC(), Level: "info", Message: "Fork PR: project secrets are not given to it."}}}); err != nil {
				g.secrets = nil
				r.passing(ctx, t, ts, err)
				return config.Values{}, false
			}
			ts.forkNoted = true
		}
	}
	if names := cfg.SecretNames(); len(names) > 0 && g.secrets == nil {
		res, err := r.opt.API.Secrets(ctx, t.ID, runnerapi.SecretsRequest{ConfigSHA256: hash, Names: names})
		if err != nil {
			r.passing(ctx, t, ts, err)
			return config.Values{}, false
		}
		for n, v := range res.Values {
			ts.hide(n, v)
		}
		if len(res.Missing) > 0 {
			r.fail(ctx, t, ts, "missing project secrets: "+strings.Join(res.Missing, ", ")+". Add them on the project's Secrets page.")
			return config.Values{}, false
		}
		if res.Values == nil {
			res.Values = map[string]string{}
		}
		g.secrets = res.Values
	}

	// 2. Data by the plan (milestone 3), image and keys.
	pl := ts.plan
	var pg *config.Postgres
	var mn *config.MinIO
	pgMode, mnMode := pl.mode(runnerapi.ChoicePostgres), pl.mode(runnerapi.ChoiceMinIO)
	if pgMode == runnerapi.ModeShared || pgMode == runnerapi.ModeContainer {
		pg = cfg.Data.Postgres
	}
	if mnMode == runnerapi.ModeShared || mnMode == runnerapi.ModeContainer {
		mn = cfg.Data.MinIO
	}
	image := r.image(cfg)
	if g.keys == nil {
		k, err := r.keys(t, cfg, image, pgMode == runnerapi.ModeContainer)
		if err != nil {
			r.fail(ctx, t, ts, err.Error())
			return config.Values{}, false
		}
		g.keys = k
	}
	k := g.keys
	link, err := url.Parse(strings.ReplaceAll(r.opt.PreviewURL, "{host}", t.PreviewHost))
	if err != nil {
		r.fail(ctx, t, ts, err.Error())
		return config.Values{}, false
	}
	vals := config.Values{
		PreviewURL:  link.String(),
		PreviewHost: link.Hostname(), // the full name: dev servers check the browser's host against it
		Key:         t.key,
		Secrets:     g.secrets,
	}
	if cfg.Data.Redis != nil && pl.mode(runnerapi.ChoiceRedis) == runnerapi.ModeContainer {
		vals.Redis = &config.RedisValues{Host: "redis", Port: redisPort}
	}
	if isUI(t) {
		vals.ServiceURLs = map[string]string{}
		for _, b := range pl.backend {
			vals.ServiceURLs[b] = r.backendURL(t, b)
		}
	}
	base := r.baseSpec(t, cfg, inst, ns)

	// 2b. Data containers, then the admin clients of each data service.
	g.dataSvcs = r.dataContainers(t, cfg, pl)
	if len(g.dataSvcs) > 0 && !g.dataUp && !r.startData(ctx, rt, t, ts, base, ns) {
		return config.Values{}, false
	}
	pgs, mns := r.opt.Postgres, r.opt.MinIO
	g.sharedPG, g.sharedMinIO = pgMode == runnerapi.ModeShared, mnMode == runnerapi.ModeShared
	if mnMode == runnerapi.ModeContainer {
		var err error
		if mns, err = r.containerMinIO(rt, t, ts, ns); err != nil {
			r.passing(ctx, t, ts, err)
			return config.Values{}, false
		}
	}
	if pg != nil && g.postgres == nil && pgMode == runnerapi.ModeContainer {
		p, closePG, err := r.containerPG(ctx, rt, t, ts, ns)
		if err != nil {
			r.passing(ctx, t, ts, err)
			return config.Values{}, false
		}
		defer closePG() // the pool lives for this pass's steps only
		pgs = p
	}

	// 3. MinIO: the bucket and its seed.
	if mn != nil && g.minio == nil {
		if !r.minio(ctx, t, ts, mns, mn, inst) {
			return config.Values{}, false
		}
	}
	vals.MinIO = g.minio

	// 4. A database that exists already needs no template.
	pw := runnerapi.Derive(t.key, "postgres")
	if pg != nil && g.postgres == nil {
		has, err := pgs.HasTask(ctx, inst, t.ID)
		if err != nil {
			r.passing(ctx, t, ts, fmt.Errorf("look for the task's database: %w", err))
			return config.Values{}, false
		}
		if has && !r.ensureDatabase(ctx, t, ts, pgs, inst, k.template, pw) {
			return config.Values{}, false
		}
	}
	vals.Postgres = g.postgres

	var st runtime.Status
	if (cfg.Prepare != nil && !g.prepared) || (pg != nil && g.postgres == nil) {
		var err error
		if st, err = rt.Status(ctx, ns); err != nil {
			r.passing(ctx, t, ts, fmt.Errorf("read the preview status: %w", err))
			return config.Values{}, false
		}
	}

	// 5. Prepare.
	if cfg.Prepare != nil && !g.prepared {
		if !r.prepare(ctx, rt, t, ts, cfg, image, base, st) {
			return config.Values{}, false
		}
	}

	// 6. Postgres from a template.
	if pg != nil && g.postgres == nil {
		ready, err := pgs.TemplateReady(ctx, k.template)
		if err != nil {
			r.passing(ctx, t, ts, fmt.Errorf("look for the database template: %w", err))
			return config.Values{}, false
		}
		if !ready && !r.template(ctx, rt, t, ts, pgs, pg, image, base, st) {
			return config.Values{}, false
		}
		if !r.ensureDatabase(ctx, t, ts, pgs, inst, k.template, pw) {
			return config.Values{}, false
		}
		// A container's template goes with its namespace.
		if !k.shared && pgMode == runnerapi.ModeShared {
			// It holds only this task's copy.
			if err := pgs.DropTemplate(ctx, k.template); err != nil {
				r.log.Warn("drop the task's own template; repair drops it once stale", "task", t.ID, "template", k.template, "error", err)
			}
		}
		vals.Postgres = g.postgres
	}

	g.values, g.done = vals, true
	return vals, true
}

// image is the config's image or the runner's default.
func (r *Runner) image(cfg *config.Config) string {
	if cfg.Image != "" {
		return cfg.Image
	}
	return r.opt.DefaultImage
}

// keys computes the prepare and template keys. Only a task on its base
// branch shares them (security.md, "Poisoned cache"); any other is keyed by
// its own id, so what its code writes reaches no other task.
// A template in the task's Postgres container is always its own.
func (r *Runner) keys(t task, cfg *config.Config, image string, pgContainer bool) (*keys, error) {
	shared := data.Shared(t.Ref, t.BaseBranch)
	own := ""
	if !shared {
		own = t.ID
	}
	var prepW, pgW []string
	if cfg.Prepare != nil {
		prepW = cfg.Prepare.Watch
	}
	if cfg.Data.Postgres != nil {
		pgW = cfg.Data.Postgres.Watch
	}
	prepSums, pgSums, err := r.watched(t.ID, prepW, pgW)
	if err != nil {
		return nil, err
	}
	k := &keys{shared: shared}
	if p := cfg.Prepare; p != nil {
		in := data.PrepareInput{ProjectID: t.Project, Repo: t.Repo, Ref: t.Ref, TaskID: own, Image: image, Run: p.Run, Watched: prepSums}
		if shared {
			in.Secrets, in.PrivateRepos = p.Secrets, p.PrivateRepos
		}
		if len(p.Watch) == 0 {
			in.Commit = t.Commit
		}
		k.prepare = data.PrepareKey(in)
	}
	if pg := cfg.Data.Postgres; pg != nil {
		in := data.TemplateInput{ProjectID: t.Project, Repo: t.Repo, Ref: t.Ref, TaskID: own, PrepareKey: k.prepare, Postgres: *pg, Watched: pgSums}
		if pgContainer {
			in.TaskID = t.ID
		}
		if len(pg.Watch) == 0 {
			in.Commit = t.Commit
		}
		k.template = data.TemplateName(r.instanceName(), data.TemplateKey(in))
	}
	return k, nil
}

func (r *Runner) instanceName() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.instance
}

// watched hashes each file of the code archive under the given repo paths
// (a path covers itself and everything under it). Nil without paths.
func (r *Runner) watched(taskID string, a, b []string) (map[string]string, map[string]string, error) {
	if len(a) == 0 && len(b) == 0 {
		return nil, nil, nil
	}
	sa, sb := map[string]string{}, map[string]string{}
	err := walkCode(r.cache.path(taskID), func(name string, _ *tar.Header, body io.Reader) error {
		inA, inB := under(name, a), under(name, b)
		if !inA && !inB {
			return nil
		}
		h := sha256.New()
		if _, err := io.Copy(h, body); err != nil {
			return fmt.Errorf("read %s: %w", name, err)
		}
		sum := hex.EncodeToString(h.Sum(nil))
		if inA {
			sa[name] = sum
		}
		if inB {
			sb[name] = sum
		}
		return nil
	})
	if len(a) == 0 {
		sa = nil
	}
	if len(b) == 0 {
		sb = nil
	}
	return sa, sb, err
}

func under(name string, paths []string) bool {
	for _, p := range paths {
		if name == p || strings.HasPrefix(name, p+"/") {
			return true
		}
	}
	return false
}

// walkCode calls fn for each regular file of a cached code archive, named
// without the archive's top-level folder.
func walkCode(path string, fn func(name string, h *tar.Header, body io.Reader) error) error {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open code: %w", err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("read code archive: %w", err)
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read code archive: %w", err)
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		_, rest, ok := strings.Cut(strings.TrimPrefix(h.Name, "./"), "/")
		if !ok || rest == "" {
			continue
		}
		if err := fn(rest, h, tr); err != nil {
			return err
		}
	}
}

// minio makes the task's bucket and copies the seed into it until one
// copy completes; the bucket is then marked, so later passes and
// generations leave what the preview wrote alone.
func (r *Runner) minio(ctx context.Context, t task, ts *taskState, mns data.MinIO, mn *config.MinIO, inst string) bool {
	if mn.Seed != "" {
		// Checked before the bucket is made: a seed too big fails the task
		// before any data exists.
		files, size := 0, int64(0)
		err := walkCode(r.cache.path(t.ID), func(name string, h *tar.Header, _ io.Reader) error {
			if under(name, []string{mn.Seed}) {
				files++
				size += h.Size
			}
			return nil
		})
		if err != nil {
			r.fail(ctx, t, ts, err.Error())
			return false
		}
		if files > maxSeedFiles || size > maxSeedBytes {
			r.fail(ctx, t, ts, fmt.Sprintf("data.minio.seed %s has %d files and %d MiB; the most is %d files and %d MiB",
				mn.Seed, files, size>>20, maxSeedFiles, maxSeedBytes>>20))
			return false
		}
	}
	secret := data.TaskSecretKey(runnerapi.Derive(t.key, "minio"))
	ts.hide("minio.secret_key", secret)
	if !live(ts.state) && r.reportStep(ctx, t, ts, "Creating data", "") {
		return false // a running preview (runner restart) stays ready meanwhile
	}
	bucket, login := data.TaskBucket(inst, t.ID), data.TaskAccessKey(inst, t.ID)
	if ts.gen.sharedMinIO && !r.recordData(ctx, t, ts, runnerapi.ResourceCreating, runnerapi.ResourceBucket, bucket, runnerapi.ResourceLogin, login) {
		return false
	}
	v, seeded, err := mns.EnsureTask(ctx, inst, t.ID, secret)
	if err != nil {
		err = fmt.Errorf("create the task's bucket: %w", err)
		if ts.gen.sharedMinIO {
			r.recordFailed(t, ts, runnerapi.ResourceBucket, bucket, true, runnerapi.ResourceCreating, err)
		}
		r.passing(ctx, t, ts, err)
		return false
	}
	if ts.gen.sharedMinIO && !r.recordData(ctx, t, ts, runnerapi.ResourceCreated, runnerapi.ResourceBucket, bucket, runnerapi.ResourceLogin, login) {
		return false
	}
	if !seeded {
		// A half-done copy is redone by the next pass: Put overwrites.
		if mn.Seed != "" {
			err := walkCode(r.cache.path(t.ID), func(name string, h *tar.Header, body io.Reader) error {
				if !under(name, []string{mn.Seed}) {
					return nil
				}
				obj := strings.TrimPrefix(name, mn.Seed+"/")
				if err := mns.Put(ctx, v.Bucket, obj, body, h.Size); err != nil {
					return fmt.Errorf("copy %s into the bucket: %w", name, err)
				}
				return nil
			})
			if err != nil {
				r.passing(ctx, t, ts, err)
				return false
			}
		}
		if err := mns.MarkSeeded(ctx, v.Bucket); err != nil {
			r.passing(ctx, t, ts, err)
			return false
		}
	}
	ts.gen.minio = &v
	return true
}

func (r *Runner) ensureDatabase(ctx context.Context, t task, ts *taskState, pgs data.Postgres, inst, tpl, pw string) bool {
	ts.hide("postgres.password", pw)
	if !live(ts.state) && r.reportStep(ctx, t, ts, "Creating data", "") {
		return false // a running preview (runner restart) stays ready meanwhile
	}
	db := data.TaskDatabase(inst, t.ID)
	if ts.gen.sharedPG && !r.recordData(ctx, t, ts, runnerapi.ResourceCreating, runnerapi.ResourceDatabase, db) {
		return false
	}
	v, err := pgs.EnsureTask(ctx, inst, t.ID, tpl, pw)
	if err != nil {
		err = fmt.Errorf("create the task's database: %w", err)
		if ts.gen.sharedPG {
			r.recordFailed(t, ts, runnerapi.ResourceDatabase, db, true, runnerapi.ResourceCreating, err)
		}
		r.passing(ctx, t, ts, err)
		return false
	}
	if ts.gen.sharedPG && !r.recordData(ctx, t, ts, runnerapi.ResourceCreated, runnerapi.ResourceDatabase, db) {
		return false
	}
	ts.gen.postgres = &v
	return true
}

// prepare makes sure the task has its prepared archive: an existing one,
// or one its own prepare Job builds while it holds the key's lock.
func (r *Runner) prepare(ctx context.Context, rt runtime.Runtime, t task, ts *taskState, cfg *config.Config, image string, base runtime.Spec, st runtime.Status) bool {
	k := ts.gen.keys
	path := r.cache.preparedPath(t.ID, k.prepare, k.shared)
	lock, name := "p:"+k.prepare, "prepare-"+k.prepare[:12]
	given := map[string]string{}
	var repos []string
	if k.shared {
		if !t.Fork {
			repos = cfg.Prepare.PrivateRepos
		}
		for _, n := range cfg.Prepare.Secrets {
			given[n] = ts.gen.secrets[n]
		}
	}
	job := func(mem int, env map[string]string) runtime.Job {
		return runtime.Job{
			Name: name, Image: image,
			Run:       "set -e\n" + strings.Join(cfg.Prepare.Run, "\n"),
			SecretEnv: env,
			UploadURL: r.opt.CodeBase + "/prepared/" + t.ID + "/" + runnerapi.Derive(t.key, "prepare-upload"),
			MemoryMiB: mem, TimeoutSecs: prepareTimeout,
		}
	}
	if r.assign(t.ID, path) {
		// Built, maybe by this task's Job, which has then sent it and is
		// ending: drop it.
		if slices.ContainsFunc(ts.jobs, func(j runtime.Job) bool { return j.Name == name }) {
			if err := r.dropJob(ctx, rt, t, ts, base, name); err != nil {
				r.passing(ctx, t, ts, fmt.Errorf("remove the finished prepare: %w", err))
				return false
			}
			r.built(t, ts, path, k.shared)
		} else if ts.gen.image == "" {
			ts.gen.image = "reused"
			if k.shared {
				r.planRefresh(t, ts, k.prepare, path, job(0, given), given, repos)
			}
		}
		r.unlock(lock, t.ID)
		ts.gen.prepared = true
		return true
	}
	if !r.lock(lock, t.ID) {
		r.reportStep(ctx, t, ts, "Waiting for another preview to install packages", "")
		r.after(ctx, r.startRecheck, t.ID, ts)
		return false
	}
	var accessErr error
	res, msg, err := r.runJob(ctx, rt, t, ts, base, st, name, func() runtime.Job {
		env, secrets, err := r.repoAccess(ctx, t, ts, repos, given)
		if err != nil {
			accessErr = err
			return runtime.Job{}
		}
		r.mu.Lock()
		r.uploads[t.ID] = &upload{path: path, secrets: secrets}
		r.mu.Unlock()
		return job(r.jobMemory(ts), env)
	})
	if accessErr != nil {
		r.unlock(lock, t.ID)
		if msg, ok := refused(accessErr); ok {
			r.fail(ctx, t, ts, msg)
		} else {
			r.passing(ctx, t, ts, accessErr)
		}
		return false
	}
	if err != nil {
		r.passing(ctx, t, ts, fmt.Errorf("run prepare: %w", err))
		return false
	}
	switch res {
	case jobWaiting:
		event := ""
		if !k.shared && len(cfg.Prepare.Secrets)+len(cfg.Prepare.PrivateRepos) > 0 {
			base := t.BaseBranch
			if base == "" {
				base = "the base branch"
			}
			event = "Installing packages; prepare.secrets and private_repos are given only to previews of " + base
		}
		r.reportStep(ctx, t, ts, "Installing packages", event)
		r.after(ctx, r.startRecheck, t.ID, ts)
		return false
	case jobFailed:
		if p := r.uploadProblem(t.ID); p != "" {
			msg = p
		}
		if err := r.dropJob(ctx, rt, t, ts, base, name); err != nil {
			r.passing(ctx, t, ts, fmt.Errorf("remove the failed prepare: %w", err))
			return false
		}
		r.unlock(lock, t.ID)
		r.fail(ctx, t, ts, "prepare failed: "+msg)
		return false
	}
	// Done: the Job's last step posted the archive. A runner restart in
	// between loses it; the Job is then dropped and runs again.
	if err := r.dropJob(ctx, rt, t, ts, base, name); err != nil {
		r.passing(ctx, t, ts, fmt.Errorf("remove the finished prepare: %w", err))
		return false
	}
	if !r.assign(t.ID, path) {
		r.after(ctx, r.startRecheck, t.ID, ts)
		return false
	}
	r.unlock(lock, t.ID)
	ts.gen.prepared = true
	r.built(t, ts, path, k.shared)

	return true
}

// template builds the database template with its Job while this task holds
// the template's lock: BeginTemplate, migrate and seed, FinishTemplate.
func (r *Runner) template(ctx context.Context, rt runtime.Runtime, t task, ts *taskState, pgs data.Postgres, pg *config.Postgres, image string, base runtime.Spec, st runtime.Status) bool {
	tpl := ts.gen.keys.template
	lock := "t:" + tpl
	if !r.lock(lock, t.ID) {
		r.reportStep(ctx, t, ts, "Waiting for another preview to make the database template", "")
		r.after(ctx, r.startRecheck, t.ID, ts)
		return false
	}
	name := "pgtpl-" + strings.TrimPrefix(tpl, "sl_"+r.instanceName()+"_t_")[:12]
	var beginErr error
	res, msg, err := r.runJob(ctx, rt, t, ts, base, st, name, func() runtime.Job {
		v, err := pgs.BeginTemplate(ctx, tpl, pg.Extensions)
		if err != nil {
			beginErr = err
			return runtime.Job{}
		}
		ts.hide("postgres.password", v.Password)
		return runtime.Job{
			Name: name, Image: image, Run: templateScript(pg),
			Env: map[string]string{
				"PGHOST": v.Host, "PGPORT": fmt.Sprint(v.Port), "PGUSER": v.User, "PGDATABASE": v.Database,
			},
			SecretEnv: map[string]string{"PGPASSWORD": v.Password, "DATABASE_URL": v.URL()},
			MemoryMiB: r.jobMemory(ts), TimeoutSecs: templateTimeout,
		}
	})
	if beginErr != nil {
		r.unlock(lock, t.ID)
		r.passing(ctx, t, ts, fmt.Errorf("start the database template: %w", beginErr))
		return false
	}
	if err != nil {
		r.passing(ctx, t, ts, fmt.Errorf("make the database template: %w", err))
		return false
	}
	switch res {
	case jobWaiting:
		r.reportStep(ctx, t, ts, "Making the database template", "")
		r.after(ctx, r.startRecheck, t.ID, ts)
		return false
	case jobFailed:
		if err := r.dropJob(ctx, rt, t, ts, base, name); err != nil {
			r.passing(ctx, t, ts, fmt.Errorf("remove the failed template Job: %w", err))
			return false
		}
		if err := pgs.DropTemplate(ctx, tpl); err != nil {
			r.log.Warn("drop a failed template; repair drops it once stale", "task", t.ID, "template", tpl, "error", err)
		}
		r.unlock(lock, t.ID)
		r.fail(ctx, t, ts, "making the database template failed: "+msg)
		return false
	}
	if err := pgs.FinishTemplate(ctx, tpl); err != nil {
		r.passing(ctx, t, ts, fmt.Errorf("finish the database template: %w", err))
		return false
	}
	if err := r.dropJob(ctx, rt, t, ts, base, name); err != nil {
		r.passing(ctx, t, ts, fmt.Errorf("remove the finished template Job: %w", err))
		return false
	}
	r.unlock(lock, t.ID)
	return true
}

// templateScript runs migrate, then the seed command or each seed file.
func templateScript(pg *config.Postgres) string {
	lines := []string{}
	if pg.Migrate != "" {
		lines = append(lines, pg.Migrate)
	}
	if pg.SeedRun != "" {
		lines = append(lines, pg.SeedRun)
	}
	for _, f := range pg.SeedFiles {
		lines = append(lines, "psql -v ON_ERROR_STOP=1 -1 -f "+shellQuote(f))
	}
	if len(lines) == 0 {
		lines = append(lines, "true")
	}
	return strings.Join(lines, "\n")
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

type jobResult int

const (
	jobWaiting jobResult = iota
	jobDone
	jobFailed
)

// runJob makes sure the Job runs for this generation and reports how it
// ended. A Job of that name that this generation did not add (an earlier
// generation's, or one left from before a runner restart) is dropped first
// and awaited until gone, so a failed Job is never found again. start
// builds the Job just before it is added.
func (r *Runner) runJob(ctx context.Context, rt runtime.Runtime, t task, ts *taskState, base runtime.Spec, st runtime.Status, name string, start func() runtime.Job) (jobResult, string, error) {
	if ts.jobGen[name] == t.Generation {
		s, ok := st.Jobs[name]
		switch {
		case !ok:
			// Not seen yet, or removed behind our back: apply again.
			return jobWaiting, "", r.ensureJobs(ctx, rt, t, ts, base)
		case s.Failed:
			return jobFailed, s.Message, nil
		case s.Done:
			return jobDone, "", nil
		}
		return jobWaiting, "", nil
	}
	if slices.ContainsFunc(ts.jobs, func(j runtime.Job) bool { return j.Name == name }) {
		return jobWaiting, "", r.dropJob(ctx, rt, t, ts, base, name)
	}
	if _, ok := st.Jobs[name]; ok {
		// Not in the Spec, still in the cluster: make sure it goes.
		return jobWaiting, "", r.ensureJobs(ctx, rt, t, ts, base)
	}
	j := start()
	if j.Name == "" {
		return jobWaiting, "", nil // start failed; the caller reports it
	}
	ts.jobs = append(ts.jobs, j)
	ts.jobGen[name] = t.Generation
	return jobWaiting, "", r.ensureJobs(ctx, rt, t, ts, base)
}

// dropJob takes the Job (and its Secret) out of the task's Spec.
func (r *Runner) dropJob(ctx context.Context, rt runtime.Runtime, t task, ts *taskState, base runtime.Spec, name string) error {
	ts.jobs = slices.DeleteFunc(ts.jobs, func(j runtime.Job) bool { return j.Name == name })
	delete(ts.jobGen, name)
	if strings.HasPrefix(name, "prepare-") {
		r.mu.Lock()
		delete(r.uploads, t.ID)
		r.mu.Unlock()
	}
	return r.ensureJobs(ctx, rt, t, ts, base)
}

// ensureJobs applies the task's Jobs beside the services it already runs.
func (r *Runner) ensureJobs(ctx context.Context, rt runtime.Runtime, t task, ts *taskState, base runtime.Spec) error {
	if r.stale(t) {
		return errors.New("the task changed meanwhile")
	}
	s := base
	s.Services, s.Jobs = withData(ts), slices.Clone(ts.jobs)
	if err := r.ensure(ctx, rt, t, ts, s); err != nil {
		return fmt.Errorf("apply the task's jobs: %w", err)
	}
	return nil
}

// jobMemory is what a Job gets: the task's limit less a reserve and the
// services that keep running beside it.
// ponytail: with less than minJobMiB left, those services stop while the
// Job runs (they come back with the final Ensure); give Jobs their own
// quota if long-running previews must stay up through a rebuild.
func (r *Runner) jobMemory(ts *taskState) int {
	limit, used, data := ts.gen.memMiB, 0, 0
	for _, s := range withData(ts) {
		used += s.MemoryMiB
	}
	for _, s := range ts.gen.dataSvcs {
		data += s.MemoryMiB
	}
	if m := limit - jobReserveMiB - used; m >= minJobMiB {
		return m
	}
	ts.services = nil // the data containers keep running: the Job needs them
	return max(limit-jobReserveMiB-data, minJobMiB)
}

// withData is what a Job runs beside: the task's services and its data
// containers, each once.
func withData(ts *taskState) []runtime.Service {
	out := slices.Clone(ts.services)
	if ts.gen == nil {
		return out
	}
	for _, d := range ts.gen.dataSvcs {
		if !slices.ContainsFunc(out, func(s runtime.Service) bool { return s.Name == d.Name }) {
			out = append(out, d)
		}
	}
	return out
}

// reportStep shows which step a starting task is in; event, when set, is
// the timeline line instead of the step. It reports true when the pass
// must stop because the report failed (a recheck is then set).
func (r *Runner) reportStep(ctx context.Context, t task, ts *taskState, step, event string) bool {
	if ts.state == runnerapi.StateStarting && ts.detail == step {
		return false
	}
	if r.setState(ctx, t, ts, runnerapi.StateStarting, step, event, nil) {
		return false
	}
	r.after(ctx, r.retryAfter, t.ID, ts)
	return true
}

// lock takes an in-memory build lock for owner; false when another task
// holds it. One task per key builds; the others wait and reuse.
func (r *Runner) lock(key, owner string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if o, ok := r.locks[key]; ok && o != owner {
		return false
	}
	r.locks[key] = owner
	return true
}

func (r *Runner) unlock(key, owner string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.locks[key] == owner {
		delete(r.locks, key)
	}
}

// forget drops what the runner holds in memory for a task: its build
// locks, its upload and its prepared archive. Call with mu held.
func (r *Runner) forget(id string) {
	for k, o := range r.locks {
		if o == id {
			delete(r.locks, k)
		}
	}
	delete(r.uploads, id)
	delete(r.prepared, id)
	delete(r.bundles, id)
	for k, o := range r.refreshing {
		if o == id {
			delete(r.refreshing, k)
		}
	}
}

// assign gives the task the prepared archive at path and marks it used
// now; false when it is not there. Under mu, so repair (which drops unused
// archives under mu too) never removes one between the check and here.
func (r *Runner) assign(id, path string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now()
	if os.Chtimes(path, now, now) != nil {
		return false
	}
	r.prepared[id] = path
	return true
}

func (r *Runner) uploadProblem(id string) string {
	r.mu.Lock()
	u := r.uploads[id]
	r.mu.Unlock()
	if u == nil {
		return ""
	}
	return u.problemText()
}

// deleteData removes the task's database and bucket on the shared servers,
// recording deleting and deleted for those in the cleanup ledger.
func (r *Runner) deleteData(ctx context.Context, t task, ts *taskState, inst string) error {
	var errs []error
	step := func(del func(context.Context, string, string) error, what string, res ...[2]string) {
		var mine [][2]string
		for _, x := range res {
			if e, ok := r.ledger.get(t.ID, x[0], x[1]); ok && e.State != runnerapi.ResourceDeleted {
				mine = append(mine, x)
			}
		}
		for _, x := range mine {
			if err := r.record(t, x[0], x[1], true, runnerapi.ResourceDeleting); err != nil {
				errs = append(errs, err)
				return
			}
		}
		if err := del(ctx, inst, t.ID); err != nil {
			err = fmt.Errorf("%s: %w", what, err)
			for _, x := range mine {
				r.recordFailed(t, ts, x[0], x[1], true, runnerapi.ResourceDeleting, err)
			}
			errs = append(errs, err)
			return
		}
		for _, x := range mine {
			if err := r.record(t, x[0], x[1], true, runnerapi.ResourceDeleted); err != nil {
				errs = append(errs, err)
			}
		}
	}
	db, bucket, login := data.TaskDatabase(inst, t.ID), data.TaskBucket(inst, t.ID), data.TaskAccessKey(inst, t.ID)
	if r.opt.Postgres != nil {
		step(r.opt.Postgres.DeleteTask, "database "+db, [2]string{runnerapi.ResourceDatabase, db})
	}
	if r.opt.MinIO != nil {
		step(r.opt.MinIO.DeleteTask, "bucket "+bucket, [2]string{runnerapi.ResourceBucket, bucket}, [2]string{runnerapi.ResourceLogin, login})
	}
	return errors.Join(errs...)
}

// recordData records a step of shared data resources; false when the
// ledger cannot be written (the pass ends and retries).
func (r *Runner) recordData(ctx context.Context, t task, ts *taskState, state string, kindName ...string) bool {
	for i := 0; i+1 < len(kindName); i += 2 {
		// Nothing new: made already, or a retry of a failed create (which
		// keeps its attempts).
		if e, ok := r.ledger.get(t.ID, kindName[i], kindName[i+1]); ok && ((e.State == state && e.Attempts == 0) ||
			(state == runnerapi.ResourceCreating && (e.State == runnerapi.ResourceCreating || e.State == runnerapi.ResourceCreated))) {
			continue
		}
		if err := r.record(t, kindName[i], kindName[i+1], true, state); err != nil {
			r.passing(ctx, t, ts, err)
			return false
		}
	}
	return true
}
