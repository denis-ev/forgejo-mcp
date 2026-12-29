// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
)

// This file confines what the server can send to Forgejo. Tool arguments end
// up in URL paths, so a crafted owner, repository or page name could otherwise
// turn a harmless call into a different one; the worst case is a DELETE that
// reaches the repository itself.
//
// There are two layers. repoEndpoint validates names before a path is built,
// because a '?' or '#' can no longer be recognized afterwards. guardTransport
// then checks every request that leaves the process, including those the SDK
// builds and those caused by redirects.

// ErrRequestRefused marks a request that was stopped here and never sent.
var ErrRequestRefused = errors.New("request refused by forgejo-mcp, nothing was sent")

const apiPrefix = "/api/v1/"

// DestructiveEnabled reports whether the operator allowed deleting whole
// repositories. Only the exact value 1 counts. It is read from the environment
// directly, not through viper, so that neither a command line flag nor a
// config file can switch it on.
func DestructiveEnabled() bool {
	return os.Getenv("FORGEJOMCP_ENABLE_DESTRUCTIVE") == "1"
}

var namePattern = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// ValidateName checks a user, organization or repository name before it is put
// in a URL path. Only the characters Forgejo allows in such names pass, which
// excludes slashes, backslashes, percent signs (and so anything encoded),
// '?', '#', spaces and control characters. Names made only of dots are
// refused because "." and ".." have a meaning in a path.
func ValidateName(field, value string) error {
	if value == "" {
		return fmt.Errorf("%s is required", field)
	}
	if !namePattern.MatchString(value) || strings.Trim(value, ".") == "" {
		return fmt.Errorf("%s %q is not a valid name; use letters, digits, '.', '_' and '-'", field, value)
	}
	return nil
}

// repoEndpoint builds an API path below a repository. Every hand-written
// endpoint must use it. String arguments for format must already be escaped.
func repoEndpoint(owner, repo, format string, args ...any) (string, error) {
	if err := ValidateName("owner", owner); err != nil {
		return "", err
	}
	if err := ValidateName("repo", repo); err != nil {
		return "", err
	}
	return apiPrefix + "repos/" + owner + "/" + repo + fmt.Sprintf(format, args...), nil
}

// fullyDecode removes percent-encoding until nothing changes, so that a value
// encoded twice cannot hide from the checks.
func fullyDecode(s string) string {
	for {
		d, err := url.PathUnescape(s)
		if err != nil || d == s {
			return s
		}
		s = d
	}
}

// checkPathText refuses text that could change the meaning of a path once
// decoded. Encoded slashes are allowed: nested wiki pages and branch rules
// such as "release/*" need them, and without dot or empty parts they can only
// make a path longer, never shorter.
func checkPathText(text string, allowEmpty bool) error {
	decoded := fullyDecode(text)
	for _, r := range decoded {
		if r < 0x20 || r == 0x7f || r == '\\' {
			return fmt.Errorf("the path contains a backslash or control character")
		}
	}
	for _, part := range strings.Split(decoded, "/") {
		if part == "." || part == ".." {
			return fmt.Errorf("the path contains a %q part", part)
		}
		if part == "" && !allowEmpty {
			return fmt.Errorf("the path contains an empty part")
		}
	}
	return nil
}

// repoDeletionKey is the context key under which DeleteRepository announces
// the one repository path it is about to delete.
type repoDeletionKey struct{}

