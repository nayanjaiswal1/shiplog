package runner

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/config"
	"github.com/nayanjaiswal1/shiplog/backend/internal/runnerapi"
)

const (
	// MaxCode caps a downloaded archive, like the API does.
	MaxCode = 500 << 20
	// maxUnpacked caps what checking an archive decompresses, against gzip bombs.
	maxUnpacked = 8 << 30
	// MaxConfig is the largest preview.yml accepted (the API stores at most this).
	MaxConfig = 64 << 10
)

var (
	errNoConfig       = errors.New("no " + config.Path)
	errConfigTooBig   = fmt.Errorf("%s is larger than %d KiB", config.Path, MaxConfig>>10)
	errCodeTooBig     = fmt.Errorf("the code archive is larger than %d MiB", MaxCode>>20)
	errUnpackedTooBig = fmt.Errorf("the code archive unpacks to more than %d GiB", maxUnpacked>>30)
	errCacheFull      = errors.New("the runner's code cache is full")
)

// cache keeps one gzip tar per task at <dir>/<task>.tar.gz, and the
// prepared archives under <prepared>. A file exists only once it is
// complete: downloads go to a temp file that is renamed. A download or an
// upload starts only while its largest size fits in budget bytes, so the
// cache never fills the data volume (an emptyDir over its sizeLimit gets
// the runner pod evicted).
type cache struct {
	dir      string
	prepared string
	budget   int64

	mu       sync.Mutex
	reserved int64 // the largest size of each transfer in progress
}

func newCache(dataDir string, budget int64) (*cache, error) {
	dir := filepath.Join(dataDir, "code")
	prepared := filepath.Join(dataDir, "prepared")
	for _, d := range []string{dir, prepared} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return nil, fmt.Errorf("code cache: %w", err)
		}
	}
	// Temp files left by a crash are never complete.
	for _, pat := range []string{filepath.Join(dir, "*.tmp"), filepath.Join(prepared, "*.part"), filepath.Join(prepared, "*", "*.part")} {
		tmps, _ := filepath.Glob(pat)
		for _, t := range tmps {
			_ = os.Remove(t)
		}
	}
	return &cache{dir: dir, prepared: prepared, budget: budget}, nil
}

// path is only called with ids validated as UUIDs.
func (c *cache) path(taskID string) string { return filepath.Join(c.dir, taskID+".tar.gz") }

// fetch makes sure the task's archive is cached, downloading it with open.
// A size or format problem is permanent (errBadArchive); others may pass.
func (c *cache) fetch(ctx context.Context, taskID string, open func(context.Context, string) (io.ReadCloser, error)) (string, error) {
	dst := c.path(taskID)
	if _, err := os.Stat(dst); err == nil {
		return dst, nil
	}
	if err := c.reserve(MaxCode); err != nil {
		return "", err
	}
	defer c.release(MaxCode)
	body, err := open(ctx, taskID)
	if err != nil {
		return "", err
	}
	defer body.Close()
	f, err := os.CreateTemp(c.dir, taskID+".*.tmp")
	if err != nil {
		return "", fmt.Errorf("code cache: %w", err)
	}
	tmp := f.Name()
	ok := false
	defer func() {
		if !ok {
			f.Close()
			os.Remove(tmp)
		}
	}()
	n, err := io.Copy(f, io.LimitReader(body, MaxCode+1))
	if err != nil {
		return "", fmt.Errorf("download code: %w", err)
	}
	if n > MaxCode {
		return "", permanent(errCodeTooBig)
	}
	if err := f.Sync(); err != nil {
		return "", fmt.Errorf("code cache: %w", err)
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return "", fmt.Errorf("code cache: %w", err)
	}
	// The API cuts the stream at its cap; a cut archive fails here.
	if err := checkArchive(f); err != nil {
		return "", permanent(fmt.Errorf("the code archive is broken: %w", err))
	}
	if err := f.Close(); err != nil {
		return "", fmt.Errorf("code cache: %w", err)
	}
	if err := os.Rename(tmp, dst); err != nil {
		return "", fmt.Errorf("code cache: %w", err)
	}
	ok = true
	return dst, nil
}

