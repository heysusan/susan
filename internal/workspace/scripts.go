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
const PushFunctions = `g() { git -C "$REPO_DIR" -c safe.directory='*' "$@"; }
push_result() {
  printf 'status=%s\nbranch=%s\ncommit=%s\nmessage=%s\n' "$1" "$2" "$3" "$(printf '%s' "$4" | tail -n 5 | tr '\n' ' ')" >"$REPO_DIR/` + PushResultFile + `.tmp"
  chmod 644 "$REPO_DIR/` + PushResultFile + `.tmp"
  mv "$REPO_DIR/` + PushResultFile + `.tmp" "$REPO_DIR/` + PushResultFile + `"
  printf 'push: %s %s %s %s\n' "$1" "$2" "$3" "$4"
}
push() {
  kill "${sleeper:-}" 2>/dev/null
  if [ -n "${pushed:-}" ]; then return 0; fi
  pushed=1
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
