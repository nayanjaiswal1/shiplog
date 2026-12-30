package runner

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"strconv"
	"strings"

	"github.com/nayanjaiswal1/shiplog/backend/internal/runnerapi"
)

// repoAccess gives a prepare Job read access to its config's private_repos:
// env is the Job's environment with fresh tokens added, secrets are given's
// plus the token values, for the upload check. Both are given itself when
// there is no such repo. Call it just before the Job starts: a token lives
// an hour at most.
func (r *Runner) repoAccess(ctx context.Context, t task, ts *taskState, repos []string, given map[string]string) (env, secrets map[string]string, err error) {
	if len(repos) == 0 {
		return given, given, nil
	}
	sum := sha256.Sum256(ts.body)
	res, err := r.opt.API.RepoTokens(ctx, t.ID, runnerapi.RepoTokensRequest{ConfigSHA256: hex.EncodeToString(sum[:])})
	if err != nil {
		return nil, nil, err
	}
	env, secrets = maps.Clone(given), maps.Clone(given)
	access, err := repoEnv(res.Tokens)
	if err != nil {
		return nil, nil, err
	}
	maps.Copy(env, access)
	for _, tok := range res.Tokens {
		name := "token for " + tok.Repo
		secrets[name], secrets[name+" (basic auth)"] = tok.Token, basicAuth(tok.CloneToken)
		ts.hide(name, tok.Token)
		ts.hide(name, basicAuth(tok.CloneToken))
	}
	return env, secrets, nil
}

func basicAuth(tok runnerapi.CloneToken) string {
	return base64.StdEncoding.EncodeToString([]byte(tok.Username + ":" + tok.Token))
}

// repoEnv is the environment that makes git send each repo's token to that
// repo's HTTPS address only, use that address for its SSH forms too, and
// keeps Go from asking the public module proxy about it. The token is in a
// header, never in a URL, so git does not write it to a clone's config.
func repoEnv(toks []runnerapi.RepoToken) (map[string]string, error) {
	var cfg [][2]string
	var private []string
	for _, tok := range toks {
		if err := checkCloneToken(tok.CloneToken); err != nil {
			return nil, err
		}
		u, err := url.Parse(tok.Remote)
		if err != nil {
			return nil, fmt.Errorf("clone URL of %s: %w", tok.Repo, err)
		}
		base, header := "https://"+u.Host+"/"+tok.Repo, "Authorization: Basic "+basicAuth(tok.CloneToken)
		cfg = append(cfg,
			// git matches whole path parts, so name and name.git differ.
			[2]string{"http." + base + ".extraHeader", header},
			[2]string{"http." + base + ".git.extraHeader", header},
			[2]string{"url." + base + ".insteadOf", "ssh://git@" + u.Host + "/" + tok.Repo},
			[2]string{"url." + base + ".insteadOf", "git@" + u.Host + ":" + tok.Repo})
		private = append(private, u.Host+"/"+tok.Repo)
	}
	env := map[string]string{"GIT_CONFIG_COUNT": strconv.Itoa(len(cfg)), "GIT_TERMINAL_PROMPT": "0", "GOPRIVATE": strings.Join(private, ",")}
	for i, kv := range cfg {
		env["GIT_CONFIG_KEY_"+strconv.Itoa(i)], env["GIT_CONFIG_VALUE_"+strconv.Itoa(i)] = kv[0], kv[1]
	}
	return env, nil
}

// refused is the API's reason when it will not change on a retry.
func refused(err error) (string, bool) {
	var se *StatusError
	if errors.As(err, &se) && se.Permanent() {
		return se.Msg, true
	}
	return "", false
}
