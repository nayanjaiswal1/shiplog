package runnerapi

import (
	"strings"
	"testing"
	"time"
)

func TestValidCacheReport(t *testing.T) {
	proj, sha := "0b5e6a7c-1d2e-4f30-8a9b-0c1d2e3f4a5b", strings.Repeat("a", 40)
	img := ProjectImage{Project: proj, Key: "0123456789ab", BuiltAt: time.Now(), SizeMiB: 10}
	pool := PoolWorkspace{Project: proj, Commit: sha, Ready: true}
	many := make([]PoolWorkspace, MaxCacheItems+1)
	for i := range many {
		many[i] = pool
	}
	for name, c := range map[string]struct {
		r    CacheReport
		want bool
	}{
		"empty":       {CacheReport{Images: []ProjectImage{}, Pool: []PoolWorkspace{}}, true},
		"full":        {CacheReport{Images: []ProjectImage{img}, Pool: []PoolWorkspace{pool}}, true},
		"nil lists":   {CacheReport{}, false},
		"bad key":     {CacheReport{Images: []ProjectImage{{Project: proj, Key: "xyz", BuiltAt: time.Now()}}, Pool: []PoolWorkspace{}}, false},
		"no time":     {CacheReport{Images: []ProjectImage{{Project: proj, Key: "0123456789ab"}}, Pool: []PoolWorkspace{}}, false},
		"bad commit":  {CacheReport{Images: []ProjectImage{}, Pool: []PoolWorkspace{{Project: proj, Commit: "abc"}}}, false},
		"bad project": {CacheReport{Images: []ProjectImage{}, Pool: []PoolWorkspace{{Project: "p", Commit: sha}}}, false},
		"too many":    {CacheReport{Images: []ProjectImage{}, Pool: many}, false},
	} {
		if got := ValidCacheReport(c.r); got != c.want {
			t.Errorf("%s: got %v", name, got)
		}
	}
}

func TestValidNamespace(t *testing.T) {
	for n, want := range map[string]bool{
		"sl-x-w0abc": true, "sl-prod-0123456789abcdef0123456789abcdef": true,
		"": false, "x-y": false, "sl-": false, "sl-a-": false, "sl-A": false,
		"sl-" + strings.Repeat("a", 61): false,
	} {
		if ValidNamespace(n) != want {
			t.Errorf("ValidNamespace(%q) = %v", n, !want)
		}
	}
}
