package forgejo

import (
	"context"
	"net/http"
	"net/url"
	"slices"

	"github.com/gplanchat/susan/internal/operator/application"
)

// Observations of task 1.1 (change feat-factory-brain-emergence), made on 2026-12-16 against a local Forgejo 17.0.1
// (GET /api/v1/version: {"version":"17.0.1+gitea-1.22.0"}, image codeberg.org/forgejo/forgejo:17.0.1). Accounts: an
// admin (site administrator and owner of the scratch repository), nexus-park (collaborator with write access, token of
// scope write:repository, standing for the project token nexus-<project>) and nexus-gate (token of scope
// write:repository only). Bodies are quoted as the forge sent them; "url" is always the swagger link and is left out.
//
// API description (GET /swagger.v1.json)
//   - CreateBranchProtectionOption and EditBranchProtectionOption hold "apply_to_admins" (boolean), the field that
//     applies the protection to administrators. Neither holds "block_admin_merge_override".
//   - EditBranchProtectionOption has no "rule_name"; a PATCH body that carries it gets 200 and the field is ignored.
//
// PUT /repos/{owner}/{repo}/collaborators/nexus-gate, admin token, no body: 204, empty body. GET .../permission then
// reads {"permission":"write"}.
//
// ProtectBranch on main
//   - GET /repos/{owner}/{repo}/branch_protections/main, absent: 404 {"message":"The target couldn't be found.",
//     "errors":[]}.
//   - POST /repos/{owner}/{repo}/branch_protections {"rule_name":"main","enable_push":true,"enable_push_whitelist":true,
//     "push_whitelist_usernames":[],"enable_merge_whitelist":true,"merge_whitelist_usernames":["nexus-gate"],
//     "block_on_outdated_branch":false,"apply_to_admins":true}: 201 with the whole protection: "branch_name":"main",
//     "rule_name":"main", the values sent, "push_whitelist_teams":[], "merge_whitelist_teams":[],
//     "status_check_contexts":null, "approvals_whitelist_username":[], "protected_file_patterns":"", created_at and
//     updated_at.
//   - GET .../branch_protections/main, present: 200 with the same body. A second ProtectBranch with the same values
//     therefore compares push_whitelist_usernames, merge_whitelist_usernames, enable_push, enable_push_whitelist,
//     enable_merge_whitelist, block_on_outdated_branch and apply_to_admins, and writes nothing.
//   - PATCH .../branch_protections/main with the same body and merge_whitelist_usernames ["nexus-park"]: 200 with the
//     whole protection, updated_at changed; a PATCH back to ["nexus-gate"]: 200.
//
// GET /repos/{owner}/{repo}: 200, "default_branch":"main".
//
// Pushes to main once protected (HTTP, git 2.x), each with exit status 1 and this output:
//   remote: Forgejo: Not allowed to push to protected branch main
//    ! [remote rejected] main -> main (pre-receive hook declined)
//   - git push of nexus-park; git push --force of nexus-park; git push of the admin; git push of nexus-gate.
//
// POST /repos/{owner}/{repo}/pulls/{n}/merge {"Do":"fast-forward-only","head_commit_id":<head>,...}
//   - Admin token: 405 {"message":"User not allowed to merge PR"}; the same with "force_merge":true.
//   - nexus-park token: 405 {"message":"User not allowed to merge PR"}.
//   - nexus-gate token (write:repository), "delete_branch_after_merge":true, head branch docs/propose-export-csv one
//     commit ahead of main: 200, empty body. main is then at the head; GET /pulls/{n} reads "merged":true,
//     "state":"closed", merge_commit_sha equal to the head, merged_by nexus-gate; GET /branches/docs%2Fpropose-export-csv
//     answers 404 {"message":"The target couldn't be found.","errors":["branch does not exist [name:
//     docs/propose-export-csv]"]}: the merge of nexus-gate deletes the head branch.
//
// Limit: apply_to_admins blocks the pushes and the merges of an administrator, not its right to change the protection.
// DELETE .../branch_protections/main answers 204 with the admin token, and 403 {"message":"user should be an owner or a
// collaborator with admin write of a repository"} with the token of nexus-gate.
//
// GET /repos/{owner}/{repo}/compare/{base}...{head}, scratch branch cut before two commits of main, changing 60 files
// in one commit (57 added, .awf/old.yaml renamed to .awf/renamed.yaml, .awf/gone.yaml deleted,
// .awf/languages.yaml modified)
//   - 200 with exactly three keys: "commits", "files", "total_commits". No field holds the merge base. The pull request
//     of the same branch carries it: POST and GET /repos/{owner}/{repo}/pulls/{n} read "merge_base":<sha>. Each entry
//     of "commits" lists its "parents".
//   - "files" holds the files of the commits between the merge base and the head (main...branch and
//     <merge base>...branch give the same 61 entries); the files that main changed after the cut are not listed.
//   - A file entry has two fields only: "filename" and "status" ("added", "modified", "removed"). There is no
//     previous_filename: the rename reads {"filename":".awf/renamed.yaml","status":"added"} and
//     {"filename":".awf/old.yaml","status":"removed"}, so both names are listed. The deleted file reads "removed".
//   - "files" is built commit by commit, not from the diff of the merge base and the head: a branch that changes
//     src/f2.txt in one commit and restores it in the next lists {"filename":"src/f2.txt","status":"modified"} twice.
//   - No paging: "page" and "limit" are ignored, and the API description lists only "verification" and
//     "files" as query parameters. "files=false" gives "files":[]. No cap seen: a branch of 63 commits and 1262 files
//     gives 63 commits and 1262 entries, one of 300 commits gives 300 commits.

