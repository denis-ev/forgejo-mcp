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

// defaultDeployKeyLimit is the page size sent when the caller gives none. The
// SDK would otherwise send 0 and the server would fall back to its own default.
const defaultDeployKeyLimit = 20

const adminNote = "Requires repository admin access."

// statusOf returns the HTTP status of resp, or 0 when there was no response
// (network error).
func statusOf(resp *forgejo.Response) int {
	if resp == nil || resp.Response == nil {
		return 0
	}
	return resp.StatusCode
}

// deployKeyError turns an SDK failure into an actionable error. key is the
// submitted public key line ("" when none); it and its base64 body are
// removed from the message because some server parser errors quote the input.
func deployKeyError(action string, resp *forgejo.Response, err error, key string) error {
	msg := scrubKey(err.Error(), key)
	var hint string
	switch statusOf(resp) {
	case http.StatusUnauthorized:
		hint = "the token is missing or invalid"
	case http.StatusForbidden:
		hint = "deploy key tools need repository admin rights and a token with repository scope (write scope for add/delete)"
	case http.StatusNotFound:
		hint = "the repository or deploy key was not found, or is not visible to this token"
	case http.StatusUnprocessableEntity:
		switch {
		case strings.Contains(msg, "already been added"):
			hint = "this key is already a deploy key of the repository; use list_deploy_keys"
		case strings.Contains(msg, "used as non-deploy key"):
			hint = "this key is already a user's SSH key; generate a new key pair for the deploy key"
		case strings.Contains(msg, "same name"):
			hint = "choose another title"
		case strings.Contains(msg, "Invalid key content"):
			hint = "for example the RSA key is too short or its type is disallowed by the server"
		}
	}
	if hint == "" {
		return fmt.Errorf("failed to %s: %s", action, msg)
	}
	return fmt.Errorf("failed to %s: %s (%s)", action, msg, hint)
}

// scrubKey replaces the key line and its base64 part in s with [key].
func scrubKey(s, key string) string {
	if key == "" {
		return s
	}
	s = strings.ReplaceAll(s, key, "[key]")
	if f := strings.Fields(key); len(f) >= 2 && f[1] != "" {
		s = strings.ReplaceAll(s, f[1], "[key]")
	}
	return s
}

// renderDeployKey formats one key without its key text.
func renderDeployKey(k *forgejo.DeployKey) string {
	access := "read-only"
	if !k.ReadOnly {
		access = "READ-WRITE (can push)"
	}
	return fmt.Sprintf("- ID %d: %q, %s, fingerprint %s, created %s",
		k.ID, k.Title, access, k.Fingerprint, k.Created.Format("2006-01-02 15:04:05 MST"))
}

// noExtraFields makes a schema reject undeclared properties, so a misspelt
// option such as "readonly" is an error rather than silently ignored.
func noExtraFields() *jsonschema.Schema { return &jsonschema.Schema{Not: &jsonschema.Schema{}} }

// ---- list_deploy_keys ----

// ListDeployKeysParams defines the parameters for list_deploy_keys.
type ListDeployKeysParams struct {
	Owner string `json:"owner"`
	Repo  string `json:"repo"`
	Page  int    `json:"page,omitempty"`
	Limit int    `json:"limit,omitempty"`
}

// ListDeployKeysImpl implements the read-only list_deploy_keys tool.
type ListDeployKeysImpl struct {
	Client *tools.Client
}

// Definition describes the `list_deploy_keys` tool.
func (ListDeployKeysImpl) Definition() *mcp.Tool {
	return &mcp.Tool{
		Name:        "list_deploy_keys",
		Title:       "List Deploy Keys",
		Description: "List a repository's deploy keys with title, access level (read-only or read-write) and fingerprint. Key text is never shown. " + adminNote,
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true},
		InputSchema: &jsonschema.Schema{
			Type: "object",
			Properties: map[string]*jsonschema.Schema{
				"owner": {Type: "string", Description: "Repository owner (username or organization name)"},
				"repo":  {Type: "string", Description: "Repository name"},
				"page":  {Type: "integer", Description: "Page number (optional, defaults to 1)", Minimum: ptrFloat(1)},
				"limit": {Type: "integer", Description: "Number of keys per page (optional, defaults to 20, max 50)", Minimum: ptrFloat(1), Maximum: ptrFloat(50)},
			},
			Required:             []string{"owner", "repo"},
			AdditionalProperties: noExtraFields(),
		},
	}
}

