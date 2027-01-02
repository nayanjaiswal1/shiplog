package data

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestBucketPolicy(t *testing.T) {
	var doc struct {
		Version   string
		Statement []struct {
			Effect   string
			Action   []string
			Resource []string
		}
	}
	if err := json.Unmarshal(bucketPolicy("sl-abc-0123"), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Version != "2012-10-17" || len(doc.Statement) != 1 {
		t.Fatalf("policy = %+v", doc)
	}
	st := doc.Statement[0]
	if st.Effect != "Allow" || !slices.Equal(st.Action, []string{"s3:*"}) {
		t.Fatalf("statement = %+v", st)
	}
	if !slices.Equal(st.Resource, []string{"arn:aws:s3:::sl-abc-0123", "arn:aws:s3:::sl-abc-0123/*", "arn:aws:s3:::sl-abc-0123-*"}) {
		t.Fatalf("resources = %v; want the bucket, its objects and <bucket>-* only", st.Resource)
	}
}

func TestNewMinIOValidates(t *testing.T) {
	for _, ep := range []string{"", "http://minio:9000", "minio:9000/x"} {
		if _, err := NewMinIO(ep, "a", "b", false); err == nil {
			t.Errorf("NewMinIO(%q) accepted", ep)
		}
	}
	if _, err := NewMinIO("minio:9000", "", "b", false); err == nil {
		t.Error("empty access key accepted")
	}
	if _, err := NewMinIO("minio.shiplog-data:9000", "a", "b", false); err != nil {
		t.Errorf("NewMinIO: %v", err)
	}
}
