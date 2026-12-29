// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.
//
// Copyright © 2025 Ronmi Ren <ronmi.ren@gmail.com>

package help

// This file holds the curated half of the help output: the domain groupings
// and the narrative sections that cannot be derived from tool schemas.
//
// The tool inventory itself is generated (see help.go), so adding a tool never
// requires touching this file. Adding a whole new tool *package* does: give it
// a domain entry here, otherwise its tools are listed under "Other".

// domain describes one grouping of tools in the help output.
type domain struct {
	// key is the implementation package name, matching
	// tools.RegisteredTool.Domain.
	key string
	// topic is the value a caller passes as help's topic parameter.
	topic string
	// title is the human-readable heading.
	title string
	// summary is a one-paragraph description of what the domain covers.
	summary string
	// notes holds domain-specific gotchas, shown only on the drill-down.
	notes string
}

// domainOrder lists the domains in the order they appear in the overview,
// most commonly used first.
var domainOrder = []domain{
	{
		key:     "issue",
		topic:   "issues",
		title:   "Issues",
		summary: "Create, read, edit and comment on issues; manage issue labels, attachments and dependencies.",
		notes: "Issues are addressed by `index`, the per-repository issue number shown in the UI — not a database ID.\n\n" +
			"Label operations on issues take label **IDs**, not names. Resolve names with `list_repo_labels` first. " +
			"By contrast `list_repo_issues` filters by label **names**. See the ID conventions section of the overview.\n\n" +
			"Pull requests are issues in Forgejo's data model, so `create_issue_comment` also comments on a pull request " +
			"when given the PR's `index`.\n",
	},
	{
		key:     "pullreq",
		topic:   "pull_requests",
		title:   "Pull requests",
		summary: "List, inspect, create, review and merge pull requests, including file lists and raw diffs.",
		notes: "Pull requests use `index` (the per-repository number) like issues, except `get_ci_status`, which names the " +
			"same value `pull_number` because it also accepts a plain `ref`.\n\n" +
			"To leave review feedback use `create_pull_request_review`; `reply_to_review_comment` answers an existing review " +
			"comment by its `comment_id`. A general, non-review comment is `create_issue_comment` with the PR index.\n",
	},
	{
		key:     "repo",
		topic:   "repository",
		title:   "Repository",
		summary: "Search and inspect repositories, browse and write file contents, commits, branches and tags, and read or write commit statuses, manage SSH deploy keys, create repositories and manage collaborators.",
		notes: "`get_ci_status` lives here rather than under actions because it answers the cross-cutting question " +
			"\"is this ref green?\" by merging commit statuses with Actions jobs.\n\n" +
			"File writing takes **plain text**, never base64: `create_file`, `update_file`, `delete_file` and " +
			"`push_files` encode the content for you.\n\n" +
			"`update_file` and `delete_file` need the file's current blob `sha`, which `get_file_contents` reports. " +
			"A stale sha is rejected, so read immediately before writing.\n\n" +
			"Use `push_files` when one logical change touches several files: it lands them in a single atomic commit. " +
			"Every write tool also accepts `new_branch`, which branches off `branch` first, so a change can be prepared " +
			"for a pull request without touching the base branch.\n\n" +
			"Branch protection rules (`list_branch_protections` … `delete_branch_protection`) and `edit_repository` need a token " +
			"with **repository admin** rights; without it Forgejo answers 403. Rules are addressed by `name`, the branch name or " +
			"glob pattern they protect. Required checks are matched against the exact contexts CI reports, so read them from " +
			"`get_ci_status` before writing `status_check_contexts`.\n\n" +
			"Deploy keys (`list_deploy_keys`, `get_deploy_key`, `add_deploy_key`, `delete_deploy_key`) all need **repository admin** " +
			"rights, including the read-only list and get. `add_deploy_key` creates a **read-only** key unless `read_only` is " +
			"explicitly `false`, and accepts only PUBLIC key text. A write key can push; where a branch protection rule has " +
			"`push_whitelist_deploy_keys` on, it may push even to a protected branch. A client can hide the write tools " +
			"(`add_deploy_key`, `delete_deploy_key`) with its own tool filter; this server has no read-only mode.\n\n" +
			"`create_repository` creates in the token's own account, or in an organization given as `owner`; it cannot create under " +
			"another user. Repositories are **private** unless `private` is explicitly `false`.\n\n" +
			"Collaborators are users added directly to a repository. `add_collaborator` and `remove_collaborator` need " +
			"**repository admin** rights. `get_collaborator_permission` reports the **effective** access, which can also come from " +
			"a team, ownership, site admin rights or public visibility.\n\n" +
			"Repository deletion is off by default: `delete_repository` exists only when the server operator enables it.\n",
	},
	{
		key:     "label",
		topic:   "labels",
		title:   "Labels",
		summary: "Repository-level label management: list, create, edit and delete label definitions.",
		notes: "Labels are addressed by numeric `id`. `list_repo_labels` is the only way to map a label name to its ID, and " +
			"is a prerequisite for `add_issue_labels` and `replace_issue_labels`.\n",
	},
	{
		key:     "milestone",
		topic:   "milestones",
		title:   "Milestones",
		summary: "Repository milestone management: list, create, edit and delete milestones.",
		notes:   "Milestones are addressed by numeric `id`, not by title.\n",
	},
	{
		key:     "release",
		topic:   "releases",
		title:   "Releases",
		summary: "Manage releases and their attachments.",
		notes: "Releases are addressed by numeric `id`; attachments by `attachment_id`. Uploading a new attachment is not " +
			"supported yet — existing attachments can be listed, renamed and deleted.\n",
	},
	{
		key:     "action",
		topic:   "actions",
		title:   "Actions (CI/CD)",
		summary: "Inspect Forgejo Actions: workflow runs, the jobs inside a run, and raw job logs.",
		notes: "The drill-down path is `list_action_runs` → `list_action_run_jobs` (needs `run_id`) → " +
			"`get_action_job_logs` (needs `job_id`). Both IDs are database IDs returned by the previous call; " +
			"neither is a run \"number\".\n\n" +
			"`get_action_job_logs` requires a Forgejo version exposing the job logs endpoint (verified on v16.0.1+); " +
			"older servers return 404.\n\n" +
			"`list_action_tasks` is the older task-level view; prefer the runs API for anything new.\n",
	},
	{
		key:     "wiki",
		topic:   "wiki",
		title:   "Wiki",
		summary: "Read, create, edit, delete and list wiki pages.",
		notes:   "Wiki pages are addressed by page name; the server falls back to the slug when a title lookup misses.\n",
	},
	{
		key:     "help",
		topic:   "help",
		title:   "Help",
		summary: "This tool. Describes the server without touching the Forgejo API.",
	},
}

