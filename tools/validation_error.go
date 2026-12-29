// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.
//
// Copyright © 2025 Ronmi Ren <ronmi.ren@gmail.com>

package tools

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// schemaRegistry records the accepted input field names for every registered
// tool, keyed by tool name. The MCP SDK rejects unknown fields inside
// unmarshalSchema, before our handler is ever invoked, so the schema is no
// longer in scope at the point the error surfaces. Keeping this small index at
// registration time is what lets the middleware below name the accepted
// fields.
var schemaRegistry = struct {
	sync.RWMutex
	fields map[string][]string
}{fields: map[string][]string{}}

// registerSchemaFields indexes the accepted field names of a tool definition.
// Required fields are listed first, each group sorted alphabetically, so the
// resulting error messages are stable and lead with the fields a caller must
// supply.
func registerSchemaFields(t *mcp.Tool) {
	if t == nil || t.InputSchema == nil {
		return
	}
	schema, ok := t.InputSchema.(*jsonschema.Schema)
	if !ok || schema == nil {
		return
	}

	required := map[string]bool{}
	for _, name := range schema.Required {
		required[name] = true
	}

	var req, opt []string
	for name := range schema.Properties {
		if required[name] {
			req = append(req, name)
		} else {
			opt = append(opt, name)
		}
	}
	sort.Strings(req)
	sort.Strings(opt)

	schemaRegistry.Lock()
	defer schemaRegistry.Unlock()
	schemaRegistry.fields[t.Name] = append(req, opt...)
}

// acceptedFields returns the indexed field names for a tool.
func acceptedFields(tool string) []string {
	schemaRegistry.RLock()
	defer schemaRegistry.RUnlock()
	return schemaRegistry.fields[tool]
}

// knownAliases maps field names from the Forgejo/GitHub REST API to the
// equivalent parameter in this server, for cases where the names deliberately
// differ. A suggestion is only emitted if the target actually exists in the
// tool's schema, so an entry can never invent a field for a tool that lacks
// it.
var knownAliases = map[string]string{
	"do":          "style",
	"merge_style": "style",
	"pull_number": "index",
	"number":      "index",
	"body":        "message",
	"per_page":    "limit",
	"page_size":   "limit",
	"state":       "status",
}

// unknownFieldRe matches the jsonschema validation error text produced when
// additionalProperties:false rejects one or more unexpected keys (go-sdk
// v1.7.0+, via github.com/google/jsonschema-go). Earlier SDK versions
// rejected unknown fields during raw decode with a differently-worded
// "unknown field \"x\"" error; that path no longer exists since argument
// decoding now happens after schema validation and no longer disallows
// unknown fields itself.
var unknownFieldRe = regexp.MustCompile(`unexpected additional properties \[(.*)\]`)

// quotedNameRe extracts each individually-quoted property name from the
// bracketed list captured by unknownFieldRe.
var quotedNameRe = regexp.MustCompile(`"([^"]*)"`)

// enrichUnknownFieldError rewrites the SDK's terminal "unexpected additional
// properties" error into one that also names the accepted fields, and
// suggests a specific replacement when the rejected name is a known REST
// alias or a near miss.
//
// It returns err unchanged when the error is not an unknown-field error or
// when the tool's schema was never indexed, so unrelated failures pass through
// untouched.
func enrichUnknownFieldError(tool string, err error) error {
	if err == nil {
		return nil
	}

	m := unknownFieldRe.FindStringSubmatch(err.Error())
	if m == nil {
		return err
	}
	nameMatches := quotedNameRe.FindAllStringSubmatch(m[1], -1)
	if len(nameMatches) == 0 {
		return err
	}

	fields := acceptedFields(tool)
	if len(fields) == 0 {
		return err
	}

	var b strings.Builder
	if len(nameMatches) == 1 {
		bad := nameMatches[0][1]
		fmt.Fprintf(&b, "unknown field %q", bad)
		if tool != "" {
			fmt.Fprintf(&b, " for %s", tool)
		}
		if hint := suggestField(bad, fields); hint != "" {
			fmt.Fprintf(&b, " — did you mean %q?", hint)
		}
	} else {
		quoted := make([]string, len(nameMatches))
		for i, nm := range nameMatches {
			quoted[i] = fmt.Sprintf("%q", nm[1])
		}
		fmt.Fprintf(&b, "unknown fields %s", strings.Join(quoted, ", "))
		if tool != "" {
			fmt.Fprintf(&b, " for %s", tool)
		}
	}

	fmt.Fprintf(&b, "; expected one of: %s", strings.Join(fields, ", "))

	return fmt.Errorf("%s", b.String())
}