// checkRequest decides whether a request may be sent.
func checkRequest(req *http.Request) error {
	escaped := req.URL.EscapedPath()
	i := strings.Index(escaped, apiPrefix)
	if i < 0 {
		// Not an API route, for example a redirected download.
		if req.Method == http.MethodDelete {
			return fmt.Errorf("DELETE outside the API")
		}
		return nil
	}
	path := escaped[i+len(apiPrefix):]

	// Reading the root directory of a repository ends in "contents/".
	if err := checkPathText(path, req.Method == http.MethodGet); err != nil {
		return err
	}
	segments := strings.Split(path, "/")
	isRepoRoute := segments[0] == "repos" && len(segments) >= 3
	if isRepoRoute {
		for i, field := range []string{"owner", "repo"} {
			name, err := url.PathUnescape(segments[i+1])
			if err != nil {
				return fmt.Errorf("invalid %s", field)
			}
			if err := ValidateName(field, name); err != nil {
				return err
			}
		}
	}

	if req.Method != http.MethodDelete {
		return nil
	}
	if req.URL.RawQuery != "" || req.URL.Fragment != "" {
		return fmt.Errorf("DELETE with a query or fragment")
	}
	// Every tool deletes something inside a repository. Whole repositories,
	// organizations and accounts are out of reach.
	if !isRepoRoute {
		return fmt.Errorf("DELETE outside a repository")
	}
	if len(segments) == 3 {
		announced, _ := req.Context().Value(repoDeletionKey{}).(string)
		if !DestructiveEnabled() || announced != path {
			return fmt.Errorf("deleting a whole repository is not allowed")
		}
	}
	return nil
}

// guardTransport applies checkRequest to every request, and sanitizes every
// error response before the SDK or this package can quote it.
type guardTransport struct{ next http.RoundTripper }

func (g guardTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if err := checkRequest(req); err != nil {
		if req.Body != nil {
			req.Body.Close()
		}
		return nil, fmt.Errorf("%w: %w", ErrRequestRefused, err)
	}
	resp, err := g.next.RoundTrip(req)
	if err != nil {
		return resp, err
	}
	if resp.StatusCode >= 400 {
		sanitizeErrorBody(resp, tokenOf(req))
	}
	return resp, nil
}

// guardClient returns a copy of cl whose requests all pass the guard.
func guardClient(cl *http.Client) *http.Client {
	guarded := *cl
	if guarded.Transport == nil {
		guarded.Transport = http.DefaultTransport
	}
	guarded.Transport = guardTransport{next: guarded.Transport}
	return &guarded
}

// DeleteRepository permanently deletes a repository. It is the only way
// through the guard for such a request, and only with DestructiveEnabled. The
// status is 0 when no response arrived.
func (c *Client) DeleteRepository(ctx context.Context, owner, repo string) (int, error) {
	endpoint, err := repoEndpoint(owner, repo, "")
	if err != nil {
		return 0, err
	}
	ctx = context.WithValue(ctx, repoDeletionKey{}, strings.TrimPrefix(endpoint, apiPrefix))
	status, data, err := c.sendStatusRequest(ctx, http.MethodDelete, endpoint, nil)
	if err == nil && status >= 400 {
		err = &httpStatusError{code: status, status: http.StatusText(status), message: apiErrorMessage(data)}
	}
	return status, err
}

// RepoOpenItems returns the number of open issues and pull requests. A count
// missing from the response is an error; the SDK would report it as zero.
func (c *Client) RepoOpenItems(owner, repo string) (issues, pulls int, err error) {
	endpoint, err := repoEndpoint(owner, repo, "")
	if err != nil {
		return 0, 0, err
	}
	var r struct {
		Issues *int `json:"open_issues_count"`
		Pulls  *int `json:"open_pr_counter"`
	}
	if err := c.sendSimpleRequest(http.MethodGet, endpoint, nil, &r); err != nil {
		return 0, 0, err
	}
	if r.Issues == nil || r.Pulls == nil {
		return 0, 0, fmt.Errorf("the server did not report the number of open issues and pull requests")
	}
	return *r.Issues, *r.Pulls, nil
}

// ---- redaction ----

const (
	redacted = "[redacted]"
	// maxErrorText bounds what is passed on from one error response.
	maxErrorText = 1000
	// minTokenLen keeps a very short token from mangling ordinary words.
	minTokenLen = 8
)

