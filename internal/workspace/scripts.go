// Package workspace holds the shell scripts that fetch the repository of a run and hand its commits back to the forge. The
// kubernetes engine runs them in the containers of the pod, the docker engine in the workspace container of the run. The
// values come through the environment (REPO_URL, REPO_REF, REPO_DIR, STOP_FILE, FORGE_USER, FORGE_TOKEN), never through
// the scripts.
package workspace

const (
	// PushRequestFile, relative to the repository, is where the agent asks for the push once awf is over. PushResultFile is
	// where the push writes what it did, four lines key=value: status, branch, commit, message. Inside .git, git ignores
	// both. The agent removes the result before it asks, so that a result the workflow wrote counts for nothing.
	PushRequestFile = ".git/nexus-push-request"
	PushResultFile  = ".git/nexus-push-result"
	// BaseRef marks the commit the clone fetched: the push compares HEAD to it.
	BaseRef = "refs/nexus/base"
	// CredentialHelper gives git the forge account from the environment: the token is in no argument and no URL.
	CredentialHelper = `credential.helper='!f() { test "$1" = get || exit 0; echo "username=${FORGE_USER:-}"; echo "password=${FORGE_TOKEN:-}"; }; f'`
)

// DefaultBranchAwk reads the default branch out of `git ls-remote --symref <url> HEAD`.
const DefaultBranchAwk = `awk '$1 == "ref:" && $3 == "HEAD" { sub("^refs/heads/", "", $2); print $2 }'`

// CloneScript fetches every branch of REPO_URL into REPO_DIR, with the remote origin, so that a workflow switches to any
// branch of the forge without the network. The clone is on REPO_REF when it names a branch of the forge, otherwise on the
// default branch the forge declares (main when it declares none), set to the commit REPO_REF names. The default branch is
// noted in the git configuration (nexus.defaultBranch), and the first commit under BaseRef. The forge account reaches git
// through a credential helper that reads the environment: the token is in no argument and no URL. On failure, the one
// line it writes names the repository and the commit, and becomes the termination message of the container.
const CloneScript = `set -u
export GIT_TERMINAL_PROMPT=0
fail() { printf 'The clone of %s at %s failed: %s\n' "$REPO_URL" "$REPO_REF" "$(printf '%s' "$1" | tail -n 3 | tr '\n' ' ')" >&2; exit 1; }
gc() { git -C "$REPO_DIR" -c ` + CredentialHelper + ` "$@"; }
git init -q "$REPO_DIR"
git -C "$REPO_DIR" remote add origin "$REPO_URL"
out=$(gc fetch -q --tags origin '+refs/heads/*:refs/remotes/origin/*' 2>&1) || fail "$out"
default=$(gc ls-remote --symref origin HEAD 2>/dev/null | ` + DefaultBranchAwk + `)
[ -n "$default" ] || default=main
git -C "$REPO_DIR" config nexus.defaultBranch "$default"
if git -C "$REPO_DIR" rev-parse -q --verify "refs/remotes/origin/$REPO_REF^{commit}" >/dev/null; then
  branch=$REPO_REF
  start=refs/remotes/origin/$REPO_REF
elif git -C "$REPO_DIR" rev-parse -q --verify "$REPO_REF^{commit}" >/dev/null; then
  branch=$default
  start=$REPO_REF
else
  out=$(gc fetch -q origin "$REPO_REF" 2>&1) || fail "$out"
  branch=$default
  start=FETCH_HEAD
fi
out=$(git -C "$REPO_DIR" checkout -q -B "$branch" "$start" 2>&1) || fail "$out"
if git -C "$REPO_DIR" rev-parse -q --verify "refs/remotes/origin/$branch" >/dev/null; then
  git -C "$REPO_DIR" branch -q --set-upstream-to "origin/$branch" "$branch"
fi
git -C "$REPO_DIR" update-ref ` + BaseRef + ` HEAD`

