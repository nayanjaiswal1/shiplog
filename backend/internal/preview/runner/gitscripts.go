package runner

// Scripts of milestone 5 (openspec/changes/m5/contracts.md §3.1, §3.2).
// Both run git with hooks and fsmonitor off and a fixed identity, so what
// the agent wrote into a repo's config or hooks never runs.

// gitScript runs in the agent container through exec, never with a token:
// sh -c gitScript shiplog-git <dir> <mode> <base commit> [<message>].
//
//   - init: once, when <dir>/.git has no shiplog-base tag: git init -b
//     shiplog, git add -A (the repo's .gitignore applies), one commit
//     "shiplog base <commit>", tag shiplog-base. Exits 1 when the repo
//     has commits but no tag (nothing shiplog can push from).
//   - commit: init, then commit what is left with <message> when anything
//     is staged; prints HEAD, a newline, and git diff --numstat -z
//     shiplog-base HEAD.
//   - bundle: writes git bundle create - HEAD refs/tags/shiplog-base to
//     stdout.
const gitScript = `set -eu
cd "$1"
# Only this repository: never one in a parent directory.
export GIT_DIR="$PWD/.git" GIT_WORK_TREE="$PWD"
g() {
  git -c core.hooksPath=/dev/null -c core.fsmonitor=false -c commit.gpgsign=false -c tag.gpgsign=false \
    -c user.name=shiplog -c user.email=shiplog@localhost -c init.defaultBranch=shiplog "$@"
}
start() {
  if [ -e .git ]; then
    if g rev-parse -q --verify refs/tags/shiplog-base >/dev/null 2>&1; then return 0; fi
    if g rev-parse -q --verify HEAD >/dev/null 2>&1; then
      echo "$1/.git has commits but no shiplog-base tag" >&2
      exit 1
    fi
  fi
  g init -q -b shiplog
  g add -A
  g commit -q --no-verify --allow-empty -m "shiplog base $2"
  g tag shiplog-base
}
case "$2" in
init) start "$1" "$3" ;;
commit)
  start "$1" "$3"
  g add -A
  if ! g diff --cached --quiet; then g commit -q --no-verify -m "$4"; fi
  g rev-parse HEAD
  g diff --numstat -z --no-renames shiplog-base HEAD
  ;;
bundle) g bundle create - HEAD refs/tags/shiplog-base ;;
*) echo "unknown mode $2" >&2; exit 2 ;;
esac
`

// Exit codes of pushScript besides 0 (pushed) and 1 (error).
const (
	pushExitRejected = 10
	pushExitEmpty    = 11
	pushExitWorkflow = 12
)

// pushedPrefix starts the push script's last line when it pushed:
// "shiplog-pushed <head> <work head>".
const pushedPrefix = "shiplog-pushed"

