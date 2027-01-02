package data

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"

	"github.com/minio/madmin-go/v3"
	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
	"github.com/minio/minio-go/v7/pkg/tags"

	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/config"
)

var _ MinIO = (*S3)(nil)

// seededTag is the bucket tag MarkSeeded sets.
const seededTag = "shiplog-seeded"

// taskSecretLen is the length of TaskSecretKey, the most MinIO accepts.
const taskSecretLen = 40

var taskBucketRe = regexp.MustCompile(`^sl-[a-z0-9]{1,16}-[0-9a-f]{32}$`)

// S3 is the MinIO implementation, as the server's root login.
type S3 struct {
	mc       *minio.Client
	adm      *madmin.AdminClient
	endpoint string
	secure   bool
}

// NewMinIO makes clients for the MinIO server at endpoint (host:port).
func NewMinIO(endpoint, accessKey, secretKey string, secure bool) (*S3, error) {
	if endpoint == "" || strings.Contains(endpoint, "/") {
		return nil, fmt.Errorf("minio endpoint %q: want host:port", endpoint)
	}
	if accessKey == "" || secretKey == "" {
		return nil, errors.New("minio admin access key and secret key are required")
	}
	mc, err := minio.New(endpoint, &minio.Options{Creds: credentials.NewStaticV4(accessKey, secretKey, ""), Secure: secure})
	if err != nil {
		return nil, fmt.Errorf("minio client: %w", err)
	}
	adm, err := madmin.New(endpoint, accessKey, secretKey, secure)
	if err != nil {
		return nil, fmt.Errorf("minio admin client: %w", err)
	}
	return &S3{mc: mc, adm: adm, endpoint: endpoint, secure: secure}, nil
}

// bucketPolicy is the canned policy of a task login: everything on its own
// bucket and on buckets named "<bucket>-…", which an app that needs several
// makes itself; nothing else. The task hex has a fixed length, so no other
// task's bucket can start with that name.
func bucketPolicy(bucket string) []byte {
	doc := map[string]any{
		"Version": "2012-10-17",
		"Statement": []map[string]any{{
			"Effect":   "Allow",
			"Action":   []string{"s3:*"},
			"Resource": []string{"arn:aws:s3:::" + bucket, "arn:aws:s3:::" + bucket + "/*", "arn:aws:s3:::" + bucket + "-*"},
		}},
	}
	b, _ := json.Marshal(doc) // strings only; always encodes
	return b
}

// Check implements MinIO.
func (s *S3) Check(ctx context.Context) error {
	if _, err := s.adm.ServerInfo(ctx); err != nil {
		return fmt.Errorf("minio check admin login: %w", err)
	}
	return nil
}

// EnsureTask implements MinIO.
func (s *S3) EnsureTask(ctx context.Context, instance, taskID, secretKey string) (config.MinIOValues, bool, error) {
	if _, err := taskName(instance, taskID); err != nil {
		return config.MinIOValues{}, false, err
	}
	if len(secretKey) != taskSecretLen {
		return config.MinIOValues{}, false, fmt.Errorf("task minio secret key must be %d characters", taskSecretLen)
	}
	bucket, user := TaskBucket(instance, taskID), TaskAccessKey(instance, taskID)

	exists, err := s.mc.BucketExists(ctx, bucket)
	if err != nil {
		return config.MinIOValues{}, false, fmt.Errorf("find bucket %s: %w", bucket, err)
	}
	if !exists {
		if err := s.mc.MakeBucket(ctx, bucket, minio.MakeBucketOptions{}); err != nil && minio.ToErrorResponse(err).Code != "BucketAlreadyOwnedByYou" {
			return config.MinIOValues{}, false, fmt.Errorf("make bucket %s: %w", bucket, err)
		}
	}
	if err := s.adm.AddCannedPolicy(ctx, bucket, bucketPolicy(bucket)); err != nil {
		return config.MinIOValues{}, false, fmt.Errorf("bucket policy %s: %w", bucket, err)
	}
	if err := s.adm.AddUser(ctx, user, secretKey); err != nil {
		return config.MinIOValues{}, false, fmt.Errorf("minio user %s: %w", user, err)
	}
	info, err := s.adm.GetUserInfo(ctx, user)
	if err != nil {
		return config.MinIOValues{}, false, fmt.Errorf("minio user %s: %w", user, err)
	}
	if !slices.Contains(strings.Split(info.PolicyName, ","), bucket) {
		if _, err := s.adm.AttachPolicy(ctx, madmin.PolicyAssociationReq{Policies: []string{bucket}, User: user}); err != nil {
			return config.MinIOValues{}, false, fmt.Errorf("attach policy %s to %s: %w", bucket, user, err)
		}
	}
	seeded := false
	tg, err := s.mc.GetBucketTagging(ctx, bucket)
	switch {
	case err == nil:
		seeded = tg.ToMap()[seededTag] == "true"
	case minio.ToErrorResponse(err).Code != minio.NoSuchTagSet:
		return config.MinIOValues{}, false, fmt.Errorf("read tags of bucket %s: %w", bucket, err)
	}
	return config.MinIOValues{Endpoint: s.endpoint, Secure: s.secure, Bucket: bucket, AccessKey: user, SecretKey: secretKey}, seeded, nil
}

