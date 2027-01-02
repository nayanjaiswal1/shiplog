package runtime

import (
	"regexp"
	"testing"
)

func TestPoolNamespace(t *testing.T) {
	re := regexp.MustCompile(`^sl-prod-w[a-z2-7]{31}$`)
	a, b := PoolNamespace("prod"), PoolNamespace("prod")
	if !re.MatchString(a) || a == b || len(a) != len(Namespace("prod", "0b5e6a7c-1d2e-4f30-8a9b-0c1d2e3f4a5b")) {
		t.Fatalf("PoolNamespace = %q, %q", a, b)
	}
}