// reserve claims room for one more archive of at most n bytes: the
// complete archives on disk (code and prepared) plus the largest size of
// each transfer in progress (its temp file included) must stay within the
// budget.
func (c *cache) reserve(n int64) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	var used int64
	for _, d := range []string{c.dir, c.prepared} {
		err := filepath.WalkDir(d, func(_ string, e fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if fi, err := e.Info(); err == nil && !e.IsDir() && (strings.HasSuffix(e.Name(), ".tar.gz") || strings.HasSuffix(e.Name(), ".bundle")) {
				used += fi.Size()
			}
			return nil
		})
		if err != nil {
			return fmt.Errorf("code cache: %w", err)
		}
	}
	if used+c.reserved+n > c.budget {
		return fmt.Errorf("%w (%d MiB of %d MiB in use); waiting for other previews to close",
			errCacheFull, (used+c.reserved)>>20, c.budget>>20)
	}
	c.reserved += n
	return nil
}

func (c *cache) release(n int64) {
	c.mu.Lock()
	c.reserved -= n
	c.mu.Unlock()
}

// remove deletes the task's code, its push bundles and its own prepared
// archives.
func (c *cache) remove(taskID string) error {
	if err := c.removeCode(taskID); err != nil {
		return err
	}
	bundles, _ := filepath.Glob(filepath.Join(c.dir, taskID+".push-*.bundle"))
	for _, b := range bundles {
		if err := os.Remove(b); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove push bundle: %w", err)
		}
	}
	if err := os.RemoveAll(filepath.Join(c.prepared, taskID)); err != nil {
		return fmt.Errorf("remove prepared archives: %w", err)
	}
	return nil
}

// removeCode deletes the task's code archive, so the next fetch downloads
// it again.
func (c *cache) removeCode(taskID string) error {
	if err := os.Remove(c.path(taskID)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove code: %w", err)
	}
	return nil
}

// bundlePath is where a push's git bundle is kept (milestone 5).
func (c *cache) bundlePath(taskID string, pushID int64) string {
	return filepath.Join(c.dir, fmt.Sprintf("%s.push-%d.bundle", taskID, pushID))
}

// storeBundle writes what write produces to the push's bundle, at most
// MaxCode bytes, like a code archive; the file exists only once complete.
func (c *cache) storeBundle(taskID string, pushID int64, write func(io.Writer) error) (string, error) {
	if err := c.reserve(MaxCode); err != nil {
		return "", err
	}
	defer c.release(MaxCode)
	f, err := os.CreateTemp(c.dir, taskID+".*.tmp")
	if err != nil {
		return "", fmt.Errorf("code cache: %w", err)
	}
	tmp := f.Name()
	ok := false
	defer func() {
		if !ok {
			f.Close()
			os.Remove(tmp)
		}
	}()
	if err := write(&capped{w: f, left: MaxCode}); err != nil {
		return "", err
	}
	if err := f.Close(); err != nil {
		return "", fmt.Errorf("code cache: %w", err)
	}
	dst := c.bundlePath(taskID, pushID)
	if err := os.Rename(tmp, dst); err != nil {
		return "", fmt.Errorf("code cache: %w", err)
	}
	ok = true
	return dst, nil
}

var errBundleTooBig = fmt.Errorf("the work is larger than %d MiB as a git bundle", MaxCode>>20)

// capped writes at most left bytes, then fails with errBundleTooBig.
type capped struct {
	w    io.Writer
	left int64
}

func (c *capped) Write(p []byte) (int, error) {
	if int64(len(p)) > c.left {
		return 0, errBundleTooBig
	}
	c.left -= int64(len(p))
	return c.w.Write(p)
}

// preparedPath is where a prepared archive lives: shared ones by key,
// a task's own under its id (removed with the task).
func (c *cache) preparedPath(taskID, key string, shared bool) string {
	if shared {
		return filepath.Join(c.prepared, key+".tar.gz")
	}
	return filepath.Join(c.prepared, taskID, key+".tar.gz")
}

// dropUnused deletes shared prepared archives not used since before,
// except those in inUse (assigned to a task whose pods may restart later).
func (c *cache) dropUnused(before time.Time, inUse map[string]bool) []string {
	files, _ := filepath.Glob(filepath.Join(c.prepared, "*.tar.gz"))
	var dropped []string
	for _, f := range files {
		if inUse[f] {
			continue
		}
		if fi, err := os.Stat(f); err == nil && fi.ModTime().Before(before) && os.Remove(f) == nil {
			_ = removeFile(metaPath(f)) // its project image record (milestone 6)
			dropped = append(dropped, filepath.Base(f))
		}

	}
	return dropped
}

