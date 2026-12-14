package manifest

import (
	"regexp"
	"strings"
)

// globRegexp compiles a path glob: ** matches across directories, * and ?
// within one segment. "dir/**" matches everything under dir.
func globRegexp(g string) (*regexp.Regexp, error) {
	var b strings.Builder
	b.WriteString("^")
	for i := 0; i < len(g); i++ {
		c := g[i]
		switch {
		case c == '*' && i+1 < len(g) && g[i+1] == '*':
			i++
			if i+1 < len(g) && g[i+1] == '/' { // "**/" also matches zero directories
				i++
				b.WriteString("(?:.*/)?")
			} else {
				b.WriteString(".*")
			}
		case c == '*':
			b.WriteString("[^/]*")
		case c == '?':
			b.WriteString("[^/]")
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	b.WriteString("$")
	return regexp.Compile(b.String())
}

// Glob is a compiled path glob.
type Glob struct {
	src string
	re  *regexp.Regexp
}

// CompileGlobs compiles validated globs; invalid ones are skipped (Parse
// already rejected them for file input).
func CompileGlobs(globs []string) []Glob {
	out := make([]Glob, 0, len(globs))
	for _, g := range globs {
		if re, err := globRegexp(g); err == nil {
			out = append(out, Glob{src: g, re: re})
		}
	}
	return out
}

// Match reports whether path matches g.
func (g Glob) Match(path string) bool { return g.re.MatchString(path) }

// String is the source glob.
func (g Glob) String() string { return g.src }
