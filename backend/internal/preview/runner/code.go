package runner

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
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

// cache keeps one gzip tar per task at <dir>/<task>.tar.gz. A file exists
// only once it is complete: downloads go to a temp file that is renamed.
// A download starts only while MaxCode more fits in budget bytes, so the
// cache never fills the data volume (an emptyDir over its sizeLimit gets
// the runner pod evicted).
type cache struct {
	dir    string
	budget int64

	mu       sync.Mutex
	reserved int64 // MaxCode for each download in progress
}

func newCache(dataDir string, budget int64) (*cache, error) {
	dir := filepath.Join(dataDir, "code")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("code cache: %w", err)
	}
	// Temp files left by a crash are never complete.
	tmps, _ := filepath.Glob(filepath.Join(dir, "*.tmp"))
	for _, t := range tmps {
		_ = os.Remove(t)
	}
	return &cache{dir: dir, budget: budget}, nil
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
	if err := c.reserve(); err != nil {
		return "", err
	}
	defer c.release()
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

// reserve claims room for one more archive: the complete archives on disk
// plus MaxCode for each download in progress (its temp file included) must
// stay within the budget.
func (c *cache) reserve() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	es, err := os.ReadDir(c.dir)
	if err != nil {
		return fmt.Errorf("code cache: %w", err)
	}
	var used int64
	for _, e := range es {
		if fi, err := e.Info(); err == nil && strings.HasSuffix(e.Name(), ".tar.gz") {
			used += fi.Size()
		}
	}
	if used+c.reserved+MaxCode > c.budget {
		return fmt.Errorf("%w (%d MiB of %d MiB in use); waiting for other previews to close",
			errCacheFull, (used+c.reserved)>>20, c.budget>>20)
	}
	c.reserved += MaxCode
	return nil
}

func (c *cache) release() {
	c.mu.Lock()
	c.reserved -= MaxCode
	c.mu.Unlock()
}

func (c *cache) remove(taskID string) error {
	if err := os.Remove(c.path(taskID)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove code: %w", err)
	}
	return nil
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

// codeServer serves GET /code/<task id>/<Derive(key,"code")> to task pods.
// Anything else, including a wrong secret, is 404.
type codeServer struct {
	cache *cache
	key   func(taskID string) ([]byte, bool) // preview key of a task in the latest poll
}

func (s *codeServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(r.URL.Path, "/")
	if (r.Method != http.MethodGet && r.Method != http.MethodHead) || len(parts) != 4 || parts[0] != "" || parts[1] != "code" || !validID(parts[2]) {
		http.NotFound(w, r)
		return
	}
	id, secret := parts[2], parts[3]
	key, ok := s.key(id)
	if !ok || subtle.ConstantTimeCompare([]byte(runnerapi.Derive(key, "code")), []byte(secret)) != 1 {
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(s.cache.path(id))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/gzip")
	http.ServeContent(w, r, "", time.Time{}, f)
}
