// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package repo

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"codeberg.org/mvdkleijn/forgejo-sdk/forgejo/v2"
	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/raohwork/forgejo-mcp/tools"
)

// DeleteRepositoryParams defines the parameters for delete_repository.
type DeleteRepositoryParams struct {
	Owner          string `json:"owner"`
	Repo           string `json:"repo"`
	ConfirmName    string `json:"confirm_name"`
	DryRun         *bool  `json:"dry_run,omitempty"`
	AllowOpenItems bool   `json:"allow_open_items,omitempty"`
}

// DeleteRepositoryImpl implements the delete_repository tool.
//
// The server registers it only when the operator sets
// FORGEJOMCP_ENABLE_DESTRUCTIVE=1 (see cmd/lib.go). The handler and the client's
// transport check the same setting again, so that registering the tool by
// mistake is not enough to make it work.
//
// The checks before the deletion are a snapshot, not a condition Forgejo
// enforces: an issue opened, or a repository renamed and replaced, between the
// last check and the DELETE is not noticed.
type DeleteRepositoryImpl struct {
	Client *tools.Client
	// Log receives one line per attempt and outcome; nil means os.Stderr.
	// Never stdout, which carries the protocol in stdio mode.
	Log io.Writer
}

// Definition describes the `delete_repository` tool.
func (DeleteRepositoryImpl) Definition() *mcp.Tool {
	return &mcp.Tool{
		Name:  "delete_repository",
		Title: "Delete Repository",
		Description: "PERMANENTLY delete a repository with its issues, pull requests, wiki and releases. Forgejo cannot restore it. " +
			"By default this is a dry run that only reports what would be deleted. " +
			"Changes made by others between the checks and the deletion are not noticed. " +
			"Back up the repository first; a clone does not contain issues, pull requests or comments. " + adminNote,
		Annotations: &mcp.ToolAnnotations{DestructiveHint: tools.BoolPtr(true)},
		InputSchema: &jsonschema.Schema{
			Type: "object",
			Properties: map[string]*jsonschema.Schema{
				"owner":            {Type: "string", Description: "Repository owner (username or organization name)"},
				"repo":             {Type: "string", Description: "Repository name"},
				"confirm_name":     {Type: "string", Description: "The full name owner/repo, exactly as Forgejo shows it, including case"},
				"dry_run":          {Type: "boolean", Description: "Defaults to true, which deletes nothing. Only an explicit false deletes the repository"},
				"allow_open_items": {Type: "boolean", Description: "Defaults to false. Must be true to delete a repository with open issues or pull requests"},
			},
			Required:             []string{"owner", "repo", "confirm_name"},
			AdditionalProperties: noExtraFields(),
		},
	}
}

