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
