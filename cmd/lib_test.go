// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package cmd

import (
	"context"
	"os"
	"os/exec"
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
	t.Setenv(destructiveVar, "")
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

const destructiveVar = "FORGEJOMCP_ENABLE_DESTRUCTIVE"

// connect returns a client session with a server built from the current
// environment.
func connect(t *testing.T) (context.Context, *mcp.ClientSession) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	st, ct := mcp.NewInMemoryTransports()
	ss, err := createServer(nil).Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ss.Close() })
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "0"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return ctx, cs
}

func served(t *testing.T, ctx context.Context, cs *mcp.ClientSession) map[string]*mcp.Tool {
	t.Helper()
	res, err := cs.ListTools(ctx, &mcp.ListToolsParams{})
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]*mcp.Tool{}
	for _, tool := range res.Tools {
		out[tool.Name] = tool
	}
	return out
}

func TestDestructiveEnabledOnlyForExactlyOne(t *testing.T) {
	for value, want := range map[string]bool{"": false, "0": false, "true": false, "yes": false, " 1": false, "1 ": false, "11": false, "1": true} {
		t.Setenv(destructiveVar, value)
		if got := tools.DestructiveEnabled(); got != want {
			t.Errorf("%q: got %t, want %t", value, got, want)
		}
	}
	os.Unsetenv(destructiveVar) // t.Setenv restores the original value
	if tools.DestructiveEnabled() {
		t.Error("enabled with the variable unset")
	}
}

// delete_repository must be neither listed nor callable by default. The
// values here are the ones somebody might expect to work.
func TestDeleteRepositoryIsNotServedByDefault(t *testing.T) {
	for _, value := range []string{"", "0", "true"} {
		t.Setenv(destructiveVar, value)
		ctx, cs := connect(t)
		if got := served(t, ctx, cs); got["delete_repository"] != nil {
			t.Fatalf("delete_repository is listed with %s=%q", destructiveVar, value)
		} else if len(got) != 92 {
			t.Errorf("default catalog has %d tools, want 92; update the count when adding tools", len(got))
		}
		// The nil API client would panic if the call got as far as the handler.
		_, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "delete_repository",
			Arguments: map[string]any{"owner": "o", "repo": "r", "confirm_name": "o/r", "dry_run": false}})
		if err == nil || !strings.Contains(err.Error(), "unknown tool") {
			t.Errorf("calling delete_repository: %v, want an unknown tool error", err)
		}
	}
	if _, ok := tools.LookupRegisteredTool("delete_repository"); ok {
		t.Error("help would describe delete_repository")
	}
}

// The registry behind the help tool is global, so the enabled case runs in a
// process of its own instead of leaking into the other tests.
func TestDeleteRepositoryServedWhenEnabled(t *testing.T) {
	if os.Getenv("FORGEJOMCP_TEST_CHILD") == "1" {
		ctx, cs := connect(t)
		tool := served(t, ctx, cs)["delete_repository"]
		if tool == nil {
			t.Fatal("delete_repository is not served although enabled")
		}
		if a := tool.Annotations; a.ReadOnlyHint || a.DestructiveHint == nil || !*a.DestructiveHint {
			t.Errorf("annotations: %+v", a)
		}
		return
	}
	child := exec.Command(os.Args[0], "-test.run=^TestDeleteRepositoryServedWhenEnabled$", "-test.v")
	child.Env = append(os.Environ(), destructiveVar+"=1", "FORGEJOMCP_TEST_CHILD=1")
	out, err := child.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "--- PASS: TestDeleteRepositoryServedWhenEnabled") {
		t.Fatalf("child: %v\n%s", err, out)
	}
}

func TestRepoAdminToolAnnotationsAndInputs(t *testing.T) {
	t.Setenv(destructiveVar, "")
	ctx, cs := connect(t)
	got := served(t, ctx, cs)
	yes, no := true, false
	for name, want := range map[string]struct {
		readOnly    bool
		destructive *bool
	}{
		"create_repository":           {false, &no},
		"list_collaborators":          {true, nil},
		"get_collaborator_permission": {true, nil},
		"add_collaborator":            {false, &no},
		"remove_collaborator":         {false, &yes},
	} {
		tool := got[name]
		if tool == nil {
			t.Errorf("%s is not served", name)
			continue
		}
		a := tool.Annotations
		if a.ReadOnlyHint != want.readOnly || (a.DestructiveHint == nil) != (want.destructive == nil) ||
			(want.destructive != nil && *a.DestructiveHint != *want.destructive) {
			t.Errorf("%s annotations: %+v", name, a)
		}
	}

	for name, args := range map[string]map[string]any{
		"add_collaborator":  {"owner": "o", "repo": "r", "collaborator": "u"}, // permission missing
		"create_repository": {"name": "x", "privat": true},                    // misspelt option
	} {
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err == nil && !res.IsError {
			t.Errorf("%s accepted %v", name, args)
		}
	}
}