// domainByKey indexes domainOrder by implementation package name.
var domainByKey = func() map[string]domain {
	out := make(map[string]domain, len(domainOrder))
	for _, d := range domainOrder {
		out[d.key] = d
	}
	return out
}()

// domainByTopic indexes domainOrder by the topic string callers pass in. It
// accepts a few obvious aliases so a reasonable guess ("pr", "issue", "ci")
// resolves instead of failing.
var domainByTopic = func() map[string]domain {
	out := make(map[string]domain, len(domainOrder)*2)
	for _, d := range domainOrder {
		out[d.topic] = d
		out[d.key] = d
	}

	aliases := map[string]string{
		"issue":         "issues",
		"pull_request":  "pull_requests",
		"pullrequest":   "pull_requests",
		"pullrequests":  "pull_requests",
		"pr":            "pull_requests",
		"prs":           "pull_requests",
		"review":        "pull_requests",
		"reviews":       "pull_requests",
		"repo":          "repository",
		"repositories":  "repository",
		"label":         "labels",
		"milestone":     "milestones",
		"release":       "releases",
		"action":        "actions",
		"ci":            "actions",
		"cd":            "actions",
		"workflow":      "actions",
		"workflows":     "actions",
		"comment":       "issues",
		"comments":      "issues",
		"attachment":    "issues",
		"attachments":   "issues",
		"dependency":    "issues",
		"dependencies":  "issues",
		"branch":        "repository",
		"branches":      "repository",
		"tag":           "repository",
		"tags":          "repository",
		"commit":        "repository",
		"commits":       "repository",
		"file":          "repository",
		"files":         "repository",
		"content":       "repository",
		"contents":      "repository",
		"status":        "repository",
		"deploy_key":    "repository",
		"deploy_keys":   "repository",
		"key":           "repository",
		"keys":          "repository",
		"protection":    "repository",
		"protections":   "repository",
		"settings":      "repository",
		"collaborator":  "repository",
		"collaborators": "repository",
		"access":        "repository",
		"merge":         "pull_requests",
	}
	for alias, target := range aliases {
		if d, ok := out[target]; ok {
			out[alias] = d
		}
	}

	return out
}()

