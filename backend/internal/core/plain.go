package core

import (
	"regexp"
	"strings"
)

var (
	plainHeadingRE = regexp.MustCompile(`(?i)^(#{1,6})\s+in plain (?:words|english)\s*#*$`)
	headingRE      = regexp.MustCompile(`^(#{1,6})\s+\S`)
	ruleRE         = regexp.MustCompile(`^(?:-{3,}|\*{3,}|_{3,})$`)
)

// PlainSummary returns the "In plain words" section of a PR description: the
// text a non-developer reads to learn what changed and why. It ends at the
// next heading of the same or a higher level, or at a horizontal rule. ""
// means the PR has no such section.
func PlainSummary(body string) string {
	level := 0
	var out []string
	for line := range strings.Lines(strings.ReplaceAll(body, "\r\n", "\n")) {
		line = strings.TrimRight(line, " \t\n")
		if level == 0 {
			if m := plainHeadingRE.FindStringSubmatch(line); m != nil {
				level = len(m[1])
			}
			continue
		}
		if m := headingRE.FindStringSubmatch(line); (m != nil && len(m[1]) <= level) || ruleRE.MatchString(line) {
			break
		}
		out = append(out, line)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}
