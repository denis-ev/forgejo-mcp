// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package repo

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"codeberg.org/mvdkleijn/forgejo-sdk/forgejo/v2"
	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/raohwork/forgejo-mcp/tools"
)

const defaultCollaboratorLimit = 20

func collaboratorProps() map[string]*jsonschema.Schema {
	return map[string]*jsonschema.Schema{
		"owner":        {Type: "string", Description: "Repository owner (username or organization name)"},
		"repo":         {Type: "string", Description: "Repository name"},
		"collaborator": {Type: "string", Description: "Username of the collaborator"},
	}
}

// ---- list_collaborators ----

// ListCollaboratorsParams defines the parameters for list_collaborators.
type ListCollaboratorsParams struct {
	Owner string `json:"owner"`
	Repo  string `json:"repo"`
	Page  int    `json:"page,omitempty"`
	Limit int    `json:"limit,omitempty"`
}

// ListCollaboratorsImpl implements the read-only list_collaborators tool.
type ListCollaboratorsImpl struct {
	Client *tools.Client
}

// Definition describes the `list_collaborators` tool.
func (ListCollaboratorsImpl) Definition() *mcp.Tool {
	return &mcp.Tool{
		Name:  "list_collaborators",
		Title: "List Collaborators",
		Description: "List the users added directly to a repository. The owner and members of organization teams are not included, " +
			"and access levels are not returned; use get_collaborator_permission for one user.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true},
		InputSchema: &jsonschema.Schema{
			Type: "object",
			Properties: map[string]*jsonschema.Schema{
				"owner": {Type: "string", Description: "Repository owner (username or organization name)"},
				"repo":  {Type: "string", Description: "Repository name"},
				"page":  {Type: "integer", Description: "Page number (optional, defaults to 1)", Minimum: ptrFloat(1)},
				"limit": {Type: "integer", Description: "Number of users per page (optional, defaults to 20, max 50)", Minimum: ptrFloat(1), Maximum: ptrFloat(50)},
			},
			Required:             []string{"owner", "repo"},
			AdditionalProperties: noExtraFields(),
		},
	}
}

// Handler lists the collaborators.
func (impl ListCollaboratorsImpl) Handler() mcp.ToolHandlerFor[ListCollaboratorsParams, any] {
	return func(ctx context.Context, req *mcp.CallToolRequest, args ListCollaboratorsParams) (*mcp.CallToolResult, any, error) {
		if err := validateRepoRef(args.Owner, args.Repo); err != nil {
			return nil, nil, err
		}
		opt := forgejo.ListCollaboratorsOptions{}
		opt.Page = args.Page
		opt.PageSize = defaultCollaboratorLimit
		if args.Limit > 0 {
			opt.PageSize = args.Limit
		}
		users, resp, err := impl.Client.ListCollaborators(args.Owner, args.Repo, opt)
		if err != nil {
			return nil, nil, repoAdminError("list collaborators", resp, err, false)
		}
		total := len(users)
		if resp != nil && resp.Response != nil {
			if n, terr := strconv.Atoi(resp.Header.Get("X-Total-Count")); terr == nil {
				total = n
			}
		}

		const note = "The owner and members of organization teams are not listed. Access levels: get_collaborator_permission."
		if len(users) == 0 {
			if total > 0 {
				return textResult(fmt.Sprintf("No collaborators on this page of %s/%s; there are %d in total.", args.Owner, args.Repo, total)), nil, nil
			}
			return textResult(fmt.Sprintf("No direct collaborators in %s/%s. %s", args.Owner, args.Repo, note)), nil, nil
		}
		var b strings.Builder
		fmt.Fprintf(&b, "Found %d direct collaborators in %s/%s\n", len(users), args.Owner, args.Repo)
		for _, u := range users {
			fmt.Fprintf(&b, "- %s\n", u.UserName)
		}
		if total > len(users) {
			fmt.Fprintf(&b, "\nShowing %d of %d; request further pages with `page`.\n", len(users), total)
		}
		b.WriteString("\n" + note)
		return textResult(b.String()), nil, nil
	}
}

// ---- get_collaborator_permission ----

// CollaboratorParams identifies one user on one repository.
type CollaboratorParams struct {
	Owner        string `json:"owner"`
	Repo         string `json:"repo"`
	Collaborator string `json:"collaborator"`
}

// GetCollaboratorPermissionImpl implements the read-only
// get_collaborator_permission tool.
type GetCollaboratorPermissionImpl struct {
	Client *tools.Client
}

// Definition describes the `get_collaborator_permission` tool.
func (GetCollaboratorPermissionImpl) Definition() *mcp.Tool {
	return &mcp.Tool{
		Name:  "get_collaborator_permission",
		Title: "Get Collaborator Permission",
		Description: "Tell whether a user is a direct collaborator of a repository, and which effective access they have from any source " +
			"(collaborator setting, team, ownership, site admin, public visibility). Only repository admins can see other users' access.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true},
		InputSchema: &jsonschema.Schema{
			Type:                 "object",
			Properties:           collaboratorProps(),
			Required:             []string{"owner", "repo", "collaborator"},
			AdditionalProperties: noExtraFields(),
		},
	}
}

