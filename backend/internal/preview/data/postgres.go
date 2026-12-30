package data

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/config"
)

var _ Postgres = (*PG)(nil)

// taskConnLimit is CONNECTION LIMIT of a task login.
const taskConnLimit = 40

const (
	commentPrefix   = "shiplog-template "
	commentBuilding = commentPrefix + "building"
	commentReady    = commentPrefix + "ready"
)

var (
	instanceRe = regexp.MustCompile(`^[a-z0-9]{1,16}$`)
	taskHexRe  = regexp.MustCompile(`^[0-9a-f]{32}$`)
	templateRe = regexp.MustCompile(`^sl_[a-z0-9]{1,16}_t_[0-9a-f]{20}$`)
	commentRe  = regexp.MustCompile(`^shiplog-template (building|ready) ([0-9]+)$`)
)

// PG is the Postgres implementation: a pool to the server's "postgres"
// database as a superuser.
type PG struct {
	pool *pgxpool.Pool
	conn *pgx.ConnConfig // admin login; copied to reach other databases
	host string
	port int
}

// NewPostgres connects to the "postgres" database of the server adminURL
// names (whatever database the URL itself names).
func NewPostgres(ctx context.Context, adminURL string) (*PG, error) {
	cfg, err := pgxpool.ParseConfig(adminURL)
	if err != nil {
		return nil, fmt.Errorf("postgres admin url: %w", err)
	}
	cfg.ConnConfig.Database = "postgres"
	cfg.MaxConns = 4
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("postgres admin pool: %w", err)
	}
	return &PG{pool: pool, conn: cfg.ConnConfig, host: cfg.ConnConfig.Host, port: int(cfg.ConnConfig.Port)}, nil
}

// Close closes the admin pool.
func (p *PG) Close() { p.pool.Close() }

func ident(name string) string { return pgx.Identifier{name}.Sanitize() }

func validInstance(instance string) error {
	if !instanceRe.MatchString(instance) {
		return fmt.Errorf("invalid runner instance %q", instance)
	}
	return nil
}

// taskName validates instance and task id and returns TaskDatabase.
func taskName(instance, taskID string) (string, error) {
	if err := validInstance(instance); err != nil {
		return "", err
	}
	if !taskHexRe.MatchString(taskHex(taskID)) {
		return "", fmt.Errorf("invalid task id %q", taskID)
	}
	return TaskDatabase(instance, taskID), nil
}

func validTemplate(name string) error {
	if !templateRe.MatchString(name) {
		return fmt.Errorf("invalid template name %q", name)
	}
	return nil
}

// Check implements Postgres.
func (p *PG) Check(ctx context.Context) (int, error) {
	var super bool
	if err := p.pool.QueryRow(ctx, `SELECT rolsuper FROM pg_roles WHERE rolname = current_user`).Scan(&super); err != nil {
		return 0, fmt.Errorf("postgres check login: %w", err)
	}
	if !super {
		return 0, errors.New("postgres check: the admin login is not a superuser")
	}
	if _, err := p.pool.Exec(ctx, `REVOKE CONNECT ON DATABASE postgres, template1 FROM PUBLIC`); err != nil {
		return 0, fmt.Errorf("postgres check revoke connect: %w", err)
	}
	var major int
	if err := p.pool.QueryRow(ctx, `SELECT current_setting('server_version_num')::int / 10000`).Scan(&major); err != nil {
		return 0, fmt.Errorf("postgres check version: %w", err)
	}
	return major, nil
}

// comment reads a database's comment; ok is false when the database does
// not exist.
func (p *PG) comment(ctx context.Context, name string) (comment string, ok bool, err error) {
	var c *string
	err = p.pool.QueryRow(ctx, `SELECT shobj_description(oid, 'pg_database') FROM pg_database WHERE datname = $1`, name).Scan(&c)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("postgres read comment of %s: %w", name, err)
	}
	if c != nil {
		comment = *c
	}
	return comment, true, nil
}

// setComment marks a template with state and the current time.
func (p *PG) setComment(ctx context.Context, name, state string) error {
	text := state + " " + strconv.FormatInt(time.Now().Unix(), 10)
	if err := p.execFormatted(ctx, `SELECT format('COMMENT ON DATABASE %s IS %L', $1::text, $2::text)`, ident(name), text); err != nil {
		return fmt.Errorf("postgres comment on %s: %w", name, err)
	}
	return nil
}

// execFormatted builds a statement server-side (literals quoted by
// format('%L')) and runs it: utility statements take no parameters.
func (p *PG) execFormatted(ctx context.Context, format string, args ...any) error {
	var stmt string
	if err := p.pool.QueryRow(ctx, format, args...).Scan(&stmt); err != nil {
		return fmt.Errorf("format statement: %w", err)
	}
	if _, err := p.pool.Exec(ctx, stmt); err != nil {
		return err
	}
	return nil
}