// lookupDomain resolves a normalized topic to a domain.
func lookupDomain(topic string) (domain, bool) {
	d, ok := domainByTopic[topic]
	return d, ok
}

// domainTopics lists the canonical topic strings, in overview order.
func domainTopics() []string {
	out := make([]string, 0, len(domainOrder))
	for _, d := range domainOrder {
		out = append(out, d.topic)
	}
	return out
}

// idConventions explains how this server names identifiers. Getting this wrong
// is the single most common source of failed calls, so it leads the curated
// sections.
const idConventions = "## ID conventions\n\n" +
	"- `index` — the per-repository **issue or pull request number**, the one shown in the web UI. Never a database ID.\n" +
	"- `pull_number` — same value as `index`, used only by `get_ci_status`, which also accepts a `ref`.\n" +
	"- `id` — a **database ID**, used for labels, milestones, releases and deploy keys. Obtain it from the matching `list_*` tool.\n" +
	"- `comment_id`, `release_id`, `attachment_id`, `run_id`, `job_id` — database IDs, likewise returned by a list call.\n" +
	"- `ref` / `sha` — a branch name, tag or commit SHA.\n\n" +
	"### The label gotcha\n\n" +
	"Label tools mix names and IDs, deliberately following the underlying Forgejo API:\n\n" +
	"- `add_issue_labels` and `replace_issue_labels` take label **IDs** (`labels`: integer array)\n" +
	"- `remove_issue_label` takes a single label **ID** (`label`)\n" +
	"- `list_repo_issues` filters by label **names** (`labels`: comma-separated string)\n\n" +
	"So labelling an issue by name is always two calls: `list_repo_labels` to map names to IDs, then `add_issue_labels`.\n\n"

// workflows lists the multi-tool sequences that solve the common tasks. These
// exist because the individual tool descriptions cannot express ordering.
const workflows = "## Common workflows\n\n" +
	"### Triage a CI failure\n\n" +
	"1. `get_ci_status` with `pull_number` (or `ref`) — one rolled-up answer; failing Actions jobs come back with their `run_id` and `job_id`\n" +
	"2. `get_action_job_logs` with the failing `job_id` — raw log including the stack trace\n" +
	"3. `create_issue_comment` with the PR `index` — report the finding\n\n" +
	"If `get_ci_status` is unavailable, the long way is `list_action_runs` → `list_action_run_jobs` → `get_action_job_logs`.\n\n" +
	"### Review a pull request\n\n" +
	"1. `list_pull_requests` — find the `index`\n" +
	"2. `get_pull_request` — metadata, and `get_pull_request_files` or `get_pull_request_diff` for the changes\n" +
	"3. `create_pull_request_review` — submit the review (approve, request changes, or comment)\n" +
	"4. `reply_to_review_comment` — answer an existing review comment by `comment_id`\n\n" +
	"### Triage an issue\n\n" +
	"1. `list_repo_issues` — filter by state, label names, assignee or milestone\n" +
	"2. `list_repo_labels` — map the label names you want to their IDs\n" +
	"3. `add_issue_labels` — apply them by ID\n" +
	"4. `edit_issue` — set milestone, assignees or state\n\n" +
	"### Land a change\n\n" +
	"1. `create_branch` — branch off the base (or pass `new_branch` to the first write and skip this step)\n" +
	"2. `create_file`, `update_file`, `delete_file`, or `push_files` for a multi-file atomic commit — " +
	"`update_file` and `delete_file` need the blob `sha` from `get_file_contents`\n" +
	"3. `create_pull_request` — open the PR\n" +
	"4. `get_ci_status` — wait for green\n" +
	"5. `merge_pull_request` — the merge method parameter is `style`, not `do` or `merge_method`\n\n" +
	"### Merge into a protected branch\n\n" +
	"When direct pushes are disabled, merging a PR is the only way to update the branch:\n\n" +
	"1. `get_ci_status` with `pull_number` — confirm the required checks are green\n" +
	"2. `merge_pull_request` — pass `head_commit_id` to refuse the merge if the PR moved since you checked; " +
	"or pass `merge_when_checks_succeed=true` to let Forgejo merge once the checks pass (`cancel_auto_merge` calls it off)\n" +
	"3. A refusal comes back as an error carrying Forgejo's reason (failing checks, missing approvals, conflicts, " +
	"a style the repository does not allow) — fix that, do not retry blindly\n\n" +
	"### Protect a branch\n\n" +
	"1. `get_ci_status` on a recent ref — copy the exact check contexts\n" +
	"2. `create_branch_protection` with `rule_name`, `status_check_contexts` and, to stop direct pushes, no `enable_push` " +
	"(it defaults to disabled)\n" +
	"3. `edit_repository` with `default_branch` so new pull requests target the right branch\n\n" +
	"### Give a host read access to a private repository\n\n" +
	"1. On the host, generate a key pair (`ssh-keygen -t ed25519`); the private key never leaves the host\n" +
	"2. `add_deploy_key` with the contents of the `.pub` file as `key`; leave `read_only` unset so the key cannot push\n" +
	"3. `list_deploy_keys` — confirm the fingerprint matches `ssh-keygen -lf`\n" +
	"4. Later, `delete_deploy_key` with the `id` to revoke the access\n\n" +
	"### Create a repo and give a user access\n\n" +
	"1. `create_repository` with `name` — private unless you say otherwise; the result shows the full name and clone URLs\n" +
	"2. `add_collaborator` with `collaborator` and `permission` (`write` to push; `admin` only when really needed)\n" +
	"3. `get_collaborator_permission` — confirm the access\n" +
	"4. Later, `remove_collaborator` to revoke it\n\n"