// withholdArgumentValues lists tools whose argument values are secrets. A
// schema type error for them (for example a private key passed as an array of
// lines) would echo the value back in the message, so it is replaced with a
// fixed text.
var withholdArgumentValues = map[string]bool{"add_deploy_key": true}

// withholdValuesError replaces a schema validation error that may quote an
// argument value. Unknown-field and missing-field errors name only keys, so
// they pass through for the usual enrichment. It returns err unchanged for
// tools not in withholdArgumentValues.
func withholdValuesError(tool string, err error) error {
	if err == nil || !withholdArgumentValues[tool] {
		return err
	}
	msg := err.Error()
	if !strings.HasPrefix(msg, `validating "arguments"`) ||
		strings.Contains(msg, "unexpected additional properties") ||
		strings.Contains(msg, "missing properties") {
		return err
	}
	return fmt.Errorf("invalid argument type for %s (values withheld); expected strings owner, repo, title, key and optional boolean read_only", tool)
}

// suggestField picks the most plausible replacement for a rejected field name.
// An explicit alias wins over a fuzzy match; fuzzy matches are only accepted
// when they are close enough to be worth printing.
func suggestField(bad string, fields []string) string {
	has := func(name string) bool {
		for _, f := range fields {
			if f == name {
				return true
			}
		}
		return false
	}

	if alias, ok := knownAliases[strings.ToLower(bad)]; ok && has(alias) {
		return alias
	}

	// Fall back to nearest neighbour by edit distance. The threshold scales
	// with the length of the input so that short names do not match everything.
	best, bestDist := "", -1
	limit := len(bad)/2 + 1
	if limit > 3 {
		limit = 3
	}
	for _, f := range fields {
		d := editDistance(strings.ToLower(bad), strings.ToLower(f))
		if d > limit {
			continue
		}
		if bestDist == -1 || d < bestDist {
			best, bestDist = f, d
		}
	}
	return best
}

// editDistance computes the Levenshtein distance between two strings.
func editDistance(a, b string) int {
	ar, br := []rune(a), []rune(b)
	prev := make([]int, len(br)+1)
	curr := make([]int, len(br)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ar); i++ {
		curr[0] = i
		for j := 1; j <= len(br); j++ {
			cost := 1
			if ar[i-1] == br[j-1] {
				cost = 0
			}
			curr[j] = min(prev[j]+1, min(curr[j-1]+1, prev[j-1]+cost))
		}
		prev, curr = curr, prev
	}
	return prev[len(br)]
}

// RedactErrorsMiddleware removes credentials from every tool error before it
// reaches the caller. Error responses are already sanitized by the transport;
// this also covers network errors, which quote the URL, and anything a handler
// adds. Successful results are left alone, since they carry repository content.
func RedactErrorsMiddleware(cl *Client) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			res, err := next(ctx, method, req)
			if err != nil {
				// Keep the original, whose type can carry a protocol code,
				// unless there is something to remove.
				if clean := cl.Redact(err.Error()); clean != err.Error() {
					err = fmt.Errorf("%s", clean)
				}
				return res, err
			}
			if result, ok := res.(*mcp.CallToolResult); ok && result.IsError {
				for i, c := range result.Content {
					if text, ok := c.(*mcp.TextContent); ok {
						clean := *text
						clean.Text = cl.Redact(text.Text)
						result.Content[i] = &clean
					}
				}
			}
			return res, nil
		}
	}
}

// ValidationErrorMiddleware returns MCP receiving middleware that enriches
// schema validation failures for tools/call.
//
// The unknown-field rejection happens inside the SDK's own argument
// validation, upstream of any tool handler, so this is the earliest point in
// our own code where the error can be observed and rewritten. As of go-sdk
// v1.7.0, a schema validation failure is not a protocol-level error: it comes
// back as a successful tools/call result with IsError set and the message in
// Content, so this middleware must rewrite that in place rather than the
// returned err (which stays nil for this case, per spec — see
// CallToolResult.IsError).
func ValidationErrorMiddleware() mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			res, err := next(ctx, method, req)
			if method != "tools/call" {
				return res, err
			}

			params, ok := req.GetParams().(*mcp.CallToolParamsRaw)
			if !ok {
				return res, err
			}

			if err != nil {
				return res, enrichUnknownFieldError(params.Name, withholdValuesError(params.Name, err))
			}

			result, ok := res.(*mcp.CallToolResult)
			if !ok || !result.IsError {
				return res, err
			}
			inner := result.GetError()
			if inner == nil {
				return res, err
			}
			if enriched := enrichUnknownFieldError(params.Name, withholdValuesError(params.Name, inner)); enriched != inner {
				result.Content = []mcp.Content{&mcp.TextContent{Text: enriched.Error()}}
			}
			return res, err
		}
	}
}