// Handler lists the keys.
func (impl ListDeployKeysImpl) Handler() mcp.ToolHandlerFor[ListDeployKeysParams, any] {
	return func(ctx context.Context, req *mcp.CallToolRequest, args ListDeployKeysParams) (*mcp.CallToolResult, any, error) {
		opt := forgejo.ListDeployKeysOptions{}
		opt.Page = args.Page
		opt.PageSize = defaultDeployKeyLimit
		if args.Limit > 0 {
			opt.PageSize = args.Limit
		}
		keys, resp, err := impl.Client.ListDeployKeys(args.Owner, args.Repo, opt)
		if err != nil {
			return nil, nil, deployKeyError("list deploy keys", resp, err, "")
		}
		if len(keys) == 0 {
			return textResult(fmt.Sprintf("No deploy keys in %s/%s.", args.Owner, args.Repo)), nil, nil
		}
		var b strings.Builder
		fmt.Fprintf(&b, "Found %d deploy keys in %s/%s\n", len(keys), args.Owner, args.Repo)
		for _, k := range keys {
			b.WriteString(renderDeployKey(k) + "\n")
		}
		if resp != nil && resp.Response != nil {
			if total, terr := strconv.Atoi(resp.Header.Get("X-Total-Count")); terr == nil && total > len(keys) {
				fmt.Fprintf(&b, "\nShowing %d of %d keys; request further pages with `page`.\n", len(keys), total)
			}
		}
		return textResult(strings.TrimRight(b.String(), "\n")), nil, nil
	}
}

// ---- get_deploy_key ----

// GetDeployKeyParams defines the parameters for get_deploy_key.
type GetDeployKeyParams struct {
	Owner string `json:"owner"`
	Repo  string `json:"repo"`
	ID    int64  `json:"id"`
}

// GetDeployKeyImpl implements the read-only get_deploy_key tool.
type GetDeployKeyImpl struct {
	Client *tools.Client
}

// Definition describes the `get_deploy_key` tool.
func (GetDeployKeyImpl) Definition() *mcp.Tool {
	return &mcp.Tool{
		Name:        "get_deploy_key",
		Title:       "Get Deploy Key",
		Description: "Get one deploy key of a repository by its ID (from list_deploy_keys). Key text is never shown. " + adminNote,
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true},
		InputSchema: &jsonschema.Schema{
			Type: "object",
			Properties: map[string]*jsonschema.Schema{
				"owner": {Type: "string", Description: "Repository owner (username or organization name)"},
				"repo":  {Type: "string", Description: "Repository name"},
				"id":    {Type: "integer", Description: "Deploy key ID, from list_deploy_keys", Minimum: ptrFloat(1)},
			},
			Required:             []string{"owner", "repo", "id"},
			AdditionalProperties: noExtraFields(),
		},
	}
}

// Handler fetches the key.
func (impl GetDeployKeyImpl) Handler() mcp.ToolHandlerFor[GetDeployKeyParams, any] {
	return func(ctx context.Context, req *mcp.CallToolRequest, args GetDeployKeyParams) (*mcp.CallToolResult, any, error) {
		if args.ID < 1 {
			return nil, nil, fmt.Errorf("id must be a positive deploy key ID")
		}
		k, resp, err := impl.Client.GetDeployKey(args.Owner, args.Repo, args.ID)
		if err != nil {
			return nil, nil, deployKeyError(fmt.Sprintf("get deploy key %d", args.ID), resp, err, "")
		}
		return textResult(renderDeployKey(k)), nil, nil
	}
}

// ---- add_deploy_key ----

// AddDeployKeyParams defines the parameters for add_deploy_key.
type AddDeployKeyParams struct {
	Owner    string `json:"owner"`
	Repo     string `json:"repo"`
	Title    string `json:"title"`
	Key      string `json:"key"`
	ReadOnly *bool  `json:"read_only,omitempty"`
}

// AddDeployKeyImpl implements the add_deploy_key tool.
type AddDeployKeyImpl struct {
	Client *tools.Client
}

// Definition describes the `add_deploy_key` tool. No Pattern, MaxLength or
// Enum is set on key or title: schema validation errors echo the offending
// value, which for key could be a private key.
func (AddDeployKeyImpl) Definition() *mcp.Tool {
	return &mcp.Tool{
		Name:  "add_deploy_key",
		Title: "Add Deploy Key",
		Description: "Add an SSH deploy key to a repository. The key is READ-ONLY unless read_only is explicitly false. " +
			"Only PUBLIC keys are accepted (one line, the contents of the .pub file); a private key is rejected. " + adminNote,
		Annotations: &mcp.ToolAnnotations{DestructiveHint: boolFalse()},
		InputSchema: &jsonschema.Schema{
			Type: "object",
			Properties: map[string]*jsonschema.Schema{
				"owner":     {Type: "string", Description: "Repository owner (username or organization name)"},
				"repo":      {Type: "string", Description: "Repository name"},
				"title":     {Type: "string", Description: "Name for the key, e.g. the host that holds it"},
				"key":       {Type: "string", Description: "PUBLIC key text, one line (contents of the .pub file). Never pass a private key."},
				"read_only": {Type: "boolean", Description: "Defaults to true. false creates a WRITE key: whoever holds the private key can push to this repository."},
			},
			Required:             []string{"owner", "repo", "title", "key"},
			AdditionalProperties: noExtraFields(),
		},
	}
}