// Handler reads both endpoints. The repository is looked up first because a
// 404 from the collaborator check otherwise means either "not a collaborator"
// or "no such repository".
func (impl GetCollaboratorPermissionImpl) Handler() mcp.ToolHandlerFor[CollaboratorParams, any] {
	return func(ctx context.Context, req *mcp.CallToolRequest, args CollaboratorParams) (*mcp.CallToolResult, any, error) {
		if err := tools.ValidateName("collaborator", args.Collaborator); err != nil {
			return nil, nil, err
		}
		if _, err := resolveRepo(impl.Client, args.Owner, args.Repo); err != nil {
			return nil, nil, err
		}
		direct, err := isCollaborator(impl.Client, args.Owner, args.Repo, args.Collaborator)
		if err != nil {
			return nil, nil, err
		}
		answer := "no"
		if direct {
			answer = "yes"
		}
		out := fmt.Sprintf("%s on %s/%s\n- Direct collaborator: %s\n", args.Collaborator, args.Owner, args.Repo, answer)

		access, resp, err := effectiveAccess(impl.Client, args.Owner, args.Repo, args.Collaborator)
		switch {
		case err == nil:
			out += fmt.Sprintf("- Effective access, from any source: %s", access)
		case statusOf(resp) == http.StatusForbidden:
			out += "- Effective access: not visible; only repository admins can see other users' access"
		default:
			return nil, nil, err
		}
		return textResult(out), nil, nil
	}
}

// ---- add_collaborator ----

// AddCollaboratorParams defines the parameters for add_collaborator.
type AddCollaboratorParams struct {
	Owner        string `json:"owner"`
	Repo         string `json:"repo"`
	Collaborator string `json:"collaborator"`
	Permission   string `json:"permission"`
}

// AddCollaboratorImpl implements the add_collaborator tool.
type AddCollaboratorImpl struct {
	Client *tools.Client
}

// Definition describes the `add_collaborator` tool.
func (AddCollaboratorImpl) Definition() *mcp.Tool {
	props := collaboratorProps()
	props["permission"] = &jsonschema.Schema{
		Type:        "string",
		Description: "Access to grant. write can push. admin can also change settings, collaborators and branch protection rules",
		Enum:        []any{"read", "write", "admin"},
	}
	return &mcp.Tool{
		Name:  "add_collaborator",
		Title: "Add Collaborator",
		Description: "Give a user access to a repository, or change the access of an existing collaborator. " +
			"The collaborator setting is always sent, even if the user already has that access through a team. " +
			"permission has no default; prefer read or write, because admin can change settings, collaborators and branch protection. " + adminNote,
		// Lowering an existing collaborator's access is possible, but nothing
		// is deleted.
		Annotations: &mcp.ToolAnnotations{DestructiveHint: boolFalse(), IdempotentHint: true},
		InputSchema: &jsonschema.Schema{
			Type:                 "object",
			Properties:           props,
			Required:             []string{"owner", "repo", "collaborator", "permission"},
			AdditionalProperties: noExtraFields(),
		},
	}
}

