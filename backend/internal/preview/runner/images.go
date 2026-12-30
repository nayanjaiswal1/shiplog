package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/runtime"
	"github.com/nayanjaiswal1/shiplog/backend/internal/runnerapi"
)

// Milestone 6 (contracts §3.5): a shared project image (the prepared
// archive of a base-branch prepare) older than ImageMaxAge is still given
// to the task that needs it, and that task's namespace also runs a refresh
// Job. Its upload replaces the archive only when the upload check passes;
// a failed refresh keeps the old one and is retried by a later task after
// refreshRetry.
const refreshRetry = time.Hour

// imageMeta is kept beside a shared archive: who it belongs to and when it
// was built (its mtime moves on every use).
type imageMeta struct {
	Project string    `json:"project"`
	BuiltAt time.Time `json:"built_at"`
}

func metaPath(archive string) string { return strings.TrimSuffix(archive, ".tar.gz") + ".meta" }

// writeMeta records that the archive was built now. Atomic: temp, rename.
func writeMeta(archive, project string) error {
	b, _ := json.Marshal(imageMeta{Project: project, BuiltAt: time.Now().UTC()}) // always encodes
	tmp := metaPath(archive) + ".part"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return fmt.Errorf("project image record: %w", err)
	}
	if err := os.Rename(tmp, metaPath(archive)); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("project image record: %w", err)
	}
	return nil
}

func readMeta(archive string) (imageMeta, bool) {
	b, err := os.ReadFile(metaPath(archive))
	var m imageMeta
	if err != nil || json.Unmarshal(b, &m) != nil || m.BuiltAt.IsZero() {
		return imageMeta{}, false
	}
	return m, true
}

// refresh is a task's refresh of a project image; the worker's.
type refresh struct {
	key, name, path string
	job             runtime.Job
	secrets         map[string]string
	repos           []string // private_repos; their tokens are minted at the start
	project         string
	started         bool
}

// planRefresh notes, for a task that got the shared archive at path, a
// refresh when the archive is older than ImageMaxAge. job is the prepare
// Job that would build it; it runs once the task is ready (refreshImage).
func (r *Runner) planRefresh(t task, ts *taskState, key, path string, job runtime.Job, secrets map[string]string, repos []string) {
	m, ok := readMeta(path)
	if !ok {
		// An archive from before milestone 6: its age is unknown, count
		// from now.
		if err := writeMeta(path, t.Project); err != nil {
			r.log.Warn("record a project image", "task", t.ID, "error", err)
		}
		return
	}
	r.mu.Lock()
	bad, busy := r.refreshBad[key], r.refreshing[key] != ""
	r.mu.Unlock()
	if ts.refresh != nil || busy || time.Since(m.BuiltAt) < r.opt.ImageMaxAge || time.Since(bad) < refreshRetry {
		return
	}
	job.Name = "prepare-" + key[:12] + "-r"
	ts.refresh = &refresh{key: key, name: job.Name, path: path, job: job, secrets: secrets, repos: repos, project: t.Project}
}