// MarkSeeded implements MinIO.
func (s *S3) MarkSeeded(ctx context.Context, bucket string) error {
	if !taskBucketRe.MatchString(bucket) {
		return fmt.Errorf("invalid task bucket %q", bucket)
	}
	tg, err := tags.MapToBucketTags(map[string]string{seededTag: "true"})
	if err != nil {
		return fmt.Errorf("seeded tag: %w", err)
	}
	if err := s.mc.SetBucketTagging(ctx, bucket, tg); err != nil {
		return fmt.Errorf("mark bucket %s seeded: %w", bucket, err)
	}
	return nil
}

// Put implements MinIO. Only task buckets are written.
func (s *S3) Put(ctx context.Context, bucket, object string, r io.Reader, size int64) error {
	if !taskBucketRe.MatchString(bucket) {
		return fmt.Errorf("invalid task bucket %q", bucket)
	}
	if object == "" {
		return errors.New("object name is empty")
	}
	if _, err := s.mc.PutObject(ctx, bucket, object, r, size, minio.PutObjectOptions{}); err != nil {
		return fmt.Errorf("put %s/%s: %w", bucket, object, err)
	}
	return nil
}

// DeleteTask implements MinIO.
func (s *S3) DeleteTask(ctx context.Context, instance, taskID string) error {
	if _, err := taskName(instance, taskID); err != nil {
		return err
	}
	bucket, user := TaskBucket(instance, taskID), TaskAccessKey(instance, taskID)
	all, err := s.mc.ListBuckets(ctx)
	if err != nil {
		return fmt.Errorf("list buckets: %w", err)
	}
	var own []string
	for _, b := range all {
		if b.Name == bucket || strings.HasPrefix(b.Name, bucket+"-") {
			own = append(own, b.Name)
		}
	}
	// The task's own bucket sorts first and goes last: List finds a task by
	// it, so a failed delete is still retried.
	slices.Sort(own)
	slices.Reverse(own)
	for _, name := range own {
		if err := s.emptyBucket(ctx, name); err != nil {
			return err
		}
		if err := s.mc.RemoveBucket(ctx, name); err != nil && minio.ToErrorResponse(err).Code != "NoSuchBucket" {
			return fmt.Errorf("remove bucket %s: %w", name, err)
		}
	}
	if err := s.adm.RemoveUser(ctx, user); err != nil && madmin.ToErrorResponse(err).Code != "XMinioAdminNoSuchUser" {
		return fmt.Errorf("remove minio user %s: %w", user, err)
	}
	if err := s.adm.RemoveCannedPolicy(ctx, bucket); err != nil && madmin.ToErrorResponse(err).Code != "XMinioAdminNoSuchPolicy" {
		return fmt.Errorf("remove bucket policy %s: %w", bucket, err)
	}
	return nil
}

// emptyBucket removes every object and every version of it.
func (s *S3) emptyBucket(ctx context.Context, bucket string) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	listErr := make(chan error, 1)
	objects := make(chan minio.ObjectInfo)
	go func() {
		defer close(objects)
		for o := range s.mc.ListObjects(ctx, bucket, minio.ListObjectsOptions{Recursive: true, WithVersions: true}) {
			if o.Err != nil {
				listErr <- o.Err
				return
			}
			select {
			case objects <- o:
			case <-ctx.Done():
				return
			}
		}
	}()
	for e := range s.mc.RemoveObjects(ctx, bucket, objects, minio.RemoveObjectsOptions{GovernanceBypass: true}) {
		if e.Err != nil {
			return fmt.Errorf("empty bucket %s: remove %s: %w", bucket, e.ObjectName, e.Err)
		}
	}
	select {
	case err := <-listErr:
		return fmt.Errorf("empty bucket %s: list: %w", bucket, err)
	default:
		return nil
	}
}

// List implements MinIO.
func (s *S3) List(ctx context.Context, instance string) ([]string, []string, error) {
	if err := validInstance(instance); err != nil {
		return nil, nil, err
	}
	buckets, err := s.mc.ListBuckets(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("list buckets: %w", err)
	}
	prefix := "sl-" + instance + "-"
	taskIDs := []string{}
	for _, b := range buckets {
		if strings.HasPrefix(b.Name, prefix) && taskHexRe.MatchString(b.Name[len(prefix):]) {
			taskIDs = append(taskIDs, TaskIDFromHex(b.Name[len(prefix):]))
		}
	}
	users, err := s.adm.ListUsers(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("list minio users: %w", err)
	}
	keyRe := regexp.MustCompile(`^sl` + instance + `[0-9a-f]{10}$`)
	keys := []string{}
	for k := range users {
		if keyRe.MatchString(k) {
			keys = append(keys, k)
		}
	}
	slices.Sort(taskIDs)
	slices.Sort(keys)
	return taskIDs, keys, nil
}
