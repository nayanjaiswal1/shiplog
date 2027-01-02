package config

import (
	"net"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Types shared by the parser, the runner and the API (milestone 1b
// contract: openspec/changes/m1b/contracts.md). Change them there first.

// Config is a parsed preview.yml.
type Config struct {
	Version  int
	Image    string    // "" = the runner's default toolchain image
	Prepare  *Prepare  // nil = nothing to install
	Services []Service // sorted by Name
	Data     Data
	Types    Types // milestone 3
}

// Types are the task types the config allows beyond full stack.
type Types struct {
	// UI are clean repo paths a UI-only task may change; nil = UI-only
	// tasks are not possible. A service whose dir is inside one of them is
	// a UI service; every other service is backend (plan.Split).
	UI []string
}

// Service is one long-running process.
type Service struct {
	Name, Dir, Run string
	Port           int
	Public         bool
	Ready          string            // "" = TCP check
	ReadyTimeout   time.Duration     // default 120s
	MemoryMiB      int               // default 1024
	Env            map[string]string // raw, may hold ${...}
}

// Prepare installs the project's packages once per project image; the
// result is kept and unpacked into every pod of later tasks.
type Prepare struct {
	Run     []string // shell commands, run in order from the repo root
	Watch   []string // clean repo paths (files or folders) whose content keys the image
	Secrets []string // project secret names given to prepare only, sorted
	// PrivateRepos are other repos ("owner/name", as spelled in the file)
	// prepare may read: shiplog's GitHub App mints a read-only token for
	// each, so no token is stored. Sorted.
	PrivateRepos []string
}

// Data are the task's own data services.
type Data struct {
	Postgres *Postgres
	Redis    *Redis
	MinIO    *MinIO
}

// Postgres asks for a database on the shared server, copied from a
// template made once per project, ref and watched content.
type Postgres struct {
	Version    int      // major; must equal the shared server's
	Extensions []string // sorted, unique, from the allowed list
	Migrate    string   // command run against the template; "" = none
	SeedRun    string   // seed as a command; "" = none
	SeedFiles  []string // seed as .sql files in the repo, run in order; nil = none
	// Watch are clean repo paths whose content keys the template. Empty:
	// the commit keys it, so every commit gets its own template.
	Watch []string
}

// Redis asks for a Redis container in the task (64 MB, nothing saved).
type Redis struct {
	Version int // 6 or 7
}

// MinIO asks for a bucket on the shared server.
type MinIO struct {
	Seed string // clean repo folder copied into the bucket; "" = none
}

// Values fill the ${...} references of a task. A nil data value means the
// config does not ask for that service.
type Values struct {
	PreviewURL, PreviewHost string
	Key                     []byte // task preview key, for ${random.*}
	Postgres                *PostgresValues
	Redis                   *RedisValues
	MinIO                   *MinIOValues
	// Secrets holds the project secrets the config names, by name.
	Secrets map[string]string
	// ServiceURLs replace ${services.<name>.url} by service name: a UI-only
	// task reaches the shared backend's services through the runner
	// (milestone 3). Nil = every service is in the task's own namespace.
	ServiceURLs map[string]string
}

// PostgresValues are ${postgres.*}.
type PostgresValues struct {
	Host     string
	Port     int
	User     string
	Password string
	Database string
}

// URL is ${postgres.url}.
func (p PostgresValues) URL() string {
	u := url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(p.User, p.Password),
		Host:     net.JoinHostPort(p.Host, strconv.Itoa(p.Port)),
		Path:     "/" + p.Database,
		RawQuery: "sslmode=disable",
	}
	return u.String()
}

// RedisValues are ${redis.*}.
type RedisValues struct {
	Host string
	Port int
}

// URL is ${redis.url}.
func (r RedisValues) URL() string {
	return "redis://" + net.JoinHostPort(r.Host, strconv.Itoa(r.Port)) + "/0"
}

// MinIOValues are ${minio.*}. Endpoint is host:port, as S3 clients take it.
type MinIOValues struct {
	Endpoint  string
	Secure    bool
	Bucket    string
	AccessKey string
	SecretKey string
}

// URL is ${minio.url}.
func (m MinIOValues) URL() string {
	if m.Secure {
		return "https://" + m.Endpoint
	}
	return "http://" + m.Endpoint
}

// SecretNames lists every project secret the config names: prepare.secrets
// and each ${secrets.NAME} in a service's env. Sorted, unique, never nil.
// The API gives a runner only these.
func (c *Config) SecretNames() []string {
	set := map[string]bool{}
	if c.Prepare != nil {
		for _, n := range c.Prepare.Secrets {
			set[n] = true
		}
	}
	for _, s := range c.Services {
		for _, raw := range s.Env {
			// Only an unterminated "${" fails, and Parse refuses those files.
			_, _ = expand(raw, func(ref string) (string, error) {
				if n, ok := strings.CutPrefix(ref, "secrets."); ok {
					set[n] = true
				}
				return "", nil
			})
		}
	}
	out := make([]string, 0, len(set))
	for n := range set {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// Refs lists the ${...} references in the service's env, sorted and
// unique, never nil.
func (s Service) Refs() []string {
	set := map[string]bool{}
	for _, raw := range s.Env {
		// Only an unterminated "${" fails, and Parse refuses those files.
		_, _ = expand(raw, func(ref string) (string, error) {
			set[ref] = true
			return "", nil
		})
	}
	out := make([]string, 0, len(set))
	for r := range set {
		out = append(out, r)
	}
	sort.Strings(out)
	return out
}