// paginationNotes documents the pagination convention shared by every list
// tool.
const paginationNotes = "## Pagination\n\n" +
	"List tools take `page` (1-based, defaults to 1) and `limit` (defaults to 20, capped at 50). There is no cursor and no " +
	"next-page token: request page 2 when a full page comes back. The REST names `per_page` and `page_size` are rejected — " +
	"the parameter is `limit`.\n\n" +
	"An unknown parameter name is rejected before the call reaches the handler; the error names the accepted fields and, " +
	"where possible, suggests the right one.\n\n"

// versionGates records the tools that depend on a recent Forgejo release, so
// an agent can tell a capability gap from a bug.
const versionGates = "## Version-gated tools\n\n" +
	"This server is developed against Forgejo v16.0.1. Against older servers:\n\n" +
	"- `get_action_job_logs` — needs the Actions job logs endpoint (verified on v16.0.1+); older servers return **404**\n" +
	"- `list_action_runs`, `get_action_run`, `list_action_run_jobs` — need the modern Actions runs API (Forgejo v16+)\n" +
	"- `get_ci_status` — degrades gracefully: without the runs API it still reports commit statuses\n\n" +
	"Gitea older than 1.12 is not supported; Forgejo is recommended. On such a server `create_file`, `update_file` and " +
	"`delete_file` need an explicit `branch`. Some other tools need a newer Gitea, for example 1.14 for reading pull requests, and " +
	"otherwise fail with \"server too old\".\n\n" +
	"A 404 from the Actions tools above means the server is too old, not that the run or job is missing.\n\n"

// knownGaps names the operations this server does not implement, so an agent
// stops looking instead of guessing at tool names.
const knownGaps = "## Known gaps\n\n" +
	"Not implemented — do not go looking for a tool:\n\n" +
	"- Editing an existing pull request (title, body, base branch)\n" +
	"- Uploading new issue or release attachments (listing, renaming and deleting work)\n" +
	"- Deleting branches\n" +
	"- Dispatching, re-running or cancelling Actions runs\n" +
	"- Repository forking, renaming and transfer; webhooks and topics\n" +
	"- Repository deletion is off by default. If `delete_repository` is not listed, either the server operator has not " +
	"enabled it or your MCP client hides it with a tool filter. Do not look for another way: no other tool can delete a repository\n\n"

