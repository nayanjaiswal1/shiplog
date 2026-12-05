package core

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
)

var semverRE = regexp.MustCompile(`^v?(\d+)\.(\d+)\.(\d+)(?:-([0-9A-Za-z.-]+))?(?:\+[0-9A-Za-z.-]+)?$`)

// IsVersionTag reports whether a tag name is a semantic version (v1.2.3).
func IsVersionTag(name string) bool { return semverRE.MatchString(name) }

// CompareVersions orders two version tags like semver: -1, 0 or 1. Callers
// pass only names for which IsVersionTag is true.
func CompareVersions(a, b string) int {
	ma, mb := semverRE.FindStringSubmatch(a), semverRE.FindStringSubmatch(b)
	if ma == nil || mb == nil {
		return strings.Compare(a, b)
	}
	for i := 1; i <= 3; i++ {
		x, _ := strconv.Atoi(ma[i])
		y, _ := strconv.Atoi(mb[i])
		if x != y {
			return cmpInt(x, y)
		}
	}
	pa, pb := ma[4], mb[4]
	switch {
	case pa == pb:
		return 0
	case pa == "": // a release outranks its pre-releases
		return 1
	case pb == "":
		return -1
	}
	xa, xb := strings.Split(pa, "."), strings.Split(pb, ".")
	for i := 0; i < len(xa) && i < len(xb); i++ {
		na, ea := strconv.Atoi(xa[i])
		nb, eb := strconv.Atoi(xb[i])
		switch {
		case ea == nil && eb == nil && na != nb:
			return cmpInt(na, nb)
		case ea == nil && eb != nil:
			return -1
		case ea != nil && eb == nil:
			return 1
		case xa[i] != xb[i]:
			return strings.Compare(xa[i], xb[i])
		}
	}
	return cmpInt(len(xa), len(xb))
}

func cmpInt(a, b int) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// SortTags returns the version tags of tags in ascending order (non-version
// tags such as "pre-content-cutover" are dropped).
func SortTags(tags []TagRange) []TagRange {
	out := make([]TagRange, 0, len(tags))
	for _, t := range tags {
		if IsVersionTag(t.Name) {
			out = append(out, t)
		}
	}
	slices.SortFunc(out, func(a, b TagRange) int { return CompareVersions(a.Name, b.Name) })
	return out
}

// SortVersions sorts version tag names ascending, dropping others.
func SortVersions(names []string) []string {
	out := make([]string, 0, len(names))
	for _, n := range names {
		if IsVersionTag(n) {
			out = append(out, n)
		}
	}
	slices.SortFunc(out, CompareVersions)
	return out
}

// IsPrerelease reports whether a version tag has a pre-release part (v1.2.0-rc.1).
func IsPrerelease(name string) bool {
	m := semverRE.FindStringSubmatch(name)
	return m != nil && m[4] != ""
}

// PreviousVersion picks the tag that release notes for tag compare against:
// the newest older version tag, skipping pre-releases when tag is a release
// so v1.3.0 also covers its release candidates. With no older release it
// falls back to the oldest older tag, so a first release after a run of
// pre-releases still lists them all. "" when tag is the first version.
func PreviousVersion(names []string, tag string) string {
	older := SortVersions(slices.DeleteFunc(slices.Clone(names), func(n string) bool {
		return !IsVersionTag(n) || CompareVersions(n, tag) >= 0
	}))
	if len(older) == 0 {
		return ""
	}
	if !IsPrerelease(tag) {
		for i := len(older) - 1; i >= 0; i-- {
			if !IsPrerelease(older[i]) {
				return older[i]
			}
		}
		return older[0]
	}
	return older[len(older)-1]
}