// Handler validates and adds the key.
func (impl AddDeployKeyImpl) Handler() mcp.ToolHandlerFor[AddDeployKeyParams, any] {
	return func(ctx context.Context, req *mcp.CallToolRequest, args AddDeployKeyParams) (*mcp.CallToolResult, any, error) {
		title := strings.TrimSpace(args.Title)
		if title == "" {
			return nil, nil, fmt.Errorf("title is required")
		}
		if hasControlChars(title) || strings.Contains(strings.ToUpper(title), "PRIVATE KEY") {
			return nil, nil, fmt.Errorf("title must be plain single-line text")
		}
		line, _, verr := normalizeDeployPublicKey(args.Key)
		if verr != nil {
			return nil, nil, verr
		}

		readOnly := args.ReadOnly == nil || *args.ReadOnly
		k, resp, err := impl.Client.CreateDeployKey(args.Owner, args.Repo, forgejo.CreateKeyOption{
			Title:    title,
			Key:      line,
			ReadOnly: readOnly,
		})
		if err != nil {
			return nil, nil, deployKeyError("add deploy key", resp, err, line)
		}
		if k.ReadOnly != readOnly {
			return nil, nil, fmt.Errorf("the server created deploy key %d with read_only=%t but %t was requested; check it with get_deploy_key and delete it with delete_deploy_key if it is wrong",
				k.ID, k.ReadOnly, readOnly)
		}

		var b strings.Builder
		fmt.Fprintf(&b, "Added deploy key to %s/%s:\n%s", args.Owner, args.Repo, renderDeployKey(k))
		if !k.ReadOnly {
			b.WriteString("\n\nThis is a WRITE key: whoever holds its private key can push to this repository.")
		}
		return textResult(b.String()), nil, nil
	}
}

// ---- delete_deploy_key ----

// DeleteDeployKeyParams defines the parameters for delete_deploy_key.
type DeleteDeployKeyParams struct {
	Owner string `json:"owner"`
	Repo  string `json:"repo"`
	ID    int64  `json:"id"`
}

// DeleteDeployKeyImpl implements the delete_deploy_key tool.
type DeleteDeployKeyImpl struct {
	Client *tools.Client
}

// Definition describes the `delete_deploy_key` tool.
func (DeleteDeployKeyImpl) Definition() *mcp.Tool {
	return &mcp.Tool{
		Name:  "delete_deploy_key",
		Title: "Delete Deploy Key",
		Description: "Delete a deploy key from a repository; the host holding its private key loses access to this repository. " +
			"Checks first that the key exists, so a wrong ID is an error rather than a false success. " + adminNote,
		Annotations: &mcp.ToolAnnotations{DestructiveHint: tools.BoolPtr(true), IdempotentHint: true},
		InputSchema: &jsonschema.Schema{
			Type: "object",
			Properties: map[string]*jsonschema.Schema{
				"owner": {Type: "string", Description: "Repository owner (username or organization name)"},
				"repo":  {Type: "string", Description: "Repository name"},
				"id":    {Type: "integer", Description: "Deploy key ID, from list_deploy_keys", Minimum: ptrFloat(1)},
			},
			Required:             []string{"owner", "repo", "id"},
			AdditionalProperties: noExtraFields(),
		},
	}
}

// Handler deletes the key after confirming that it exists. Forgejo answers
// 204 for an ID that does not exist, which would otherwise be reported as a
// deletion that never happened.
func (impl DeleteDeployKeyImpl) Handler() mcp.ToolHandlerFor[DeleteDeployKeyParams, any] {
	return func(ctx context.Context, req *mcp.CallToolRequest, args DeleteDeployKeyParams) (*mcp.CallToolResult, any, error) {
		if args.ID < 1 {
			return nil, nil, fmt.Errorf("id must be a positive deploy key ID")
		}
		k, resp, err := impl.Client.GetDeployKey(args.Owner, args.Repo, args.ID)
		if err != nil {
			if statusOf(resp) == http.StatusNotFound {
				return nil, nil, fmt.Errorf("deploy key %d not found in %s/%s; nothing was deleted", args.ID, args.Owner, args.Repo)
			}
			return nil, nil, deployKeyError(fmt.Sprintf("look up deploy key %d before deleting (nothing was deleted)", args.ID), resp, err, "")
		}
		resp, err = impl.Client.DeleteDeployKey(args.Owner, args.Repo, args.ID)
		if err != nil {
			return nil, nil, deployKeyError(fmt.Sprintf("delete deploy key %d", args.ID), resp, err, "")
		}
		return textResult(fmt.Sprintf("Deleted deploy key from %s/%s:\n%s", args.Owner, args.Repo, renderDeployKey(k))), nil, nil
	}
}