// pushScript is the push Job (security §4): a fresh repo in a fresh HOME,
// no system or global git config, no hooks, no prompts. The token comes
// from PUSH_TOKEN (the Job's Secret) through a credential helper that
// reads it from the environment, so it is in no argument, file or output.
//
// Inputs: BUNDLE_URL, REMOTE, BRANCH, BASE_COMMIT, NEW_BRANCH ("1" on the
// task's first push), PUSH_USER, REVOKE_URL ("" = none), PUSH_TOKEN.
//
// It fetches the bundle and BASE_COMMIT (depth 1), checks that
// shiplog-base is the only root of the work, and replays the first-parent
// chain shiplog-base..work onto BASE_COMMIT, one commit-tree per commit
// with its original author, committer, dates and message: the same work
// always gives the same commits, so pushing again is a fast-forward. A
// branch that exists and is not an ancestor of the new head is never
// forced (exit 10); on a first push (NEW_BRANCH=1) a branch that exists
// is refused too (exit 10) unless it already holds part of this work, so
// shiplog only ever moves a branch it made; no change gives exit 11; GitHub's refusal of workflow
// files exit 12 with the file names as the last line. The token is revoked
// whatever happens. The last line on success is
// "shiplog-pushed <head> <work head>", also in /dev/termination-log.
const pushScript = `set -eu
unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE GIT_ASKPASS SSH_ASKPASS || true
export GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null GIT_TERMINAL_PROMPT=0 LC_ALL=C
work_dir=$(mktemp -d "${TMPDIR:-/tmp}/shiplog-push.XXXXXX")
HOME=$work_dir/home
mkdir "$HOME"
export HOME
revoke() {
  if [ -n "${REVOKE_URL:-}" ]; then
    printf 'header = "Authorization: Bearer %s"\n' "$PUSH_TOKEN" | curl -sS -o /dev/null -X DELETE -K - "$REVOKE_URL" || true
  fi
}
trap revoke EXIT
fail() {
  echo "$2" >&2
  exit "$1"
}
pushed() {
  line="shiplog-pushed $1 $2"
  if [ -w /dev/termination-log ]; then printf '%s\n' "$line" > /dev/termination-log; fi
  echo "$line"
  exit 0
}
helper='!f() { test "$1" = get || exit 0; printf "username=%s\npassword=%s\n" "${PUSH_USER:-x-access-token}" "$PUSH_TOKEN"; }; f'
g() {
  git -c core.hooksPath=/dev/null -c core.fsmonitor=false -c commit.gpgsign=false -c init.defaultBranch=shiplog-push \
    -c credential.helper= -c "credential.helper=$helper" -c http.followRedirects=false "$@"
}
cd "$work_dir"
curl -fsS -o work.bundle "$BUNDLE_URL" || fail 1 "could not download the work from the runner"
g init -q repo
cd repo
g fetch -q --no-tags ../work.bundle "HEAD:refs/shiplog/work" "refs/tags/shiplog-base:refs/shiplog/base" ||
  fail 1 "the work's git bundle is broken"
work=$(g rev-parse "refs/shiplog/work^{commit}")
base=$(g rev-parse "refs/shiplog/base^{commit}")
roots=$(g rev-list --max-parents=0 "$work")
[ "$roots" = "$base" ] || fail 1 "the workspace history does not start at its shiplog-base commit; it was rewritten"
g fetch -q --no-tags --depth=1 "$REMOTE" "$BASE_COMMIT" || fail 1 "could not fetch the base commit $BASE_COMMIT"
export GIT_INDEX_FILE="$work_dir/index"
g read-tree "$BASE_COMMIT"
new=$BASE_COMMIT
for c in $(g rev-list --first-parent --reverse "$base..$work"); do
  g diff-tree -p --binary --full-index --no-renames --no-ext-diff --no-textconv "$c^1" "$c" > "$work_dir/patch"
  if [ -s "$work_dir/patch" ]; then
    g apply --cached --binary "$work_dir/patch" || fail 1 "commit $c does not apply onto $BASE_COMMIT"
  fi
  tree=$(g write-tree)
  GIT_AUTHOR_NAME=$(g log -1 --format=%an "$c")
  GIT_AUTHOR_EMAIL=$(g log -1 --format=%ae "$c")
  GIT_AUTHOR_DATE=$(g log -1 --format=%ad --date=raw "$c")
  GIT_COMMITTER_NAME=$(g log -1 --format=%cn "$c")
  GIT_COMMITTER_EMAIL=$(g log -1 --format=%ce "$c")
  GIT_COMMITTER_DATE=$(g log -1 --format=%cd --date=raw "$c")
  export GIT_AUTHOR_NAME GIT_AUTHOR_EMAIL GIT_AUTHOR_DATE GIT_COMMITTER_NAME GIT_COMMITTER_EMAIL GIT_COMMITTER_DATE
  g cat-file commit "$c" | sed '1,/^$/d' > "$work_dir/message"
  new=$(g commit-tree "$tree" -p "$new" -F "$work_dir/message")
done
if [ "$(g rev-parse "$new^{tree}")" = "$(g rev-parse "$BASE_COMMIT^{tree}")" ]; then
  fail 11 "Nothing to push: the work changes no file of $BASE_COMMIT."
fi
listed=$(g ls-remote "$REMOTE" "refs/heads/$BRANCH") || fail 1 "could not read the branch $BRANCH"
old=$(printf '%s\n' "$listed" | awk -v b="refs/heads/$BRANCH" '$2 == b { print $1 }')
if [ "$old" = "$new" ]; then pushed "$new" "$work"; fi
# A first push makes the branch. An existing one is moved only when its tip
# is one of the replayed commits (an earlier push of this work whose report
# was lost), never when it is the base commit or anything else.
if [ "${NEW_BRANCH:-}" = 1 ] && [ -n "$old" ] && { [ "$old" = "$(g rev-parse "$BASE_COMMIT^{commit}")" ] || ! g merge-base --is-ancestor "$old" "$new" 2>/dev/null; }; then
  fail 10 "The branch $BRANCH already exists; shiplog pushes a task's work to a new branch."
fi
if [ -n "$old" ] && ! g merge-base --is-ancestor "$old" "$new" 2>/dev/null; then
  fail 10 "The branch $BRANCH has commits the work does not have; shiplog never force-pushes."
fi
if g push --porcelain --no-verify "$REMOTE" "$new:refs/heads/$BRANCH" > "$work_dir/push.out" 2>&1; then
  pushed "$new" "$work"
fi
cat "$work_dir/push.out" >&2
if grep -qi 'refusing to allow.*workflow' "$work_dir/push.out"; then
  files=$(g diff-tree -r --name-only --no-renames "$BASE_COMMIT" "$new" -- .github/workflows | awk 'NR > 1 { printf ", " } { printf "%s", $0 } END { print "" }')
  fail 12 "${files:-.github/workflows}"
fi
if grep -q '\[rejected\]' "$work_dir/push.out"; then
  fail 10 "The branch $BRANCH moved on; shiplog never force-pushes."
fi
fail 1 "git push failed"
`