// checkArchive reads the whole gzip tar, so truncation or a bad checksum fails.
func checkArchive(r io.Reader) error {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return err
	}
	lim := &io.LimitedReader{R: gz, N: maxUnpacked + 1}
	err = walkTar(lim)
	if lim.N <= 0 {
		return errUnpackedTooBig
	}
	return err
}

func walkTar(r io.Reader) error {
	tr := tar.NewReader(r)
	for {
		if _, err := tr.Next(); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return err
		}
	}
	// Past the tar trailer, gzip verifies its checksum at EOF.
	_, err := io.Copy(io.Discard, r)
	return err
}

// readConfig returns the body of config.Path in a GitHub-style archive,
// where every entry sits under one top-level folder that is stripped.
func readConfig(r io.Reader) ([]byte, error) {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return nil, fmt.Errorf("read code archive: %w", err)
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil, errNoConfig
		}
		if err != nil {
			return nil, fmt.Errorf("read code archive: %w", err)
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		_, rest, ok := strings.Cut(strings.TrimPrefix(h.Name, "./"), "/")
		if !ok || rest != config.Path {
			continue
		}
		if h.Size > MaxConfig {
			return nil, errConfigTooBig
		}
		b, err := io.ReadAll(io.LimitReader(tr, MaxConfig+1))
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", config.Path, err)
		}
		if len(b) > MaxConfig {
			return nil, errConfigTooBig
		}
		return b, nil
	}
}

func readConfigFile(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open code: %w", err)
	}
	defer f.Close()
	return readConfig(f)
}

// codeServer serves task pods: GET /code/<task id>/<Derive(key,"code")>,
// GET /prepared/<task id>/<Derive(key,"prepared")>, the prepare Job's
// POST /prepared/<task id>/<Derive(key,"prepare-upload")> and the push
// Job's GET /bundle/<task id>/<Derive(key,"bundle-<push id>")>. Anything
// else, including a wrong secret, is 404.
type codeServer struct {
	cache *cache
	key   func(taskID string) ([]byte, bool) // preview key of a task in the latest poll
	// prepared is the archive assigned to the task, "" when none.
	prepared func(taskID string) string
	// upload is the task's running prepare Job's upload, nil when none.
	upload func(taskID string) *upload
	// bundle is the task's push bundle, nil when none.
	bundle func(taskID string) *bundleRef
}

func (s *codeServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(r.URL.Path, "/")
	if len(parts) != 4 || parts[0] != "" || !validID(parts[2]) {
		http.NotFound(w, r)
		return
	}
	id, secret := parts[2], parts[3]
	key, ok := s.key(id)
	if !ok {
		http.NotFound(w, r)
		return
	}
	is := func(purpose string) bool {
		return subtle.ConstantTimeCompare([]byte(runnerapi.Derive(key, purpose)), []byte(secret)) == 1
	}
	get := r.Method == http.MethodGet || r.Method == http.MethodHead
	switch {
	case parts[1] == "code" && get && is("code"):
		serveFile(w, r, s.cache.path(id), "application/gzip")
	case parts[1] == "bundle" && get:
		b := s.bundle(id)
		if b == nil || !is(bundlePurpose(b.push)) {
			http.NotFound(w, r)
			return
		}
		serveFile(w, r, b.path, "application/octet-stream")
	case parts[1] == "prepared" && get && is("prepared"):
		p := s.prepared(id)
		if p == "" {
			http.NotFound(w, r)
			return
		}
		now := time.Now()
		_ = os.Chtimes(p, now, now) // in use: keeps a shared archive from expiring
		serveFile(w, r, p, "application/gzip")
	case parts[1] == "prepared" && r.Method == http.MethodPost && is("prepare-upload"):
		u := s.upload(id)
		if u == nil {
			http.NotFound(w, r)
			return
		}
		s.receive(w, r, u)
	default:
		http.NotFound(w, r)
	}
}

func serveFile(w http.ResponseWriter, r *http.Request, path, contentType string) {
	f, err := os.Open(path)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", contentType)
	http.ServeContent(w, r, "", time.Time{}, f)
}
