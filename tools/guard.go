// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package tools

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
)

// This file confines what the server can send to Forgejo.
//
//  1. repoEndpoint validates names before they become part of a path.
//  2. authorize records in the request context which method and path the
//     selected operation is for.
//  3. guardTransport compares every request that leaves the process with that
//     record, whoever built it: this package, the SDK or a redirect. Without a
//     record nothing is sent.
//  4. Redirects of anything but a read are not followed at all, and reads only
//     within the API of the configured server.

// ErrRequestRefused marks a request that was stopped here and never sent.
var ErrRequestRefused = errors.New("request refused by forgejo-mcp, nothing was sent")

// ErrRedirectRefused marks a redirect that was not followed. The server did
// get the original request, but answered it with the redirect only.
var ErrRedirectRefused = errors.New("the server answered with a redirect, which was not followed")

// refusal carries one of the errors above with a fixed reason.
type refusal struct {
	kind   error
	reason string
}

func (r *refusal) Error() string { return r.kind.Error() + ": " + r.reason }
func (r *refusal) Unwrap() error { return r.kind }

func refusedRedirect(reason string) error { return &refusal{ErrRedirectRefused, reason} }

const redirectAdvice = "check whether the repository was renamed, and that --server is the final address of the server"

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

// authorization is the one request an operation may send. A read may add a
// query and may be sent repeatedly for further pages.
type authorization struct {
	method string
	// path is the escaped path below the base of the server, "/api/v1/...".
	path string
}

type authorizationKey struct{}

// authorize returns a context that permits one method on one endpoint.
func authorize(ctx context.Context, method, endpoint string) (context.Context, error) {
	u, err := url.Parse(endpoint)
	if err != nil || !strings.HasPrefix(endpoint, apiPrefix) {
		return nil, &refusal{ErrRequestRefused, "invalid API path"}
	}
	return context.WithValue(ctx, authorizationKey{}, authorization{method: method, path: u.EscapedPath()}), nil
}

// repoDeletionKey is the context key under which DeleteRepository announces
// the one repository path it is about to delete.
type repoDeletionKey struct{}

func isRead(method string) bool { return method == http.MethodGet || method == http.MethodHead }

// guardTransport checks every request and withholds every error response
// before the SDK or this package can quote it.
type guardTransport struct {
	next http.RoundTripper
	// base is the configured address of the server.
	base *url.URL
}

// checkRequest decides whether a request may be sent.
func (g guardTransport) checkRequest(req *http.Request) error {
	refuse := func(reason string) error { return &refusal{ErrRequestRefused, reason} }
	// net/http sets Response only on requests caused by a redirect.
	redirected := req.Response != nil
	if redirected {
		refuse = func(string) error { return refusedRedirect(redirectAdvice) }
	}

	if req.URL.Scheme != g.base.Scheme || req.URL.Host != g.base.Host || (req.Host != "" && req.Host != g.base.Host) {
		return refuse("it is not for the configured server")
	}
	path, ok := strings.CutPrefix(req.URL.EscapedPath(), strings.TrimRight(g.base.EscapedPath(), "/"))
	if !ok || !strings.HasPrefix(path, apiPrefix) {
		return refuse("it is not for the API of the configured server")
	}
	for _, h := range []string{"X-HTTP-Method-Override", "X-HTTP-Method", "X-Method-Override"} {
		if req.Header.Get(h) != "" {
			return refuse("it overrides the HTTP method")
		}
	}
	if req.URL.Query().Has("_method") {
		return refuse("it overrides the HTTP method")
	}

	auth, ok := req.Context().Value(authorizationKey{}).(authorization)
	if !ok {
		return refuse("no operation has authorized it")
	}
	if req.Method != auth.method {
		return refuse("its method is not the one of the selected operation")
	}
	// A redirected read may end elsewhere in the API: that is how Forgejo
	// answers for a renamed repository.
	if path != auth.path && !(redirected && isRead(req.Method)) {
		return refuse("its path is not the one of the selected operation")
	}
	if redirected && !isRead(req.Method) {
		return refuse("")
	}

	if err := checkAPIPath(path[len(apiPrefix):], isRead(req.Method)); err != nil {
		return refuse(err.Error())
	}
	if isRead(req.Method) {
		return nil
	}
	if req.URL.RawQuery != "" || req.URL.Fragment != "" {
		return refuse("only reads may have a query")
	}
	if req.Method == http.MethodDelete {
		return g.checkDelete(req, path[len(apiPrefix):], refuse)
	}
	return nil
}