// TemplateReady implements Postgres.
func (p *PG) TemplateReady(ctx context.Context, name string) (bool, error) {
	if err := validTemplate(name); err != nil {
		return false, err
	}
	c, ok, err := p.comment(ctx, name)
	if err != nil || !ok {
		return false, err
	}
	return strings.HasPrefix(c, commentReady), nil
}

// BeginTemplate implements Postgres.
func (p *PG) BeginTemplate(ctx context.Context, name string, extensions []string) (config.PostgresValues, error) {
	if err := validTemplate(name); err != nil {
		return config.PostgresValues{}, err
	}
	if err := p.drop(ctx, name); err != nil {
		return config.PostgresValues{}, err
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return config.PostgresValues{}, fmt.Errorf("template password: %w", err)
	}
	password := hex.EncodeToString(buf)
	id := ident(name)
	// CREATEROLE until FinishTemplate: migrations may make the roles they grant
	// to. The server is the task's own container, so they reach no other task.
	if err := p.execFormatted(ctx, `SELECT format('CREATE ROLE %s LOGIN CREATEROLE PASSWORD %L', $1::text, $2::text)`, id, password); err != nil {
		return config.PostgresValues{}, fmt.Errorf("create template role %s: %w", name, err)
	}
	if err := p.createClosed(ctx, name, ""); err != nil {
		return config.PostgresValues{}, err
	}
	if err := p.setComment(ctx, name, commentBuilding); err != nil {
		return config.PostgresValues{}, err
	}
	for _, stmt := range []string{
		"GRANT CONNECT, TEMPORARY ON DATABASE " + id + " TO " + id,
		"ALTER DATABASE " + id + " ALLOW_CONNECTIONS true",
	} {
		if _, err := p.pool.Exec(ctx, stmt); err != nil {
			return config.PostgresValues{}, fmt.Errorf("open template %s: %w", name, err)
		}
	}
	stmts := make([]string, 0, len(extensions)+2)
	for _, ext := range extensions {
		stmts = append(stmts, "CREATE EXTENSION IF NOT EXISTS "+ident(ext))
	}
	// Before Postgres 15, PUBLIC may create in public; no copy carries that.
	stmts = append(stmts, "REVOKE ALL ON SCHEMA public FROM PUBLIC", "ALTER SCHEMA public OWNER TO "+id)
	if err := p.execIn(ctx, name, stmts...); err != nil {
		return config.PostgresValues{}, fmt.Errorf("prepare template %s: %w", name, err)
	}
	return config.PostgresValues{Host: p.host, Port: p.port, User: name, Password: password, Database: name}, nil
}

// createClosed creates database name (from template, when given) that
// accepts no connection, then takes CONNECT from PUBLIC. A new database
// starts with the default ACL (PUBLIC may connect) and REVOKE does not end
// sessions already open, so it opens (ALLOW_CONNECTIONS true) only after.
func (p *PG) createClosed(ctx context.Context, name, template string) error {
	stmt := "CREATE DATABASE " + ident(name) + " ALLOW_CONNECTIONS false"
	if template != "" {
		stmt = "CREATE DATABASE " + ident(name) + " TEMPLATE " + ident(template) + " ALLOW_CONNECTIONS false"
	}
	if _, err := p.pool.Exec(ctx, stmt); err != nil {
		return fmt.Errorf("create database %s: %w", name, err)
	}
	if _, err := p.pool.Exec(ctx, "REVOKE CONNECT ON DATABASE "+ident(name)+" FROM PUBLIC"); err != nil {
		return fmt.Errorf("revoke connect on %s: %w", name, err)
	}
	return nil
}

// execIn runs statements as the administrator connected to database db.
func (p *PG) execIn(ctx context.Context, db string, stmts ...string) error {
	cfg := p.conn.Copy()
	cfg.Database = db
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return fmt.Errorf("connect to %s: %w", db, err)
	}
	defer conn.Close(context.WithoutCancel(ctx))
	for _, s := range stmts {
		if _, err := conn.Exec(ctx, s); err != nil {
			return fmt.Errorf("in %s: %w", db, err)
		}
	}
	return nil
}