// protection holds the fields of a branch protection that the gate sets, as Forgejo reads and writes them.
type protection struct {
	RuleName             string   `json:"rule_name,omitempty"`
	EnablePush           bool     `json:"enable_push"`
	EnablePushWhitelist  bool     `json:"enable_push_whitelist"`
	PushWhitelist        []string `json:"push_whitelist_usernames"`
	EnableMergeWhitelist bool     `json:"enable_merge_whitelist"`
	MergeWhitelist       []string `json:"merge_whitelist_usernames"`
	BlockOnOutdated      bool     `json:"block_on_outdated_branch"`
	ApplyToAdmins        bool     `json:"apply_to_admins"`
}

func (p protection) same(o protection) bool {
	return p.EnablePush == o.EnablePush && p.EnablePushWhitelist == o.EnablePushWhitelist &&
		slices.Equal(p.PushWhitelist, o.PushWhitelist) && p.EnableMergeWhitelist == o.EnableMergeWhitelist &&
		slices.Equal(p.MergeWhitelist, o.MergeWhitelist) && p.BlockOnOutdated == o.BlockOnOutdated &&
		p.ApplyToAdmins == o.ApplyToAdmins
}

// ProtectBranch protects branch of the repository "owner/name": push allow-list empty, merge allow-list merger alone,
// applied to administrators. It writes nothing when the protection already holds these values.
func (a *Admin) ProtectBranch(ctx context.Context, repository, branch, merger string) error {
	want := protection{
		RuleName: branch, EnablePush: true, EnablePushWhitelist: true, PushWhitelist: []string{},
		EnableMergeWhitelist: true, MergeWhitelist: []string{merger}, ApplyToAdmins: true,
	}
	path := "/repos/" + escapeRepository(repository) + "/branch_protections"
	var got protection
	status, err := a.call(ctx, "protection", http.MethodGet, path+"/"+url.PathEscape(branch), nil, &got)
	if err == nil && status == http.StatusNotFound {
		status, err = a.call(ctx, "protection", http.MethodPost, path, want, nil)
		return expect("protection", status, err, http.StatusCreated)
	}
	if err := expect("protection", status, err, http.StatusOK); err != nil {
		return err
	}
	if got.same(want) {
		return nil
	}
	status, err = a.call(ctx, "protection", http.MethodPatch, path+"/"+url.PathEscape(branch), want, nil)
	return expect("protection", status, err, http.StatusOK)
}

// DefaultBranch reads default_branch of the repository "owner/name" with the admin token. A repository the forge does
// not hold (404), or one without a default branch, gives DefaultBranchMissingError.
func (a *Admin) DefaultBranch(ctx context.Context, repository string) (string, error) {
	var repo struct {
		DefaultBranch string `json:"default_branch"`
	}
	status, err := a.call(ctx, "repository", http.MethodGet, "/repos/"+escapeRepository(repository), nil, &repo)
	if err == nil && status == http.StatusNotFound {
		return "", &application.DefaultBranchMissingError{Repository: repository}
	}
	if err := expect("repository", status, err, http.StatusOK); err != nil {
		return "", err
	}
	if repo.DefaultBranch == "" {
		return "", &application.DefaultBranchMissingError{Repository: repository}
	}
	return repo.DefaultBranch, nil
}