// refreshImage starts a ready task's planned refresh and ends it when its
// Job ends. Worker only.
func (r *Runner) refreshImage(ctx context.Context, rt runtime.Runtime, t task, ts *taskState, st runtime.Status) {
	rf := ts.refresh
	if rf == nil || ts.state != runnerapi.StateReady {
		return
	}
	r.mu.Lock()
	ns := r.nsOf(t)
	inst := r.instance
	r.mu.Unlock()
	base := r.baseSpec(t, ts.cfg, inst, ns)
	if !rf.started {
		used := 0
		for _, s := range withData(ts) {
			used += s.MemoryMiB
		}
		mem := t.Settings.MemoryMiB - jobReserveMiB - used
		// ponytail: a refresh only runs beside the services when the task
		// has minJobMiB to spare; give Jobs their own quota if refreshes
		// keep being skipped.
		if mem < minJobMiB || !r.lock("p:"+rf.key, t.ID) {
			ts.refresh = nil
			return
		}
		env, secrets, err := r.repoAccess(ctx, t, ts, rf.repos, rf.secrets)
		if err != nil {
			r.log.Warn("start a project image refresh", "task", t.ID, "error", err)
			r.endRefresh(ctx, rt, t, ts, base, false)
			return
		}
		rf.job.SecretEnv, rf.secrets = env, secrets
		r.mu.Lock()
		r.refreshing[rf.key] = t.ID
		r.uploads[t.ID] = &upload{path: rf.path, secrets: rf.secrets}
		r.mu.Unlock()
		rf.job.MemoryMiB, rf.started = mem, true
		ts.jobs = append(ts.jobs, rf.job)
		if err := r.ensureJobs(ctx, rt, t, ts, base); err != nil {
			r.log.Warn("start a project image refresh", "task", t.ID, "error", err)
			r.endRefresh(ctx, rt, t, ts, base, false)
			return
		}
		r.log.Info("rebuilding an old project image", "task", t.ID, "key", rf.key[:12])
		r.after(ctx, r.startRecheck, t.ID, ts)
		return
	}
	js, ok := st.Jobs[rf.name]
	switch {
	case !ok, !js.Done && !js.Failed:
		r.after(ctx, r.startRecheck, t.ID, ts)
	case js.Done && r.uploadProblem(t.ID) == "":
		r.log.Info("rebuilt a project image", "task", t.ID, "key", rf.key[:12])
		r.endRefresh(ctx, rt, t, ts, base, true)
	default:
		r.log.Warn("a project image refresh failed; the old image stays", "task", t.ID, "key", rf.key[:12], "error", ts.redact(js.Message+" "+r.uploadProblem(t.ID)))
		r.endRefresh(ctx, rt, t, ts, base, false)
	}
}

// endRefresh drops the refresh Job and its lock; a failure is retried
// after refreshRetry.
func (r *Runner) endRefresh(ctx context.Context, rt runtime.Runtime, t task, ts *taskState, base runtime.Spec, ok bool) {
	rf := ts.refresh
	if ok {
		if err := writeMeta(rf.path, rf.project); err != nil {
			r.log.Warn("record a project image", "task", t.ID, "error", err)
		}
	}
	r.mu.Lock()
	if !ok {
		r.refreshBad[rf.key] = time.Now()
	}
	r.mu.Unlock()

	r.unrefresh(t.ID)
	if err := r.dropJob(ctx, rt, t, ts, base, rf.name); err != nil {
		r.log.Warn("remove a project image refresh", "task", t.ID, "error", err)
	}
	r.unlock("p:"+rf.key, t.ID)
	ts.refresh = nil
}

// unrefresh forgets the refreshes the task runs.
func (r *Runner) unrefresh(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for k, o := range r.refreshing {
		if o == id {
			delete(r.refreshing, k)
		}
	}
}

// images are the shared project images for CacheReport.Images. mu held.
func (r *Runner) images() []runnerapi.ProjectImage {
	out := []runnerapi.ProjectImage{}
	files, _ := filepath.Glob(filepath.Join(r.cache.prepared, "*.tar.gz"))
	for _, f := range files {
		key := strings.TrimSuffix(filepath.Base(f), ".tar.gz")
		m, ok := readMeta(f)
		fi, err := os.Stat(f)
		if !ok || err != nil || !preparedKeyRe.MatchString(key) || !validID(m.Project) {
			continue
		}
		out = append(out, runnerapi.ProjectImage{Project: m.Project, Key: key[:12], BuiltAt: m.BuiltAt,
			SizeMiB: int((fi.Size() + 1<<20 - 1) >> 20), Rebuilding: r.refreshing[key] != ""})
	}
	slices.SortFunc(out, func(a, b runnerapi.ProjectImage) int { return b.BuiltAt.Compare(a.BuiltAt) })
	return out[:min(len(out), runnerapi.MaxCacheItems)]
}

// preparedKeyRe is a shared archive's name: a prepare key.
var preparedKeyRe = regexp.MustCompile(`^[0-9a-f]{12,64}$`)

// built notes that the task's own prepare Job made the archive at path;
// a shared one gets its build time recorded.
func (r *Runner) built(t task, ts *taskState, path string, shared bool) {
	ts.gen.image = "built"
	if !shared {
		return
	}
	if err := writeMeta(path, t.Project); err != nil {
		r.log.Warn("record a project image", "task", t.ID, "error", err)
	}
}