// FinishTemplate implements Postgres.
func (p *PG) FinishTemplate(ctx context.Context, name string) error {
	if err := validTemplate(name); err != nil {
		return err
	}
	id := ident(name)
	if _, err := p.pool.Exec(ctx, "ALTER ROLE "+id+" NOLOGIN NOCREATEROLE PASSWORD NULL"); err != nil {
		return fmt.Errorf("lock template role %s: %w", name, err)
	}
	if _, err := p.pool.Exec(ctx, `SELECT pg_terminate_backend(pid) FROM pg_stat_activity
		WHERE (usename = $1 OR datname = $1) AND pid <> pg_backend_pid()`, name); err != nil {
		return fmt.Errorf("end connections to template %s: %w", name, err)
	}
	if _, err := p.pool.Exec(ctx, "ALTER DATABASE "+id+" ALLOW_CONNECTIONS false"); err != nil {
		return fmt.Errorf("close template %s: %w", name, err)
	}
	return p.setComment(ctx, name, commentReady)
}

// EnsureTask implements Postgres.
func (p *PG) EnsureTask(ctx context.Context, instance, taskID, template, password string) (config.PostgresValues, error) {
	n, err := taskName(instance, taskID)
	if err != nil {
		return config.PostgresValues{}, err
	}
	if template != "" {
		if err := validTemplate(template); err != nil {
			return config.PostgresValues{}, err
		}
	}
	if password == "" {
		return config.PostgresValues{}, errors.New("task database password is empty")
	}
	id := ident(n)

	// The template is checked before anything is made, so a task whose
	// template is gone leaves no login behind.
	var owner string
	err = p.pool.QueryRow(ctx, `SELECT pg_get_userbyid(datdba) FROM pg_database WHERE datname = $1`, n).Scan(&owner)
	dbExists := err == nil
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return config.PostgresValues{}, fmt.Errorf("find task database %s: %w", n, err)
	}
	if !dbExists {
		if template == "" {
			return config.PostgresValues{}, fmt.Errorf("task database %s does not exist and no template was given", n)
		}
		ready, err := p.TemplateReady(ctx, template)
		if err != nil {
			return config.PostgresValues{}, err
		}
		if !ready {
			return config.PostgresValues{}, fmt.Errorf("template %s is missing or not finished", template)
		}
	}

	var roleExists bool
	if err := p.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = $1)`, n).Scan(&roleExists); err != nil {
		return config.PostgresValues{}, fmt.Errorf("find task role %s: %w", n, err)
	}
	if !roleExists {
		if _, err := p.pool.Exec(ctx, "CREATE ROLE "+id); err != nil {
			return config.PostgresValues{}, fmt.Errorf("create task role %s: %w", n, err)
		}
	}
	if err := p.execFormatted(ctx, `SELECT format('ALTER ROLE %s LOGIN PASSWORD %L CONNECTION LIMIT %s', $1::text, $2::text, $3::int)`, id, password, taskConnLimit); err != nil {
		return config.PostgresValues{}, fmt.Errorf("set task role %s: %w", n, err)
	}
	if !dbExists {
		if err := p.createClosed(ctx, n, template); err != nil {
			return config.PostgresValues{}, fmt.Errorf("copy template %s: %w", template, err)
		}
	}
	// Repeated on an existing database: a pass that ended between create
	// and here left it closed.
	for _, stmt := range []string{
		"REVOKE CONNECT ON DATABASE " + id + " FROM PUBLIC",
		"ALTER DATABASE " + id + " ALLOW_CONNECTIONS true",
	} {
		if _, err := p.pool.Exec(ctx, stmt); err != nil {
			return config.PostgresValues{}, fmt.Errorf("open task database %s: %w", n, err)
		}
	}
	if owner != n {
		if err := p.handOver(ctx, n, template); err != nil {
			return config.PostgresValues{}, err
		}
	}
	if template != "" {
		if ready, err := p.TemplateReady(ctx, template); err != nil {
			return config.PostgresValues{}, err
		} else if ready {
			if err := p.setComment(ctx, template, commentReady); err != nil {
				return config.PostgresValues{}, err
			}
		}
	}
	return config.PostgresValues{Host: p.host, Port: p.port, User: n, Password: password, Database: n}, nil
}

// handOver gives the copied objects and then the database to the task
// login. The template database belongs to the administrator, so REASSIGN
// OWNED (which also moves databases the old login owns) leaves it alone
// (design §9.1). DROP OWNED then removes what grants and default privileges
// still name the template login in the copy, so the login can be dropped
// later.
func (p *PG) handOver(ctx context.Context, n, template string) error {
	var tplRole bool
	if template != "" {
		if err := p.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = $1)`, template).Scan(&tplRole); err != nil {
			return fmt.Errorf("find template role %s: %w", template, err)
		}
	}
	// Without the template login, nothing in the copy can still be owned
	// by it: DROP ROLE refuses while a database holds its objects.
	if tplRole {
		t := ident(template)
		if err := p.execIn(ctx, n, "REASSIGN OWNED BY "+t+" TO "+ident(n), "DROP OWNED BY "+t); err != nil {
			return fmt.Errorf("hand %s over: %w", n, err)
		}
	}
	if _, err := p.pool.Exec(ctx, "ALTER DATABASE "+ident(n)+" OWNER TO "+ident(n)); err != nil {
		return fmt.Errorf("own database %s: %w", n, err)
	}
	return nil
}

