// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package repo

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"codeberg.org/mvdkleijn/forgejo-sdk/forgejo/v2"
	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/raohwork/forgejo-mcp/tools"
)

// CreateRepositoryParams defines the parameters for create_repository.
type CreateRepositoryParams struct {
	Name          string `json:"name"`
	Owner         string `json:"owner,omitempty"`
	Description   string `json:"description,omitempty"`
	Private       *bool  `json:"private,omitempty"`
	DefaultBranch string `json:"default_branch,omitempty"`
	AutoInit      bool   `json:"auto_init,omitempty"`
	Gitignores    string `json:"gitignores,omitempty"`
	License       string `json:"license,omitempty"`
	Readme        string `json:"readme,omitempty"`
}

// validate mirrors Forgejo's own rules so that a bad request is refused
// before anything is sent.
func (p CreateRepositoryParams) validate() error {
	if err := tools.ValidateName("name", p.Name); err != nil {
		return err
	}
	if len(p.Name) > 100 {
		return fmt.Errorf("name is longer than 100 characters")
	}
	if p.Name == "-" {
		return fmt.Errorf("name %q is reserved", p.Name)
	}
	for _, suffix := range []string{".git", ".wiki", ".rss", ".atom"} {
		if strings.HasSuffix(strings.ToLower(p.Name), suffix) {
			return fmt.Errorf("name must not end in %q", suffix)
		}
	}
	if p.Owner != "" {
		if err := tools.ValidateName("owner", p.Owner); err != nil {
			return err
		}
	}
	if len(p.Description) > 2048 {
		return fmt.Errorf("description is longer than 2048 bytes")
	}
	if len(p.DefaultBranch) > 100 {
		return fmt.Errorf("default_branch is longer than 100 characters")
	}
	if !p.AutoInit && (p.Gitignores != "" || p.License != "" || p.Readme != "") {
		return fmt.Errorf("gitignores, license and readme only take effect with auto_init=true")
	}
	return nil
}

// CreateRepositoryImpl implements the create_repository tool.
type CreateRepositoryImpl struct {
	Client *tools.Client
}

// Definition describes the `create_repository` tool.
func (CreateRepositoryImpl) Definition() *mcp.Tool {
	return &mcp.Tool{
		Name:  "create_repository",
		Title: "Create Repository",
		Description: "Create a repository in the token's own account, or in an organization where that account may create repositories. " +
			"The repository is PRIVATE unless private is explicitly false. It cannot be created under another user's account.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: boolFalse()},
		InputSchema: &jsonschema.Schema{
			Type: "object",
			Properties: map[string]*jsonschema.Schema{
				"name":           {Type: "string", Description: "Repository name: 1-100 characters from A-Z a-z 0-9 . _ -"},
				"owner":          {Type: "string", Description: "Organization to create it in. Leave out for the token's own account"},
				"description":    {Type: "string", Description: "Short description (optional, up to 2048 bytes)"},
				"private":        {Type: "boolean", Description: "Defaults to true. false makes the repository PUBLIC"},
				"default_branch": {Type: "string", Description: "Default branch name (optional, server default when left out)"},
				"auto_init":      {Type: "boolean", Description: "Create an initial commit. Defaults to false, which is right when existing code will be pushed"},
				"gitignores":     {Type: "string", Description: "Name of a .gitignore template, e.g. Go. Needs auto_init"},
				"license":        {Type: "string", Description: "Name of a license template, e.g. MIT. Needs auto_init"},
				"readme":         {Type: "string", Description: "Name of a README template, e.g. Default (not README text). Needs auto_init"},
			},
			Required:             []string{"name"},
			AdditionalProperties: noExtraFields(),
		},
	}
}