// Handler adds the user or changes their access, then reads it back.
func (impl AddCollaboratorImpl) Handler() mcp.ToolHandlerFor[AddCollaboratorParams, any] {
	return func(ctx context.Context, req *mcp.CallToolRequest, args AddCollaboratorParams) (*mcp.CallToolResult, any, error) {
		want := forgejo.AccessMode(args.Permission)
		switch want {
		case forgejo.AccessModeRead, forgejo.AccessModeWrite, forgejo.AccessModeAdmin:
		default:
			// Without a permission Forgejo would silently grant write.
			return nil, nil, fmt.Errorf("permission must be read, write or admin")
		}
		user := args.Collaborator
		if err := tools.ValidateName("collaborator", user); err != nil {
			return nil, nil, err
		}
		r, err := resolveRepo(impl.Client, args.Owner, args.Repo)
		if err != nil {
			return nil, nil, err
		}
		// The web UI refuses both of these; the API does not.
		if strings.EqualFold(user, args.Owner) {
			return nil, nil, fmt.Errorf("%s owns %s and cannot be added as a collaborator; nothing was changed", user, r.FullName)
		}
		if _, resp, gerr := impl.Client.GetOrg(user); gerr == nil && statusOf(resp) == http.StatusOK {
			return nil, nil, fmt.Errorf("%s is an organization and cannot be added as a collaborator; nothing was changed", user)
		}

		was, err := isCollaborator(impl.Client, args.Owner, args.Repo, user)
		if err != nil {
			return nil, nil, fmt.Errorf("nothing was changed: %w", err)
		}
		before, _, err := effectiveAccess(impl.Client, args.Owner, args.Repo, user)
		if err != nil {
			return nil, nil, fmt.Errorf("nothing was changed: %w", err)
		}
		// Always send the request, even when the effective access already
		// matches: it may come from a team, and Forgejo has no endpoint that
		// returns the collaborator setting itself. Repeating it is harmless.
		resp, err := impl.Client.AddCollaborator(args.Owner, args.Repo, user, forgejo.AddCollaboratorOption{Permission: &want})
		if err := requireStatus(fmt.Sprintf("give %s %s access to %s", user, want, r.FullName), resp, err, http.StatusNoContent); err != nil {
			return nil, nil, err
		}

		const unverified = "Forgejo accepted the change, but it could not be verified; check with get_collaborator_permission"
		now, err := isCollaborator(impl.Client, args.Owner, args.Repo, user)
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %w", unverified, err)
		}
		if !now {
			return nil, nil, fmt.Errorf("%s: %s is not a collaborator of %s", unverified, user, r.FullName)
		}
		after, _, err := effectiveAccess(impl.Client, args.Owner, args.Repo, user)
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %w", unverified, err)
		}
		if accessRank(after) < accessRank(want) {
			return nil, nil, fmt.Errorf("%s: %s has %s access to %s instead of %s", unverified, user, after, r.FullName, want)
		}

		var b strings.Builder
		if was {
			fmt.Fprintf(&b, "Set the access of existing collaborator %s on %s.\n", user, r.FullName)
		} else {
			fmt.Fprintf(&b, "Added %s as a collaborator of %s.\n", user, r.FullName)
		}
		fmt.Fprintf(&b, "- Collaborator setting: %s, accepted by Forgejo (its API cannot read this setting back)\n", want)
		fmt.Fprintf(&b, "- Direct collaborator: yes, verified\n- Effective access, from any source: %s before, %s now", before, after)
		if accessRank(after) > accessRank(want) {
			b.WriteString("\n\nThe effective access is higher than the setting. It may come from another grant, such as a team, " +
				"ownership or site admin rights; the API does not say which.")
		}
		return textResult(b.String()), nil, nil
	}
}

// ---- remove_collaborator ----

// RemoveCollaboratorImpl implements the remove_collaborator tool.
type RemoveCollaboratorImpl struct {
	Client *tools.Client
}

// Definition describes the `remove_collaborator` tool.
func (RemoveCollaboratorImpl) Definition() *mcp.Tool {
	return &mcp.Tool{
		Name:  "remove_collaborator",
		Title: "Remove Collaborator",
		Description: "Remove a direct collaborator from a repository. Access through a team or public visibility stays and is reported. " +
			"Forgejo also unassigns the user from the repository's issues where they no longer qualify. " + adminNote,
		Annotations: &mcp.ToolAnnotations{DestructiveHint: tools.BoolPtr(true), IdempotentHint: true},
		InputSchema: &jsonschema.Schema{
			Type:                 "object",
			Properties:           collaboratorProps(),
			Required:             []string{"owner", "repo", "collaborator"},
			AdditionalProperties: noExtraFields(),
		},
	}
}

// Handler removes the collaborator after confirming that there is one, since
// Forgejo answers 204 either way.
func (impl RemoveCollaboratorImpl) Handler() mcp.ToolHandlerFor[CollaboratorParams, any] {
	return func(ctx context.Context, req *mcp.CallToolRequest, args CollaboratorParams) (*mcp.CallToolResult, any, error) {
		user := args.Collaborator
		if err := tools.ValidateName("collaborator", user); err != nil {
			return nil, nil, err
		}
		r, err := resolveRepo(impl.Client, args.Owner, args.Repo)
		if err != nil {
			return nil, nil, err
		}
		was, err := isCollaborator(impl.Client, args.Owner, args.Repo, user)
		if err != nil {
			return nil, nil, fmt.Errorf("nothing was changed: %w", err)
		}
		if !was {
			return textResult(fmt.Sprintf("%s is not a direct collaborator of %s; nothing was changed.", user, r.FullName)), nil, nil
		}

		resp, err := impl.Client.DeleteCollaborator(args.Owner, args.Repo, user)
		if err := requireStatus(fmt.Sprintf("remove %s from %s", user, r.FullName), resp, err, http.StatusNoContent); err != nil {
			return nil, nil, err
		}
		still, err := isCollaborator(impl.Client, args.Owner, args.Repo, user)
		if err != nil {
			return nil, nil, fmt.Errorf("Forgejo accepted the removal, but it could not be verified; check with get_collaborator_permission: %w", err)
		}
		if still {
			return nil, nil, fmt.Errorf("Forgejo accepted the removal, but %s is still a collaborator of %s", user, r.FullName)
		}

		out := fmt.Sprintf("Removed collaborator %s from %s.\n", user, r.FullName)
		access, _, err := effectiveAccess(impl.Client, args.Owner, args.Repo, user)
		switch {
		case err != nil:
			out += "- Remaining access: could not be read"
		case access == forgejo.AccessModeNone:
			out += "- Remaining access: none"
		default:
			out += fmt.Sprintf("- Remaining access: %s; it may come from a team, public visibility, ownership or site admin rights", access)
		}
		return textResult(out), nil, nil
	}
}