// HasTask implements Postgres.
func (p *PG) HasTask(ctx context.Context, instance, taskID string) (bool, error) {
	n, err := taskName(instance, taskID)
	if err != nil {
		return false, err
	}
	_, ok, err := p.comment(ctx, n)
	return ok, err
}

// DeleteTask implements Postgres.
func (p *PG) DeleteTask(ctx context.Context, instance, taskID string) error {
	n, err := taskName(instance, taskID)
	if err != nil {
		return err
	}
	return p.drop(ctx, n)
}

// DropTemplate implements Postgres.
func (p *PG) DropTemplate(ctx context.Context, name string) error {
	if err := validTemplate(name); err != nil {
		return err
	}
	return p.drop(ctx, name)
}

// drop removes a database and the login of the same name.
func (p *PG) drop(ctx context.Context, name string) error {
	if _, err := p.pool.Exec(ctx, "DROP DATABASE IF EXISTS "+ident(name)+" WITH (FORCE)"); err != nil {
		return fmt.Errorf("drop database %s: %w", name, err)
	}
	if _, err := p.pool.Exec(ctx, "DROP ROLE IF EXISTS "+ident(name)); err != nil {
		return fmt.Errorf("drop role %s: %w", name, err)
	}
	return nil
}

// List implements Postgres.
func (p *PG) List(ctx context.Context, instance string) ([]string, []Template, error) {
	if err := validInstance(instance); err != nil {
		return nil, nil, err
	}
	taskPat := `^sl_` + instance + `_[0-9a-f]{32}$`
	tplPat := `^sl_` + instance + `_t_[0-9a-f]{20}$`
	rows, err := p.pool.Query(ctx, `
		SELECT datname, shobj_description(oid, 'pg_database') FROM pg_database WHERE datname ~ $1 OR datname ~ $2
		UNION ALL
		SELECT rolname, NULL FROM pg_roles WHERE rolname ~ $1 OR rolname ~ $2`, taskPat, tplPat)
	if err != nil {
		return nil, nil, fmt.Errorf("list task databases: %w", err)
	}
	type row struct {
		name    string
		comment *string
	}
	found, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (row, error) {
		var x row
		err := r.Scan(&x.name, &x.comment)
		return x, err
	})
	if err != nil {
		return nil, nil, fmt.Errorf("list task databases: %w", err)
	}
	prefix := "sl_" + instance + "_"
	tasks := map[string]bool{}
	templates := []Template{}
	tplIndex := map[string]int{}
	for _, f := range found {
		if !strings.HasPrefix(f.name[len(prefix):], "t_") {
			tasks[TaskIDFromHex(f.name[len(prefix):])] = true
			continue
		}
		i, seen := tplIndex[f.name]
		if !seen {
			i = len(templates)
			tplIndex[f.name] = i
			templates = append(templates, Template{Name: f.name})
		}
		if f.comment != nil {
			templates[i].Ready, templates[i].LastUsed = parseComment(*f.comment)
		}
	}
	taskIDs := slices.Sorted(maps.Keys(tasks))
	if taskIDs == nil {
		taskIDs = []string{}
	}
	slices.SortFunc(templates, func(a, b Template) int { return strings.Compare(a.Name, b.Name) })
	return taskIDs, templates, nil
}

// Extensions implements Postgres.
func (p *PG) Extensions(ctx context.Context) ([]string, error) {
	rows, err := p.pool.Query(ctx, `SELECT name FROM pg_available_extensions ORDER BY name COLLATE "C"`)
	if err != nil {
		return nil, fmt.Errorf("list available extensions: %w", err)
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("list available extensions: %w", err)
	}
	if names == nil {
		names = []string{}
	}
	return names, nil
}

// parseComment reads "shiplog-template building|ready <unix seconds>";
// anything else is an unfinished template with no time.
func parseComment(c string) (ready bool, at time.Time) {
	m := commentRe.FindStringSubmatch(c)
	if m == nil {
		return false, time.Time{}
	}
	sec, err := strconv.ParseInt(m[2], 10, 64)
	if err != nil {
		return false, time.Time{}
	}
	return m[1] == "ready", time.Unix(sec, 0)
}