// Handler creates the repository and reads it back.
func (impl CreateRepositoryImpl) Handler() mcp.ToolHandlerFor[CreateRepositoryParams, any] {
	return func(ctx context.Context, req *mcp.CallToolRequest, args CreateRepositoryParams) (*mcp.CallToolResult, any, error) {
		if err := args.validate(); err != nil {
			return nil, nil, err
		}
		me, resp, err := impl.Client.GetMyUserInfo()
		if err != nil {
			return nil, nil, repoAdminError("look up the token's own account (nothing was created)", resp, err, false)
		}
		if tools.ValidateName("login", me.UserName) != nil {
			return nil, nil, fmt.Errorf("the server did not report a valid name for the token's own account; nothing was created")
		}

		private := args.Private == nil || *args.Private
		opt := forgejo.CreateRepoOption{
			Name:          args.Name,
			Description:   args.Description,
			Private:       private,
			AutoInit:      args.AutoInit,
			Gitignores:    args.Gitignores,
			License:       args.License,
			Readme:        args.Readme,
			DefaultBranch: args.DefaultBranch,
		}
		owner, inOrg := me.UserName, false
		if args.Owner != "" && !strings.EqualFold(args.Owner, me.UserName) {
			owner, inOrg = args.Owner, true
		}
		want := owner + "/" + args.Name

		if inOrg {
			_, resp, err = impl.Client.CreateOrgRepo(owner, opt)
		} else {
			_, resp, err = impl.Client.CreateRepo(opt)
		}
		// With a 201 the repository exists even if the body was unreadable;
		// the read-back below decides.
		if statusOf(resp) != http.StatusCreated {
			failure := repoAdminError("create repository "+want, resp, err, true)
			if s := statusOf(resp); inOrg && (s == http.StatusNotFound || s == http.StatusUnprocessableEntity || s == http.StatusForbidden) {
				failure = fmt.Errorf("%w; this token belongs to %s, and owner must be that account or an organization it may create repositories in",
					failure, me.UserName)
			}
			return nil, nil, failure
		}

		r, resp, err := impl.Client.GetRepo(owner, args.Name)
		if err != nil {
			return nil, nil, fmt.Errorf("repository %s WAS CREATED, but reading it back failed; check it with get_repository, do not create it again: %w",
				want, repoAdminError("read it back", resp, err, false))
		}
		var diffs []string
		if !strings.EqualFold(r.FullName, want) {
			diffs = append(diffs, fmt.Sprintf("its name is %s instead of %s", reportedName(r), want))
		}
		if r.Private != private {
			diffs = append(diffs, fmt.Sprintf("it has private=%t instead of %t", r.Private, private))
		}
		if len(diffs) > 0 {
			return nil, nil, fmt.Errorf("the repository WAS CREATED as %s, but %s; correct it with edit_repository or in the web UI",
				reportedName(r), strings.Join(diffs, " and "))
		}

		var b strings.Builder
		fmt.Fprintf(&b, "Created repository %s.\n\n", r.FullName)
		fmt.Fprintf(&b, "- Visibility: %s\n", visibilityOf(r))
		fmt.Fprintf(&b, "- Default branch: %s\n", r.DefaultBranch)
		if r.Empty {
			b.WriteString("- Content: empty, ready for a first push\n")
		} else {
			b.WriteString("- Content: initialized with a first commit\n")
		}
		fmt.Fprintf(&b, "- Web: %s\n- Clone (HTTPS): %s\n- Clone (SSH): %s\n", r.HTMLURL, r.CloneURL, r.SSHURL)
		if inOrg {
			access := "unknown"
			if p := r.Permissions; p != nil {
				switch {
				case p.Admin:
					access = "admin"
				case p.Push:
					access = "write"
				case p.Pull:
					access = "read"
				}
			}
			fmt.Fprintf(&b, "- Access of %s: %s\n", me.UserName, access)
		}
		if !r.Private {
			b.WriteString("\nThis repository is PUBLIC.\n")
		}
		return textResult(strings.TrimRight(b.String(), "\n")), nil, nil
	}
}
