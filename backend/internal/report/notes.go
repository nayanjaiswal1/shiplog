package report

import (
	"context"
	"maps"
	"slices"

	"github.com/nayanjaiswal1/shiplog/backend/internal/core"
	"github.com/nayanjaiswal1/shiplog/backend/internal/projects"
)

// ReleaseNotes renders the notes of tag in repo r of project p: the compare
// of r alone from the previous version tag (core.PreviousVersion) to tag.
// webURL is GitHub's web origin. It returns the tag compared against.
func (rp *Reports) ReleaseNotes(ctx context.Context, p projects.Project, r projects.Repo, tag, webURL string) (prev, body string, err error) {
	tags, err := rp.repoTags(ctx, r.ID)
	if err != nil {
		return "", "", err
	}
	if _, ok := tags[tag]; !ok || !core.IsVersionTag(tag) {
		return "", "", inputErr("%s has no version tag %s; sync the project or pick another version", r.FullName, tag)
	}
	prev = core.PreviousVersion(slices.Collect(maps.Keys(tags)), tag)
	if prev == "" {
		return "", "", inputErr("%s is the first version tag of %s; there is nothing to compare it with", tag, r.FullName)
	}
	single := p
	single.Repos = []projects.Repo{r}
	res, err := rp.Compare(ctx, single, prev, tag)
	if err != nil {
		return "", "", err
	}
	return prev, core.ReleaseNotes(res, r.FullName, webURL), nil
}
