package runner

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

// MaxPrepared caps an uploaded prepared archive.
const MaxPrepared = 2 << 30

// upload is the prepared archive a task's running prepare Job may send.
type upload struct {
	path    string            // where the archive goes once checked
	secrets map[string]string // prepare.secrets and repo tokens given to the Job, by name

	mu      sync.Mutex
	busy    bool
	problem string // why the last upload was refused, for the task's detail
}

// problemText is why the Job's upload was refused, "" when it was not.
func (u *upload) problemText() string {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.problem
}

func (u *upload) refuse(msg string) {
	u.mu.Lock()
	u.problem = msg
	u.mu.Unlock()
}

// secretFoundError names the prepare secret found in an upload.
type secretFoundError struct{ name string }

func (e secretFoundError) Error() string {
	return "prepare left the secret " + e.name + " in its result; read it from the environment instead of writing it to a file"
}

// receive stores the body as u's archive: written to path.part while it is
// checked in the same pass, renamed only when complete and clean.
func (s *codeServer) receive(w http.ResponseWriter, r *http.Request, u *upload) {
	u.mu.Lock()
	if u.busy {
		u.mu.Unlock()
		http.Error(w, "an upload is already running", http.StatusConflict)
		return
	}
	u.busy = true
	u.mu.Unlock()
	defer func() {
		u.mu.Lock()
		u.busy = false
		u.mu.Unlock()
	}()
	if err := s.cache.reserve(MaxPrepared); err != nil {
		u.refuse(err.Error())
		http.Error(w, err.Error(), http.StatusInsufficientStorage)
		return
	}
	defer s.cache.release(MaxPrepared)
	err := storePrepared(http.MaxBytesReader(w, r.Body, MaxPrepared), u.path, u.secrets)
	if err != nil {
		msg := "the prepared result was refused: " + err.Error()
		var found secretFoundError
		var tooBig *http.MaxBytesError
		switch {
		case errors.As(err, &found):
			msg = found.Error()
		case errors.As(err, &tooBig):
			msg = fmt.Sprintf("the prepared result is larger than %d GiB", MaxPrepared>>30)
		}
		u.refuse(msg)
		http.Error(w, msg, http.StatusUnprocessableEntity)
		return
	}
	u.refuse("")
	w.WriteHeader(http.StatusNoContent)
}

// storePrepared writes body to dst+".part", checks it in the same pass
// (checkPrepared) and renames it to dst. On any error nothing stays.
func storePrepared(body io.Reader, dst string, secrets map[string]string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return fmt.Errorf("prepared cache: %w", err)
	}
	part := dst + ".part"
	f, err := os.OpenFile(part, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("prepared cache: %w", err)
	}
	ok := false
	defer func() {
		if !ok {
			f.Close()
			os.Remove(part)
		}
	}()
	tee := io.TeeReader(body, f)
	if err := checkPrepared(tee, secrets); err != nil {
		return err
	}
	// Bytes after the gzip stream still reach the file; read them so the
	// archive is stored whole.
	if _, err := io.Copy(io.Discard, tee); err != nil {
		return fmt.Errorf("read upload: %w", err)
	}
	if err := f.Sync(); err != nil {
		return fmt.Errorf("prepared cache: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("prepared cache: %w", err)
	}
	if err := os.Rename(part, dst); err != nil {
		return fmt.Errorf("prepared cache: %w", err)
	}
	ok = true
	return nil
}

// checkPrepared reads a prepared archive's decompressed tar stream once:
// gzip tar, relative paths without "..", top folders code/ and home/ only,
// and no secret value (raw bytes, across read boundaries) in any header
// name, link name or file content. Compressed bytes are never searched: a
// secret is invisible there.
// ponytail: one level only; a file that is itself compressed (.gz inside
// the tar), a nested archive or another encoding such as base64 is not
// opened, as security.md says for logs.
func checkPrepared(r io.Reader, secrets map[string]string) error {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return fmt.Errorf("not a gzip archive: %w", err)
	}
	lim := &io.LimitedReader{R: gz, N: maxUnpacked + 1}
	m := newMatcher(secrets)
	tr := tar.NewReader(lim)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			if lim.N <= 0 {
				return errUnpackedTooBig
			}
			return fmt.Errorf("read archive: %w", err)
		}
		if err := checkPreparedName(h.Name); err != nil {
			return err
		}
		for _, s := range []string{h.Name, h.Linkname} {
			m.reset()
			if _, err := m.Write([]byte(s)); err != nil {
				return err
			}
		}
		m.reset()
		if _, err := io.Copy(m, tr); err != nil {
			if lim.N <= 0 {
				return errUnpackedTooBig
			}
			return err
		}
	}
	// Past the tar trailer, gzip verifies its checksum at EOF.
	if _, err := io.Copy(io.Discard, lim); err != nil {
		return fmt.Errorf("read archive: %w", err)
	}
	if lim.N <= 0 {
		return errUnpackedTooBig
	}
	return nil
}

func checkPreparedName(name string) error {
	n := strings.TrimPrefix(name, "./")
	clean := path.Clean(n)
	top, _, _ := strings.Cut(clean, "/")
	switch {
	case strings.HasPrefix(n, "/") || strings.Contains(n, "\\"):
		return fmt.Errorf("the archive holds the absolute path %q", name)
	case slices.Contains(strings.Split(n, "/"), ".."):
		return fmt.Errorf("the archive holds the path %q with ..", name)
	case top != "code" && top != "home":
		return fmt.Errorf("the archive holds %q outside code/ and home/", name)
	}
	return nil
}

// matcher finds any of a set of byte strings in a stream written in
// chunks: it keeps the last longest-1 bytes of each chunk, so a value split
// across two writes is still found.
type matcher struct {
	names  []string // sorted, for a stable answer
	values [][]byte
	keep   int
	tail   []byte
}

func newMatcher(secrets map[string]string) *matcher {
	m := &matcher{}
	for n := range secrets {
		m.names = append(m.names, n)
	}
	slices.Sort(m.names)
	for _, n := range m.names {
		v := []byte(secrets[n])
		m.values = append(m.values, v)
		m.keep = max(m.keep, len(v)-1)
	}
	return m
}

func (m *matcher) reset() { m.tail = m.tail[:0] }

func (m *matcher) Write(p []byte) (int, error) {
	if len(m.values) == 0 {
		return len(p), nil
	}
	buf := append(m.tail, p...)
	for i, v := range m.values {
		if len(v) > 0 && bytes.Contains(buf, v) {
			return 0, secretFoundError{m.names[i]}
		}
	}
	if len(buf) > m.keep {
		buf = buf[len(buf)-m.keep:]
	}
	m.tail = append(m.tail[:0], buf...)
	return len(p), nil
}
