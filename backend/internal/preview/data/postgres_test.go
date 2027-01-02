package data

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/nayanjaiswal1/kit/db/dbtest"

	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/config"
)

func TestParseComment(t *testing.T) {
	for _, c := range []struct {
		in    string
		ready bool
		at    int64
	}{
		{"shiplog-template ready 1700000000", true, 1700000000},
		{"shiplog-template building 1700000001", false, 1700000001},
		{"shiplog-template ready", false, 0},
		{"something else 12", false, 0},
		{"shiplog-template ready 99999999999999999999", false, 0},
	} {
		ready, at := parseComment(c.in)
		want := time.Time{}
		if c.at != 0 {
			want = time.Unix(c.at, 0)
		}
		if ready != c.ready || !at.Equal(want) {
			t.Errorf("parseComment(%q) = %v %v, want %v %v", c.in, ready, at, c.ready, want)
		}
	}
}

func TestValidNames(t *testing.T) {
	if _, err := taskName("abc", "not-a-task"); err == nil {
		t.Error("bad task id accepted")
	}
	if _, err := taskName(`a"b`, uuid.NewString()); err == nil {
		t.Error("bad instance accepted")
	}
	if err := validTemplate(`sl_abc_t_0123456789abcdef0123"`); err == nil {
		t.Error("bad template accepted")
	}
	if err := validTemplate(TemplateName("abc", randHex(32))); err != nil {
		t.Errorf("good template refused: %v", err)
	}
}

