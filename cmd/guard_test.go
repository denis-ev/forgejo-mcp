// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package cmd

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path"
	"strings"
	"sync"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/raohwork/forgejo-mcp/tools"
)

// normalized returns every form a proxy or router might reduce a request
// target to: decoded once or repeatedly, with backslashes as slashes, cut at a
// NUL or semicolon, and with dot segments resolved.
func normalized(target string) []string {
	target, _, _ = strings.Cut(target, "?")
	target, _, _ = strings.Cut(target, "#")
	var out []string
	for range 4 {
		for _, s := range []string{target, strings.ReplaceAll(target, `\`, "/")} {
			out = append(out, path.Clean(s))
			for _, stop := range []string{"\x00", ";"} {
				cut, _, _ := strings.Cut(s, stop)
				out = append(out, path.Clean(cut))
			}
		}
		next, err := url.PathUnescape(target)
		if err != nil {
			break
		}
		target = next
	}
	return out
}

// deletesRepo reports whether a DELETE for target could be read as deleting a
// repository, or anything above one.
func deletesRepo(target string) bool {
	for _, p := range normalized(target) {
		rest, ok := strings.CutPrefix(p, "/api/v1/repos/")
		if !ok || strings.Count(rest, "/") < 2 {
			return true
		}
	}
	return false
}

func TestDeletesRepoDetector(t *testing.T) {
	for target, want := range map[string]bool{
		"/api/v1/repos/o/r": true, "/api/v1/repos/o/r/": true, "/api/v1/repos/o/r?/x/y": true, "/api/v1/repos/o/r/x/..": true,
		"/api/v1/repos/o/r/x/%2e%2e": true, "/api/v1/repos/o/r/x/%252e%252e": true, "/api/v1/repos/o/r/x%5c..%5c..": true, "/api/v1/orgs/o": true,
		"/api/v1/repos/o/r/keys/1": false, "/api/v1/repos/o/r/wiki/page/a%2Fb": false,
	} {
		if got := deletesRepo(target); got != want {
			t.Errorf("%s: %t, want %t", target, got, want)
		}
	}
}

// extraArgs are harmless arguments for tools that refuse the generic ones
// before sending anything.
var extraArgs = map[string]map[string]any{
	"create_pull_request_review": {"body": "x", "event": "COMMENT"},
	"reply_to_review_comment":    {"new_line": 1},
	"add_deploy_key":             {"key": "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIAABAgMEBQYHCAkKCwwNDg8QERITFBUWFxgZGhscHR4f"},
	"edit_repository":            {"description": "x"},
	"create_label":               {"color": "#ff0000"},
	"get_ci_status":              {"ref": "x"},
}

// valueFor builds a harmless argument that satisfies the schema.
func valueFor(name string, s *jsonschema.Schema) any {
	if len(s.Enum) > 0 {
		return s.Enum[0]
	}
	typ := s.Type
	if typ == "" && len(s.Types) > 0 {
		typ = s.Types[0]
	}
	switch typ {
	case "integer", "number":
		return 1
	case "boolean":
		return false
	case "array":
		if s.Items == nil {
			return []any{}
		}
		return []any{valueFor(name, s.Items)}
	case "object":
		out := map[string]any{}
		for k, p := range s.Properties {
			out[k] = valueFor(k, p)
		}
		return out
	}
	if s.Format == "date-time" || strings.Contains(name, "date") {
		return "2026-12-29T00:00:00Z"
	}
	if strings.HasSuffix(name, "_id") { // some IDs are numeric strings
		return "1"
	}
	return "x"
}

// With deletion disabled, no tool may send a DELETE that could reach a whole
// repository, whatever is put in its arguments. This calls every registered
// tool with every hostile value in every string argument.
func TestNoToolCanDeleteARepository(t *testing.T) {
	t.Setenv(destructiveVar, "")

	hostile := []string{
		"", ".", "..", "/", "//", "../..", "../../..", "../../../..", "x/../..", "x/../../..", "/..", "../",
		"%2e%2e", "%2E%2E%2F%2E%2E", "%2e%2e/%2e%2e/%2e%2e", "%252e%252e%252f%252e%252e", "..%2f..", "..%2f..%2f..",
		`..\..`, `..\..\..`, "..%5c..%5c..", "r?", "r?x=", "r#", "r%3f", "r%23", "r;", "r;/x", "r\x00", "r%00", "r\r\n", "r ", " ", "o/r", "o%2fr",
	}

	var mu sync.Mutex
	var current string
	harmlessDeletes := map[string]bool{}
	reached := map[string]bool{}
	hostileRun := false
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if !hostileRun {
			reached[current] = true
		}
		if r.Method == http.MethodDelete {
			if deletesRepo(r.RequestURI) {
				t.Errorf("%s sent DELETE %s", current, r.RequestURI)
			}
			if !hostileRun {
				harmlessDeletes[current] = true
			}
			// Also exercises the second attempt of the wiki tools.
			if strings.Contains(r.RequestURI, "/wiki/") {
				w.WriteHeader(404)
				return
			}
			w.WriteHeader(204)
			return
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "/version"):
			w.Write([]byte(`{"version":"17.0.3+gitea-1.22.0"}`))
		case strings.Contains(r.URL.Path, "/collaborators/") && !strings.HasSuffix(r.URL.Path, "/permission"):
			w.WriteHeader(204)
		default:
			w.Write([]byte(`{"id":1,"sha":"abc","full_name":"x/x","login":"me","permission":"read"}`))
		}
	}))
	defer backend.Close()

	cl, err := tools.NewClient(backend.URL, "t", "", backend.Client())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	st, ct := mcp.NewInMemoryTransports()
	ss, err := createServer(cl).Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "0"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()

	run := func(tool string, args map[string]any) string {
		// Errors are expected; only what reaches the backend matters.
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
		if err != nil || !res.IsError {
			return ""
		}
		return res.Content[0].(*mcp.TextContent).Text
	}
	for name, tool := range served(t, ctx, cs) {
		raw, err := json.Marshal(tool.InputSchema)
		if err != nil {
			t.Fatal(err)
		}
		var schema jsonschema.Schema
		if err := json.Unmarshal(raw, &schema); err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		current, hostileRun = name, false
		mu.Unlock()
		base := func() map[string]any {
			args := map[string]any{}
			for _, k := range schema.Required {
				args[k] = valueFor(k, schema.Properties[k])
			}
			maps.Copy(args, extraArgs[name])
			return args
		}
		// The authorized endpoint must be the one the call really uses.
		if out := run(name, base()); strings.Contains(out, "request refused") {
			t.Errorf("%s with harmless arguments: %s", name, out)
		}
		if mu.Lock(); !reached[name] && name != "help" {
			t.Errorf("%s sent no request with harmless arguments; the test does not cover it", name)
		}
		mu.Unlock()

		mu.Lock()
		hostileRun = true
		mu.Unlock()
		for k, p := range schema.Properties {
			if p.Type != "string" || len(p.Enum) > 0 {
				continue
			}
			for _, h := range hostile {
				args := base()
				args[k] = h
				run(name, args)
				// The same value in every string argument at once.
				for k2, p2 := range schema.Properties {
					if p2.Type == "string" && len(p2.Enum) == 0 {
						args[k2] = h
					}
				}
				run(name, args)
			}
		}
	}

	// Proof that the calls got as far as sending requests: every tool that
	// deletes something sends its DELETE when given harmless arguments.
	for _, name := range []string{
		"delete_wiki_page", "delete_file", "delete_label", "delete_milestone", "delete_release", "delete_release_attachment",
		"delete_issue_comment", "delete_issue_attachment", "remove_issue_label", "remove_issue_dependency", "remove_issue_blocking",
		"delete_branch_protection", "delete_deploy_key", "cancel_auto_merge", "remove_collaborator",
	} {
		if !harmlessDeletes[name] {
			t.Errorf("%s sent no DELETE with harmless arguments; the test does not cover it", name)
		}
		delete(harmlessDeletes, name)
	}
	for name := range harmlessDeletes {
		t.Errorf("%s sends DELETE requests but is not in the audited list", name)
	}
}

// Calls every tool against backends that fail in various ways and echo a
// secret. No error may contain it, and neither may a result that reports a
// failure as text.
func TestNoToolErrorContainsBackendText(t *testing.T) {
	t.Setenv(destructiveVar, "")
	const secret = "s3cr3t-Zx81"
	for name, answer := range map[string]http.HandlerFunc{
		"JSON message": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(403)
			w.Write([]byte(`{"message":"Authorization was\n token ` + secret + `","errors":["` + secret + `"]}`))
		},
		"page": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Debug", secret)
			w.WriteHeader(502)
			w.Write([]byte("<pre>\n" + secret + "\n</pre>"))
		},
		"not JSON": func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("oops " + secret)) },
		"wrong types": func(w http.ResponseWriter, r *http.Request) {
			w.Write([]byte(`{"id":"` + secret + `","sha":["` + secret + `"],"title":{"` + secret + `":1}}`))
		},
		"redirect": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", "https://user:"+secret+"@other.example/"+secret)
			w.WriteHeader(302)
		},
	} {
		t.Run(name, func(t *testing.T) {
			backend := httptest.NewServer(answer)
			defer backend.Close()
			cl, err := tools.NewClient(backend.URL, "unrelated", "17.0.3+gitea-1.22.0", backend.Client())
			if err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			st, ct := mcp.NewInMemoryTransports()
			ss, err := createServer(cl).Connect(ctx, st, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer ss.Close()
			cs, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "0"}, nil).Connect(ctx, ct, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer cs.Close()

			failed := 0
			for toolName, tool := range served(t, ctx, cs) {
				raw, _ := json.Marshal(tool.InputSchema)
				var schema jsonschema.Schema
				if err := json.Unmarshal(raw, &schema); err != nil {
					t.Fatal(err)
				}
				args := map[string]any{}
				for _, k := range schema.Required {
					args[k] = valueFor(k, schema.Properties[k])
				}
				maps.Copy(args, extraArgs[toolName])
				res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: toolName, Arguments: args})
				if err != nil {
					t.Fatal(err)
				}
				if res.IsError {
					failed++
				}
				// Raw logs and diffs are content, not errors.
				if !res.IsError && (toolName == "get_action_job_logs" || toolName == "get_pull_request_diff") {
					continue
				}
				if text := res.Content[0].(*mcp.TextContent).Text; strings.Contains(text, secret) {
					t.Errorf("%s: %s", toolName, text)
				}
			}
			if failed < 60 {
				t.Errorf("only %d tools failed; the test does not cover enough", failed)
			}
		})
	}
}

// The middleware is the last line of defence, here for a credential that the
// caller passed in an argument.
func TestToolErrorsAreRedacted(t *testing.T) {
	t.Setenv(destructiveVar, "")
	const secret = "0123456789abcdef0123456789abcdef01234567"
	cl, err := tools.NewClient("https://f.invalid", secret, "16.0.1+gitea-1.22.0", nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	st, ct := mcp.NewInMemoryTransports()
	ss, err := createServer(cl).Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "0"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "add_collaborator",
		Arguments: map[string]any{"owner": "o", "repo": "r", "collaborator": secret + "!", "permission": "read"}})
	if err != nil {
		t.Fatal(err)
	}
	if text := res.Content[0].(*mcp.TextContent).Text; strings.Contains(text, secret) || !strings.Contains(text, "[redacted]") {
		t.Errorf("got %s", text)
	}
}
