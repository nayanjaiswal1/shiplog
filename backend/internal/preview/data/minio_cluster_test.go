//go:build cluster

package data

import (
	"bytes"
	"context"
	"crypto/rand"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"

	"github.com/nayanjaiswal1/shiplog/backend/internal/runnerapi"
)

// TestMinIOTaskLogins runs against the deploy/data MinIO:
// SHIPLOG_TEST_MINIO_URL (http(s)://host:port) with
// SHIPLOG_TEST_MINIO_ACCESS_KEY and SHIPLOG_TEST_MINIO_SECRET_KEY (root).
func TestMinIOTaskLogins(t *testing.T) {
	raw := os.Getenv("SHIPLOG_TEST_MINIO_URL")
	if raw == "" {
		t.Skip("SHIPLOG_TEST_MINIO_URL not set")
	}
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	s, err := NewMinIO(u.Host, os.Getenv("SHIPLOG_TEST_MINIO_ACCESS_KEY"), os.Getenv("SHIPLOG_TEST_MINIO_SECRET_KEY"), u.Scheme == "https")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := s.Check(ctx); err != nil {
		t.Fatalf("Check: %v", err)
	}
	instance := randInstance()
	id1, id2 := uuid.NewString(), uuid.NewString()
	t.Cleanup(func() {
		for _, id := range []string{id1, id2} {
			if err := s.DeleteTask(context.Background(), instance, id); err != nil {
				t.Errorf("cleanup: %v", err)
			}
		}
	})

	secret := func() string {
		key := make([]byte, 32)
		_, _ = rand.Read(key)
		return TaskSecretKey(runnerapi.Derive(key, "minio"))
	}
	s1, s2 := secret(), secret()
	v1, seeded, err := s.EnsureTask(ctx, instance, id1, s1)
	if err != nil || seeded {
		t.Fatalf("EnsureTask 1 = %v, %v", seeded, err)
	}
	// Not marked: a repeat (a retry after a failed pass) still seeds.
	if _, seeded, err = s.EnsureTask(ctx, instance, id1, s1); err != nil || seeded {
		t.Fatalf("EnsureTask 1 again = %v, %v", seeded, err)
	}
	if err := s.MarkSeeded(ctx, v1.Bucket); err != nil {
		t.Fatalf("MarkSeeded: %v", err)
	}
	if _, seeded, err = s.EnsureTask(ctx, instance, id1, s1); err != nil || !seeded {
		t.Fatalf("EnsureTask 1 after MarkSeeded = %v, %v", seeded, err)
	}
	v2, _, err := s.EnsureTask(ctx, instance, id2, s2)
	if err != nil {
		t.Fatalf("EnsureTask 2: %v", err)
	}
	if err := s.Put(ctx, v1.Bucket, "seed/a.txt", bytes.NewReader([]byte("a")), 1); err != nil {
		t.Fatalf("Put: %v", err)
	}

	tc, err := minio.New(v1.Endpoint, &minio.Options{Creds: credentials.NewStaticV4(v1.AccessKey, v1.SecretKey, ""), Secure: v1.Secure})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tc.PutObject(ctx, v1.Bucket, "own.txt", bytes.NewReader([]byte("x")), 1, minio.PutObjectOptions{}); err != nil {
		t.Fatalf("task login cannot write its bucket: %v", err)
	}
	if _, err := tc.StatObject(ctx, v1.Bucket, "seed/a.txt", minio.StatObjectOptions{}); err != nil {
		t.Fatalf("task login cannot read its seed: %v", err)
	}
	if _, err := tc.PutObject(ctx, v2.Bucket, "x.txt", bytes.NewReader([]byte("x")), 1, minio.PutObjectOptions{}); err == nil {
		t.Fatal("task 1 wrote into task 2's bucket")
	}
	extra := v1.Bucket + "-private"
	if err := tc.MakeBucket(ctx, extra, minio.MakeBucketOptions{}); err != nil {
		t.Fatalf("task login cannot make %s: %v", extra, err)
	}
	if _, err := tc.PutObject(ctx, extra, "x.txt", bytes.NewReader([]byte("x")), 1, minio.PutObjectOptions{}); err != nil {
		t.Fatalf("task login cannot write %s: %v", extra, err)
	}
	if err := tc.MakeBucket(ctx, v2.Bucket+"-private", minio.MakeBucketOptions{}); err == nil {
		t.Fatal("task 1 made a bucket under task 2's name")
	}
	// MinIO answers with the buckets the login may use, not with an error.
	seen, err := tc.ListBuckets(ctx)
	if err != nil {
		t.Fatalf("task login ListBuckets: %v", err)
	}
	for _, b := range seen {
		if !strings.HasPrefix(b.Name, v1.Bucket) {
			t.Fatalf("task 1 sees bucket %s", b.Name)
		}
	}

	tasks, keys, err := s.List(ctx, instance)
	if err != nil {
		t.Fatal(err)
	}
	wantTasks := []string{id1, id2}
	slices.Sort(wantTasks)
	wantKeys := []string{v1.AccessKey, v2.AccessKey}
	slices.Sort(wantKeys)
	if !slices.Equal(tasks, wantTasks) || !slices.Equal(keys, wantKeys) {
		t.Fatalf("List = %v %v, want %v %v", tasks, keys, wantTasks, wantKeys)
	}

	for range 2 {
		if err := s.DeleteTask(ctx, instance, id1); err != nil {
			t.Fatalf("DeleteTask: %v", err)
		}
	}
	if ok, err := s.mc.BucketExists(ctx, extra); err != nil || ok {
		t.Fatalf("%s after delete: exists %v, %v", extra, ok, err)
	}
	if err := s.DeleteTask(ctx, instance, id2); err != nil {
		t.Fatalf("DeleteTask 2: %v", err)
	}
	tasks, keys, err = s.List(ctx, instance)
	if err != nil || len(tasks) != 0 || len(keys) != 0 {
		t.Fatalf("List after delete = %v %v %v", tasks, keys, err)
	}
}
