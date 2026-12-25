// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package cmd

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/raohwork/forgejo-mcp/tools"
)

// Exercise the first protocol response, not the client's pagination iterator:
// some MCP clients do not follow nextCursor during initial tool discovery.
func TestFirstToolListContainsCompleteCatalog(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	server := createServer(nil)
	st, ct := mcp.NewInMemoryTransports()
	ss, err := server.Connect(ctx, st, nil)
	if err != nil {
		t.Fatalf("server connect: %v", err)
	}
	t.Cleanup(func() { ss.Close() })

	client := mcp.NewClient(&mcp.Implementation{Name: "discovery-test", Version: "0.0.0"}, nil)
	cs, err := client.Connect(ctx, ct, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	t.Cleanup(func() { cs.Close() })

	result, err := cs.ListTools(ctx, &mcp.ListToolsParams{})
	if err != nil {
		t.Fatalf("list tools: %v", err)
	}
	if result.NextCursor != "" {
		t.Errorf("first tools/list response is incomplete: nextCursor=%q", result.NextCursor)
	}

	got := make([]string, 0, len(result.Tools))
	for _, tool := range result.Tools {
		got = append(got, tool.Name)
	}
	slices.Sort(got)
	registered := tools.RegisteredTools()
	want := make([]string, 0, len(registered))
	for _, tool := range registered {
		want = append(want, tool.Definition.Name)
	}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("first tools/list response = %v; want full registered catalog %v", got, want)
	}
	for _, name := range []string{"merge_pull_request", "list_pull_request_reviews"} {
		if !slices.Contains(got, name) {
			t.Errorf("first tools/list response is missing %q", name)
		}
	}
}

func TestDeployKeyToolsRegisteredWithAnnotations(t *testing.T) {
	createServer(nil)
	byName := map[string]*mcp.Tool{}
	for _, rt := range tools.RegisteredTools() {
		byName[rt.Definition.Name] = rt.Definition
	}
	for _, name := range []string{"list_deploy_keys", "get_deploy_key"} {
		d := byName[name]
		if d == nil {
			t.Fatalf("%s not registered", name)
		}
		if !d.Annotations.ReadOnlyHint {
			t.Errorf("%s must be read-only", name)
		}
	}
	add, del := byName["add_deploy_key"], byName["delete_deploy_key"]
	if add == nil || del == nil {
		t.Fatal("add/delete_deploy_key not registered")
	}
	if add.Annotations.ReadOnlyHint || add.Annotations.DestructiveHint == nil || *add.Annotations.DestructiveHint {
		t.Errorf("add_deploy_key annotations: %+v", add.Annotations)
	}
	if del.Annotations.ReadOnlyHint || del.Annotations.DestructiveHint == nil || !*del.Annotations.DestructiveHint {
		t.Errorf("delete_deploy_key annotations: %+v", del.Annotations)
	}
}

// A private key passed with the wrong JSON type must not come back in the
// schema validation error, while an unknown field still lists the accepted ones.
func TestAddDeployKeySchemaErrorsWithholdValues(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	server := createServer(nil)
	st, ct := mcp.NewInMemoryTransports()
	ss, err := server.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ss.Close() })
	client := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "0"}, nil)
	cs, err := client.Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })

	text := func(res *mcp.CallToolResult, err error) string {
		var b strings.Builder
		if err != nil {
			b.WriteString(err.Error())
		}
		if res != nil {
			for _, c := range res.Content {
				if tc, ok := c.(*mcp.TextContent); ok {
					b.WriteString(tc.Text)
				}
			}
		}
		return b.String()
	}
	const secret = "LEAKMARKERPRIVATEKEYLINE"

	for name, args := range map[string]map[string]any{
		"array":  {"owner": "o", "repo": "r", "title": "t", "key": []string{"-----BEGIN OPENSSH PRIVATE KEY-----", secret}},
		"number": {"owner": "o", "repo": "r", "title": "t", "key": 12345},
		"object": {"owner": "o", "repo": "r", "title": secret, "key": map[string]string{"k": secret}},
		"bool":   {"owner": "o", "repo": "r", "title": "t", "key": "x", "read_only": secret},
	} {
		out := text(cs.CallTool(ctx, &mcp.CallToolParams{Name: "add_deploy_key", Arguments: args}))
		if out == "" {
			t.Errorf("%s: no error returned", name)
		}
		if strings.Contains(out, secret) || strings.Contains(out, "PRIVATE KEY") || strings.Contains(out, "12345") {
			t.Errorf("%s: error echoes input: %s", name, out)
		}
	}

	out := text(cs.CallTool(ctx, &mcp.CallToolParams{Name: "add_deploy_key",
		Arguments: map[string]any{"owner": "o", "repo": "r", "title": "t", "key": "x", "readonly": true}}))
	if !strings.Contains(out, "expected one of") || !strings.Contains(out, "read_only") {
		t.Errorf("unknown field error lost its field list: %s", out)
	}
}