// PushFunctions defines g, git on REPO_DIR; push, which hands the current branch of the clone to the branch of the same
// name on REPO_URL and writes what it did in PushResultFile; and push_wait, which pushes once the agent asks (PushRequestFile),
// on SIGTERM, or when STOP_FILE appears, then ends on SIGTERM or STOP_FILE. push pushes once, never with force, never the
// default branch the forge declares, never a detached HEAD, and nothing when the branch holds no commit the forge lacks. It
// targets REPO_URL, not the remote of the clone, and runs no hook: the workflow can write in .git, and the token is in the
// environment of the push.
//
// With PUSH_ISOLATED=1 (a merge-change run), push calls push_isolated: it fetches PUSH_BRANCH from the clone into a new
// repository that reads no configuration and runs no hook of the clone, checks that its tree is the merge of
// PUSH_EXPECTED_HEAD and PUSH_BASE (git merge-tree), pushes a commit it builds from those two alone, and writes one line,
// status, branch, commit and message separated by tabs, to PUSH_REPORT_FILE, never under REPO_DIR. The workflow merges with
// the git of runtime.image and push_isolated recomputes the merge with the git of the runner image: both ran git 2.47.3 on
// 2026-12-16 (task 1.2). Keep them aligned, since two versions can merge differently and give a false tree_mismatch.
const PushFunctions = `g() { git -C "$REPO_DIR" -c safe.directory='*' "$@"; }
push_result() {
  printf 'status=%s\nbranch=%s\ncommit=%s\nmessage=%s\n' "$1" "$2" "$3" "$(printf '%s' "$4" | tail -n 5 | tr '\n' ' ')" >"$REPO_DIR/` + PushResultFile + `.tmp"
  chmod 644 "$REPO_DIR/` + PushResultFile + `.tmp"
  mv "$REPO_DIR/` + PushResultFile + `.tmp" "$REPO_DIR/` + PushResultFile + `"
  printf 'push: %s %s %s %s\n' "$1" "$2" "$3" "$4"
}
push_report() {
  prefix=$(printf '%s\t%s\t%s\t' "$1" "$2" "$3")
  room=$((4000 - ${#prefix}))
  [ "$room" -gt 0 ] || room=1
  msg=$(printf '%s' "$4" | tail -n 5 | tr '\t\n' '  ' | cut -b "1-$room")
  printf '%s%s\n' "$prefix" "$msg" >"$PUSH_REPORT_FILE"
  printf 'push: %s %s %s %s\n' "$1" "$2" "$3" "$msg"
}
push_isolated() (
  export GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null
  gi() { git -C "$tmp" -c core.hooksPath=/dev/null -c credential.helper= -c ` + CredentialHelper + ` "$@"; }
  if ! head=$(g symbolic-ref -q --short HEAD); then
    push_report detached "" "" "The run ended on a detached HEAD: nothing is pushed."
    return 0
  fi
  tmp=$(mktemp -d)
  trap 'rm -rf "$tmp"' EXIT
  git -C "$tmp" init -q
  default=$(gi ls-remote --symref "$REPO_URL" HEAD 2>/dev/null | ` + DefaultBranchAwk + `)
  [ -n "$default" ] || default=main
  if [ "$head" = "$default" ]; then
    push_report default_branch "$head" "" "The run ended on the default branch $head: nothing is pushed."
    return 0
  fi
  if [ "$head" != "$PUSH_BRANCH" ]; then
    push_report failed "$head" "" "The run ended on another branch than the one it verifies."
    return 0
  fi
  if ! out=$(gi -c safe.directory='*' fetch -q --no-tags "$REPO_DIR" "refs/heads/$PUSH_BRANCH" 2>&1); then
    push_report failed "$PUSH_BRANCH" "" "$out"
    return 0
  fi
  ws=$(gi rev-parse FETCH_HEAD)
  mismatch="tree_mismatch: the tree of the commit is not the merge of expected_head and base."
  if ! gi cat-file -e "$PUSH_EXPECTED_HEAD^{commit}" 2>/dev/null || ! gi cat-file -e "$PUSH_BASE^{commit}" 2>/dev/null ||
    ! want=$(gi merge-tree --write-tree "$PUSH_EXPECTED_HEAD" "$PUSH_BASE" 2>/dev/null) ||
    [ "$(gi rev-parse "$ws^{tree}")" != "$want" ]; then
    push_report failed "$PUSH_BRANCH" "" "$mismatch"
    return 0
  fi
  if gi merge-base --is-ancestor "$PUSH_EXPECTED_HEAD" "$PUSH_BASE"; then
    commit=$PUSH_BASE
  elif gi merge-base --is-ancestor "$PUSH_BASE" "$PUSH_EXPECTED_HEAD"; then
    commit=$PUSH_EXPECTED_HEAD
  else
    commit=$(GIT_AUTHOR_NAME='Susan verification' GIT_COMMITTER_NAME='Susan verification' \
      GIT_AUTHOR_EMAIL=verification@susan.invalid GIT_COMMITTER_EMAIL=verification@susan.invalid \
      GIT_AUTHOR_DATE=$(gi show -s --format=%ad --date=raw "$PUSH_BASE") \
      GIT_COMMITTER_DATE=$(gi show -s --format=%cd --date=raw "$PUSH_BASE") \
      gi commit-tree "$want" -p "$PUSH_EXPECTED_HEAD" -p "$PUSH_BASE" -m "Merge the default branch at base (Susan verification)")
  fi
  remote=$(gi ls-remote "$REPO_URL" "refs/heads/$PUSH_BRANCH" 2>/dev/null | cut -f 1)
  if [ "$remote" = "$commit" ]; then
    push_report unchanged "$PUSH_BRANCH" "$commit" "The branch $PUSH_BRANCH already holds the verified commit: nothing is pushed."
    return 0
  fi
  if out=$(LC_ALL=C gi push --porcelain "$REPO_URL" "$commit:refs/heads/$PUSH_BRANCH" 2>&1); then
    push_report pushed "$PUSH_BRANCH" "$commit" "The verified commit is on $PUSH_BRANCH."
  elif printf '%s\n' "$out" | grep -q '^!'; then
    push_report rejected "$PUSH_BRANCH" "$commit" "$out"
  else
    push_report failed "$PUSH_BRANCH" "$commit" "$out"
  fi
)
push() {
  kill "${sleeper:-}" 2>/dev/null
  if [ -n "${pushed:-}" ]; then return 0; fi
  pushed=1
  if [ "${PUSH_ISOLATED:-}" = 1 ]; then
    push_isolated
    return 0
  fi
  commit=$(g rev-parse HEAD)
  if ! branch=$(g symbolic-ref -q --short HEAD); then
    push_result detached "" "$commit" "The run ended on a detached HEAD: nothing is pushed."
    return 0
  fi
  default=$(g -c ` + CredentialHelper + ` ls-remote --symref "$REPO_URL" HEAD 2>/dev/null | ` + DefaultBranchAwk + `)
  [ -n "$default" ] || default=$(g config nexus.defaultBranch)
  [ -n "$default" ] || default=main
  if [ "$branch" = "$default" ]; then
    push_result default_branch "$branch" "$commit" "The run ended on the default branch $branch: nothing is pushed."
    return 0
  fi
  base=$(g rev-parse -q --verify "refs/remotes/origin/$branch" || g rev-parse -q --verify ` + BaseRef + `)
  if [ "$commit" = "$base" ]; then
    push_result unchanged "$branch" "$commit" "The branch $branch holds no commit the forge lacks: nothing is pushed."
    return 0
  fi
  if out=$(LC_ALL=C g -c core.hooksPath=/dev/null -c ` + CredentialHelper + ` push --porcelain "$REPO_URL" "HEAD:refs/heads/$branch" 2>&1); then
    push_result pushed "$branch" "$commit" "The commits of the run are on $branch."
  elif printf '%s\n' "$out" | grep -q '^!'; then
    push_result rejected "$branch" "$commit" "$out"
  else
    push_result failed "$branch" "$commit" "$out"
  fi
}
push_wait() {
  trap 'push; exit 0' TERM
  while :; do
    if [ -e "$REPO_DIR/` + PushRequestFile + `" ]; then push; fi
    if [ -n "${STOP_FILE:-}" ] && [ -e "$STOP_FILE" ]; then
      push
      exit 0
    fi
    sleep 1 &
    sleeper=$!
    wait "$sleeper"
  done
}`