func randHex(n int) string {
	b := make([]byte, n/2)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// randInstance is 8 characters of [a-z0-9], like a real runner instance.
func randInstance() string {
	const chars = "abcdefghijklmnopqrstuvwxyz0123456789"
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	for i := range b {
		b[i] = chars[int(b[i])%len(chars)]
	}
	return string(b)
}

// testPG connects to TEST_DATABASE_URL's server as a superuser and drops
// everything of a random instance at the end.
func testPG(t *testing.T) (*PG, string) {
	t.Helper()
	url := os.Getenv(dbtest.EnvURL)
	if url == "" {
		t.Skip(dbtest.EnvURL + " not set")
	}
	if err := dbtest.CheckURL(dbtest.EnvURL, url); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	pg, err := NewPostgres(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pg.Close)
	var super bool
	if err := pg.pool.QueryRow(ctx, `SELECT rolsuper FROM pg_roles WHERE rolname = current_user`).Scan(&super); err != nil {
		t.Fatal(err)
	}
	if !super {
		t.Skip("the " + dbtest.EnvURL + " login is not a superuser; the data tests create databases and roles")
	}
	instance := randInstance()
	t.Cleanup(func() {
		ctx := context.Background()
		tasks, tpls, err := pg.List(ctx, instance)
		if err != nil {
			t.Errorf("cleanup list: %v", err)
			return
		}
		for _, id := range tasks {
			if err := pg.DeleteTask(ctx, instance, id); err != nil {
				t.Errorf("cleanup: %v", err)
			}
		}
		for _, tpl := range tpls {
			if err := pg.DropTemplate(ctx, tpl.Name); err != nil {
				t.Errorf("cleanup: %v", err)
			}
		}
	})
	return pg, instance
}

func connectAs(t *testing.T, v config.PostgresValues, database string) (*pgx.Conn, error) {
	t.Helper()
	v.Database = database
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, err := pgx.Connect(ctx, v.URL())
	if err == nil {
		t.Cleanup(func() { c.Close(context.Background()) })
	}
	return c, err
}

func mustExec(t *testing.T, c *pgx.Conn, sql string) {
	t.Helper()
	if _, err := c.Exec(context.Background(), sql); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

func TestPostgresTaskLifecycle(t *testing.T) {
	pg, instance := testPG(t)
	ctx := context.Background()

	major, err := pg.Check(ctx)
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	if major < 13 {
		t.Fatalf("major = %d", major)
	}
	exts, err := pg.Extensions(ctx)
	if err != nil || !slices.Contains(exts, "pgcrypto") || !slices.IsSorted(exts) {
		t.Fatalf("Extensions = %v, %v", exts, err)
	}

	tpl := TemplateName(instance, randHex(64))
	var tv config.PostgresValues
	for range 2 { // a second Begin replaces the half-made first one
		if tv, err = pg.BeginTemplate(ctx, tpl, []string{"pgcrypto"}); err != nil {
			t.Fatalf("BeginTemplate: %v", err)
		}
	}
	if ready, err := pg.TemplateReady(ctx, tpl); err != nil || ready {
		t.Fatalf("TemplateReady while building = %v, %v", ready, err)
	}
	tc, err := connectAs(t, tv, tpl)
	if err != nil {
		t.Fatalf("template login: %v", err)
	}
	mustExec(t, tc, `CREATE TABLE items (id int PRIMARY KEY, secret text DEFAULT encode(gen_random_bytes(4), 'hex'))`)
	mustExec(t, tc, `INSERT INTO items (id) VALUES (1)`)
	// Migrations may make a role and grant to it; copies keep the grant.
	role := "slt_" + randHex(16)
	t.Cleanup(func() { _, _ = pg.pool.Exec(context.Background(), "DROP ROLE IF EXISTS "+role) })
	mustExec(t, tc, "CREATE ROLE "+role+" NOLOGIN")
	mustExec(t, tc, "GRANT SELECT ON items TO "+role)
	for range 2 {
		if err := pg.FinishTemplate(ctx, tpl); err != nil {
			t.Fatalf("FinishTemplate: %v", err)
		}
	}
	if ready, err := pg.TemplateReady(ctx, tpl); err != nil || !ready {
		t.Fatalf("TemplateReady = %v, %v", ready, err)
	}
	if _, err := connectAs(t, tv, tpl); err == nil {
		t.Fatal("template login still connects after FinishTemplate")
	}

	id1, id2, id3 := uuid.NewString(), uuid.NewString(), uuid.NewString()
	if _, err := pg.EnsureTask(ctx, instance, id3, TemplateName(instance, randHex(64)), "pw"); err == nil {
		t.Fatal("EnsureTask with a missing template succeeded")
	}
	var v1, v2 config.PostgresValues
	for range 2 {
		if v1, err = pg.EnsureTask(ctx, instance, id1, tpl, "pw-one"); err != nil {
			t.Fatalf("EnsureTask 1: %v", err)
		}
	}
	if v2, err = pg.EnsureTask(ctx, instance, id2, tpl, "pw-two"); err != nil {
		t.Fatalf("EnsureTask 2: %v", err)
	}
	// An existing database needs no template.
	if v2, err = pg.EnsureTask(ctx, instance, id2, "", "pw-two"); err != nil {
		t.Fatalf("EnsureTask 2 again without template: %v", err)
	}

	var owner string
	if err := pg.pool.QueryRow(ctx, `SELECT pg_get_userbyid(datdba) FROM pg_database WHERE datname = $1`, tpl).Scan(&owner); err != nil {
		t.Fatal(err)
	}
	if owner != pg.conn.User {
		t.Fatalf("template database owner = %q after REASSIGN OWNED, want the administrator %q", owner, pg.conn.User)
	}

	c1, err := connectAs(t, v1, v1.Database)
	if err != nil {
		t.Fatalf("task login: %v", err)
	}
	var tblOwner string
	if err := c1.QueryRow(ctx, `SELECT tableowner FROM pg_tables WHERE tablename = 'items'`).Scan(&tblOwner); err != nil {
		t.Fatal(err)
	}
	if tblOwner != v1.User {
		t.Fatalf("copied table owner = %q, want %q", tblOwner, v1.User)
	}
	var granted, createRole bool
	if err := c1.QueryRow(ctx, `SELECT has_table_privilege($1, 'items', 'SELECT'), (SELECT bool_or(rolcreaterole) FROM pg_roles WHERE rolname IN ($2, $3))`,
		role, v1.User, tpl).Scan(&granted, &createRole); err != nil {
		t.Fatal(err)
	}
	if !granted || createRole {
		t.Fatalf("grant in the copy = %v, task or finished template login may create roles = %v", granted, createRole)
	}
	mustExec(t, c1, `ALTER TABLE items ADD COLUMN note text`)
	mustExec(t, c1, `INSERT INTO items (id, note) VALUES (2, 'x')`)
	mustExec(t, c1, `CREATE TABLE mine (id int)`)

	if _, err := connectAs(t, v1, v2.Database); err == nil {
		t.Fatal("task 1 connected to task 2's database")
	}
	// Right after create, before EnsureTask goes on, a new copy is closed
	// to every other login (a session let in then would stay).
	n3, err := taskName(instance, id3)
	if err != nil {
		t.Fatal(err)
	}
	if err := pg.createClosed(ctx, n3, tpl); err != nil {
		t.Fatalf("createClosed: %v", err)
	}
	if _, err := connectAs(t, v1, n3); err == nil {
		t.Fatal("task 1 connected to a database just created")
	}
	var allow, publicConnect bool
	if err := pg.pool.QueryRow(ctx, `SELECT datallowconn, has_database_privilege('public', oid, 'CONNECT') FROM pg_database WHERE datname = $1`, n3).Scan(&allow, &publicConnect); err != nil {
		t.Fatal(err)
	}
	if allow || publicConnect {
		t.Fatalf("new database: allow_connections %v, PUBLIC connect %v", allow, publicConnect)
	}
	if v3, err := pg.EnsureTask(ctx, instance, id3, tpl, "pw-three"); err != nil {
		t.Fatalf("EnsureTask 3 after a closed create: %v", err)
	} else if _, err := connectAs(t, v3, n3); err != nil {
		t.Fatalf("task 3 login after EnsureTask: %v", err)
	}
	if _, err := connectAs(t, v1, n3); err == nil {
		t.Fatal("task 1 connected to task 3's database")
	}
	if err := pg.DeleteTask(ctx, instance, id3); err != nil {
		t.Fatalf("DeleteTask 3: %v", err)
	}
	// No copy lets PUBLIC create in its public schema (PG < 15 default).
	var publicCreate bool
	if err := c1.QueryRow(ctx, `SELECT has_schema_privilege('public', 'public', 'CREATE')`).Scan(&publicCreate); err != nil {
		t.Fatal(err)
	}
	if publicCreate {
		t.Fatal("PUBLIC may create in the copy's public schema")
	}
	if _, err := connectAs(t, v1, "postgres"); err == nil {
		t.Fatal("task login connected to the postgres database")
	}
	if _, err := connectAs(t, v1, tpl); err == nil {
		t.Fatal("task login connected to the template")
	}

	if ok, err := pg.HasTask(ctx, instance, id1); err != nil || !ok {
		t.Fatalf("HasTask = %v, %v", ok, err)
	}
	tasks, tpls, err := pg.List(ctx, instance)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{id1, id2}
	slices.Sort(want)
	if !slices.Equal(tasks, want) {
		t.Fatalf("List tasks = %v, want %v", tasks, want)
	}
	if len(tpls) != 1 || tpls[0].Name != tpl || !tpls[0].Ready || time.Since(tpls[0].LastUsed) > time.Minute {
		t.Fatalf("List templates = %+v", tpls)
	}

	for range 2 {
		if err := pg.DeleteTask(ctx, instance, id1); err != nil {
			t.Fatalf("DeleteTask: %v", err)
		}
		if err := pg.DropTemplate(ctx, tpl); err != nil {
			t.Fatalf("DropTemplate: %v", err)
		}
	}
	if ok, err := pg.HasTask(ctx, instance, id1); err != nil || ok {
		t.Fatalf("HasTask after delete = %v, %v", ok, err)
	}
	// Task 2 outlives its template.
	if _, err := connectAs(t, v2, v2.Database); err != nil {
		t.Fatalf("task 2 after template drop: %v", err)
	}
	if err := pg.DeleteTask(ctx, instance, id2); err != nil {
		t.Fatalf("DeleteTask 2: %v", err)
	}
	tasks, tpls, err = pg.List(ctx, instance)
	if err != nil || len(tasks) != 0 || len(tpls) != 0 {
		t.Fatalf("List after delete = %v %v %v", tasks, tpls, err)
	}
}