var redactions = []struct {
	re   *regexp.Regexp
	with string
}{
	// Credentials in a URL: scheme://user:password@host
	{regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.-]*://)[^/\s"'<>]*@`), "${1}" + redacted + "@"},
	{regexp.MustCompile(`(?s)-----BEGIN [A-Z ]*PRIVATE KEY-----.*?(-----END [A-Z ]*PRIVATE KEY-----|$)`), redacted},
	// Header lines, up to the end of the value.
	{regexp.MustCompile(`(?i)\b((?:proxy-)?authorization|(?:set-)?cookie|x-(?:forgejo|gitea)-otp)\b["']?\s*[:=]\s*["'\[]*[^\r\n"'\]]+`), "${1}: " + redacted},
	{regexp.MustCompile(`(?i)\b(bearer|basic)\s+[A-Za-z0-9._~+/=-]{16,}`), "${1} " + redacted},
	{regexp.MustCompile(`(?i)\b(token)\s+[A-Za-z0-9._~+/=-]{20,}`), "${1} " + redacted},
	// name=value and "name": "value"
	{regexp.MustCompile(`(?i)\b([\w-]*(?:token|password|passwd|secret|api[_-]?key|access[_-]?key|private[_-]?key)[\w-]*)["']?\s*[:=]\s*(?:"[^"]*"|'[^']*'|[^\s"'&,;]+)`), "${1}=" + redacted},
	// Tokens recognizable by their own shape.
	{regexp.MustCompile(`\b(?:gh[pousr]_[A-Za-z0-9]{16,}|github_pat_\w{16,}|glpat-[\w-]{16,}|eyJ[\w-]{8,}\.[\w-]{8,}(?:\.[\w-]*)?)`), redacted},
}

// Redact removes credentials from text that is shown to a caller or logged.
// tokens are known secrets, removed wherever they appear. Bare hexadecimal
// strings are otherwise kept, since commit hashes look like Forgejo tokens.
func Redact(s string, tokens ...string) string {
	for _, t := range tokens {
		if len(t) < minTokenLen {
			continue
		}
		s = strings.ReplaceAll(s, t, redacted)
		if q := url.QueryEscape(t); q != t {
			s = strings.ReplaceAll(s, q, redacted)
		}
	}
	for _, r := range redactions {
		s = r.re.ReplaceAllString(s, r.with)
	}
	return s
}

// Redact is the package function with the client's own token. It works on a
// nil client.
func (c *Client) Redact(s string) string {
	if c == nil {
		return Redact(s)
	}
	return Redact(s, c.token)
}

// tokenOf returns the credential of a request, without its scheme.
func tokenOf(req *http.Request) string {
	auth := req.Header.Get("Authorization")
	if _, token, ok := strings.Cut(auth, " "); ok {
		return token
	}
	return auth
}

// sanitizeErrorBody replaces the body of an error response with Forgejo's own
// message, redacted and bounded. Everything else is dropped: the SDK quotes a
// body it cannot parse in full, whatever a proxy or backend put there.
func sanitizeErrorBody(resp *http.Response, token string) {
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	resp.Body.Close()

	clean := func(s string) string {
		s = Redact(s, token) // before cutting, or half a secret could remain
		if r := []rune(s); len(r) > maxErrorText {
			s = string(r[:maxErrorText]) + "…"
		}
		return s
	}
	out := map[string]any{}
	if len(bytes.TrimSpace(data)) > 0 {
		var fields map[string]any
		if json.Unmarshal(data, &fields) != nil {
			out["message"] = fmt.Sprintf("HTTP %d without a readable error message (body withheld)", resp.StatusCode)
		}
		if m, ok := fields["message"].(string); ok {
			out["message"] = clean(m)
		}
		if list, ok := fields["errors"].([]any); ok {
			errs := []string{}
			for _, e := range list {
				if s, ok := e.(string); ok && len(errs) < 10 {
					errs = append(errs, clean(s))
				}
			}
			out["errors"] = errs
		}
		data, _ = json.Marshal(out)
	}
	resp.Body = io.NopCloser(bytes.NewReader(data))
	resp.ContentLength = int64(len(data))
	resp.Header.Del("Content-Length")
}