// toolNotes holds per-tool warnings that belong in help rather than in the
// tool description itself, either because they reference another tool or
// because they are only relevant once a caller is already using the tool.
var toolNotes = map[string]string{
	"add_issue_labels": "`labels` is an array of label **IDs**, not names. Call `list_repo_labels` first to translate.",
	"replace_issue_labels": "`labels` is an array of label **IDs**, not names, and replaces the full set. " +
		"Pass an empty array to clear all labels.",
	"remove_issue_label": "`label` is the label **ID**, not its name.",
	"list_repo_issues": "Filters by label **names** here, unlike the issue label tools which use IDs. " +
		"Returns pull requests as well, since Forgejo models them as issues.",
	"merge_pull_request": "The merge method parameter is `style`. The REST spellings `do` and `merge_method` are rejected. " +
		"A refused merge is a tool error with Forgejo's reason; a scheduled auto-merge and an immediate merge are reported distinctly.",
	"create_branch_protection": "Unset options take Forgejo's defaults, so omitting `enable_push` disables direct pushes. " +
		"Giving `status_check_contexts` switches on `enable_status_check` unless you set it explicitly.",
	"edit_branch_protection": "Only the options you pass change. A list option replaces the whole list; pass `[]` to clear it.",
	"add_deploy_key": "Pass the PUBLIC key (the .pub file), one line; a private key is rejected and should be treated as exposed. " +
		"`read_only` defaults to true; `false` creates a key that can push. Needs repository admin rights.",
	"delete_deploy_key": "Revokes the host's access to this repository. The key is looked up first, so an unknown `id` is an error and nothing is deleted. " +
		"A key registered on several repositories stays on the others.",
	"create_repository": "Creates in the token's own account unless `owner` names an organization. Private unless `private` is `false`. " +
		"Leave `auto_init` off when you will push existing code; `gitignores`, `license` and `readme` are template names and need it on. " +
		"If the outcome is unclear, check with `get_repository` before trying again.",
	"add_collaborator": "`permission` is required: `read`, `write` or `admin`. Also changes the access of an existing collaborator. " +
		"The direct setting is always sent, even if a team already gives that access; Forgejo cannot report the setting itself. " +
		"`admin` can change settings, collaborators and branch protection rules.",
	"remove_collaborator": "Removes only the direct grant. Access through a team or a public repository stays and is reported.",
	"get_collaborator_permission": "The access shown is the effective one from any source, not the collaborator setting itself. " +
		"Other users' access is visible to repository admins only.",
	"list_collaborators": "Lists direct collaborators only, without access levels; the owner and team members are not included.",
	"delete_repository": "Permanent: Forgejo cannot restore a deleted repository. A dry run unless `dry_run` is `false`. " +
		"Before a real run, take a mirror clone of the repository and its wiki, copy LFS objects and release files, and confirm a " +
		"current instance backup; a clone does not contain issues, pull requests or comments. " +
		"The checks are a snapshot: changes others make before the deletion are not noticed.",
	"edit_repository": "Only the options you pass change. Changing `default_branch` only changes which branch new pull requests target.",
	"get_action_job_logs": "Requires Forgejo v16.0.1 or newer; older servers return 404. " +
		"`job_id` comes from `list_action_run_jobs` or from a failing check reported by `get_ci_status`.",
	"list_action_run_jobs": "`run_id` is the database ID from `list_action_runs`, not a run number.",
	"get_ci_status": "Prefer this over merging `get_commit_status` and the Actions jobs by hand. " +
		"Supply either `pull_number` or `ref`; `pull_number` wins when both are given.",
	"create_issue_comment": "Also comments on a pull request: pass the PR's `index`. " +
		"For review feedback use `create_pull_request_review` instead.",
	"get_file_contents": "The `sha` it reports is the blob sha `update_file` and `delete_file` require. " +
		"Content is decoded for you, and large files are truncated.",
	"create_file": "`content` is plain text, not base64. Fails when the path already exists — use `update_file` then.",
	"update_file": "Replaces the whole file. Needs the current blob `sha` from `get_file_contents`; a stale sha is rejected. " +
		"`from_path` moves or renames a file in the same commit.",
	"delete_file": "Needs the current blob `sha` from `get_file_contents`.",
	"push_files": "One atomic commit for several files. Each entry needs an `operation` " +
		"(`create`, `update` or `delete`) and a `path`; `update` and `delete` also need the blob `sha`.",
}