// Handler reports on or deletes the repository.
func (impl DeleteRepositoryImpl) Handler() mcp.ToolHandlerFor[DeleteRepositoryParams, any] {
	return func(ctx context.Context, req *mcp.CallToolRequest, args DeleteRepositoryParams) (*mcp.CallToolResult, any, error) {
		if !tools.DestructiveEnabled() {
			return nil, nil, fmt.Errorf("delete_repository is disabled on this server; nothing was deleted")
		}
		if err := validateRepoRef(args.Owner, args.Repo); err != nil {
			return nil, nil, err
		}
		if args.ConfirmName != args.Owner+"/"+args.Repo {
			return nil, nil, fmt.Errorf("confirm_name does not match owner/repo exactly; nothing was deleted")
		}
		me, resp, err := impl.Client.GetMyUserInfo()
		if err != nil {
			return nil, nil, repoAdminError("look up the token's own account (nothing was deleted)", resp, err, false)
		}
		if me.UserName == "" {
			return nil, nil, fmt.Errorf("the server did not report the token's own account; nothing was deleted")
		}
		r, err := resolveRepo(impl.Client, args.Owner, args.Repo)
		if err != nil {
			return nil, nil, fmt.Errorf("nothing was deleted: %w", err)
		}
		if args.ConfirmName != r.FullName {
			return nil, nil, fmt.Errorf("confirm_name must be %q, including case; nothing was deleted", r.FullName)
		}

		if r.ID < 1 {
			return nil, nil, fmt.Errorf("the server did not report the ID of %s, which is needed to check the deletion; nothing was deleted", r.FullName)
		}

		dryRun := args.DryRun == nil || *args.DryRun
		logf := func(result string) {
			w := impl.Log
			if w == nil {
				w = os.Stderr
			}
			mode := "real"
			if dryRun {
				mode = "dry-run"
			}
			line := fmt.Sprintf("%s delete_repository account=%q repo=%q id=%d mode=%s result=%q",
				time.Now().UTC().Format(time.RFC3339), me.UserName, r.FullName, r.ID, mode, result)
			fmt.Fprintln(w, impl.Client.Redact(line))
		}

		openIssues, openPulls, err := impl.Client.RepoOpenItems(args.Owner, args.Repo)
		if err != nil {
			return nil, nil, fmt.Errorf("could not count open issues and pull requests; nothing was deleted: %w", err)
		}
		blocked := (openIssues > 0 || openPulls > 0) && !args.AllowOpenItems
		if dryRun {
			logf("reported only")
			var b strings.Builder
			fmt.Fprintf(&b, "DRY RUN: nothing was deleted. This would permanently delete %s:\n\n", r.FullName)
			fmt.Fprintf(&b, "- ID: %d\n- Visibility: %s\n- Size: %d KiB\n", r.ID, visibilityOf(r), r.Size)
			fmt.Fprintf(&b, "- Open issues: %d\n- Open pull requests: %d\n- Releases: %d\n- Forks: %d\n", openIssues, openPulls, r.Releases, r.Forks)
			fmt.Fprintf(&b, "- Last update: %s\n\n", r.Updated.UTC().Format(time.RFC3339))
			if blocked {
				b.WriteString("A real call would be REFUSED because of the open items, unless allow_open_items is true.\n")
			} else {
				b.WriteString("A real call (dry_run=false) would be sent to Forgejo.\n")
			}
			b.WriteString("Forgejo cannot restore a deleted repository; back it up first.")
			return textResult(b.String()), nil, nil
		}
		if blocked {
			logf("refused: open items")
			return nil, nil, fmt.Errorf("%s has %d open issues and %d open pull requests; nothing was deleted. Set allow_open_items=true to delete it anyway",
				r.FullName, openIssues, openPulls)
		}

		logf("sending DELETE")
		status, err := impl.Client.DeleteRepository(ctx, args.Owner, args.Repo)
		if err != nil || status != http.StatusNoContent {
			logf(fmt.Sprintf("failed or unconfirmed: HTTP %d", status))
			var resp *forgejo.Response
			if status != 0 {
				resp = &forgejo.Response{Response: &http.Response{StatusCode: status}}
			}
			return nil, nil, repoAdminError("delete repository "+r.FullName, resp, err, true)
		}
		// Look for the ID; the name alone could also be free because of a
		// rename. A 404 shows that this token can no longer see the repository.
		if _, resp, _ = impl.Client.GetRepoByID(r.ID); statusOf(resp) != http.StatusNotFound {
			logf(fmt.Sprintf("unconfirmed: read-back HTTP %d", statusOf(resp)))
			return nil, nil, fmt.Errorf("Forgejo accepted the deletion of %s, but it is UNCONFIRMED: reading ID %d back returned HTTP %d instead of 404",
				r.FullName, r.ID, statusOf(resp))
		}
		logf("deleted")
		return textResult(fmt.Sprintf("Deleted repository %s: Forgejo accepted the deletion, and ID %d is no longer visible to this token. This cannot be undone.", r.FullName, r.ID)), nil, nil
	}
}