// checkAPIPath applies the rules for all paths and those for repositories.
func checkAPIPath(path string, read bool) error {
	// Reading the root directory of a repository ends in "contents/".
	if err := checkPathText(path, read); err != nil {
		return err
	}
	segments := strings.Split(path, "/")
	if segments[0] != "repos" || len(segments) < 3 {
		return nil
	}
	for i, field := range []string{"owner", "repo"} {
		name, err := url.PathUnescape(segments[i+1])
		if err != nil {
			return fmt.Errorf("invalid %s", field)
		}
		if err := ValidateName(field, name); err != nil {
			return err
		}
	}
	return nil
}

// checkDelete lets through what lies inside a repository. Organizations and
// accounts are always out of reach, whole repositories unless DeleteRepository
// announced this one and the operator allows it.
func (g guardTransport) checkDelete(req *http.Request, path string, refuse func(string) error) error {
	segments := strings.Split(path, "/")
	if segments[0] != "repos" || len(segments) < 3 {
		return refuse("it deletes something outside a repository")
	}
	if len(segments) == 3 {
		announced, _ := req.Context().Value(repoDeletionKey{}).(string)
		if !DestructiveEnabled() || announced != path {
			return refuse("deleting a whole repository is not allowed")
		}
	}
	return nil
}

func (g guardTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if err := g.checkRequest(req); err != nil {
		if req.Body != nil {
			req.Body.Close()
		}
		return nil, err
	}
	resp, err := g.next.RoundTrip(req)
	if err == nil && resp.StatusCode >= 300 {
		withholdBody(resp)
	}
	return resp, err
}

// checkRedirect is the redirect policy. The transport would refuse the same
// redirects; this stops them before a new request exists.
func checkRedirect(_ *http.Request, via []*http.Request) error {
	if !isRead(via[0].Method) {
		return refusedRedirect(redirectAdvice)
	}
	if len(via) >= 5 {
		return refusedRedirect("too many redirects")
	}
	return nil
}

// guardClient returns a copy of cl whose requests all pass the guard.
func guardClient(cl *http.Client, base *url.URL) *http.Client {
	guarded := *cl
	if guarded.Transport == nil {
		guarded.Transport = http.DefaultTransport
	}
	guarded.Transport = guardTransport{next: guarded.Transport, base: base}
	guarded.CheckRedirect = checkRedirect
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
	status, apiErr, err := c.sendStatusRequest(ctx, http.MethodDelete, endpoint, nil)
	if err == nil && apiErr != nil {
		err = apiErr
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

const redacted = "[redacted]"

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

// Redact removes what looks like a credential from text that is shown to a
// caller or logged. This is defence in depth on a best effort basis: patterns
// cannot find every credential. What keeps backend text out of errors is
// api_error.go.
//
// tokens are known secrets. Very short ones are only removed as whole words.
// Bare hexadecimal strings are otherwise kept, since commit hashes look like
// Forgejo tokens.
func Redact(s string, tokens ...string) string {
	for _, t := range tokens {
		if t == "" {
			continue
		}
		if len(t) < 8 {
			s = regexp.MustCompile(`(^|\W)`+regexp.QuoteMeta(t)+`(\W|$)`).ReplaceAllString(s, "${1}"+redacted+"${2}")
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
