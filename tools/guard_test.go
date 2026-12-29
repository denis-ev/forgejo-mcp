// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package tools

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/raohwork/forgejo-mcp/types"
)

const destructiveVar = "FORGEJOMCP_ENABLE_DESTRUCTIVE"

var badNames = []string{"", ".", "..", "...", "a/b", "/", "a\\b", "%2e%2e", "%2f", "a%2Fb", "%252e", "r?", "r#", "a b", "a\n", "a\x00", "a\x7f", "ü", "r;x"}

func TestValidateName(t *testing.T) {
	for _, bad := range badNames {
		if ValidateName("repo", bad) == nil {
			t.Errorf("accepted %q", bad)
		}
		if _, err := repoEndpoint(bad, "r", "/x"); err == nil {
			t.Errorf("repoEndpoint accepted owner %q", bad)
		}
		if _, err := repoEndpoint("o", bad, "/x"); err == nil {
			t.Errorf("repoEndpoint accepted repo %q", bad)
		}
	}
	for _, good := range []string{"a", "my-repo", "a.b", ".github", "x_1", "A..b"} {
		if err := ValidateName("repo", good); err != nil {
			t.Errorf("%q: %v", good, err)
		}
	}
}

func TestCheckRequest(t *testing.T) {
	const base = "https://f.example/sub/api/v1/"
	check := func(ctx context.Context, method, url string) error {
		req, err := http.NewRequestWithContext(ctx, method, url, nil)
		if err != nil {
			t.Fatal(err)
		}
		return checkRequest(req)
	}
	bg := context.Background()
	t.Setenv(destructiveVar, "")

	for _, path := range []string{
		"repos/o/r", "repos/o/r/", "repos/o/r?x=/wiki/page/p", "repos/o/r#x", "repos/o/r/keys/1?x", "repos/o/r/keys/1#x",
		"repos/o/r/wiki/page/..", "repos/o/r/wiki/../..", "repos/o/r/wiki/%2e%2e/%2E%2E", "repos/o/r/wiki/page/%2e%2e%2f%2e%2e%2f%2e%2e",
		"repos/o/r/wiki/%252e%252e/%252e%252e", "repos/o/r/.", "repos/o/r//", "repos/o/r/x%5c..", "repos/o/r/x%00", "repos/o/r/x%0a",
		"repos/o/r%2fwiki", "repos/o%2fr/x", "repos/../r/x", "repos/o/%2e%2e/x", "repos/o", "repos",
		"orgs/o", "user/repos", "admin/users/u", "users/u", "teams/1", "repositories/42",
	} {
		if check(bg, "DELETE", base+path) == nil {
			t.Errorf("DELETE %s was let through", path)
		}
	}
	if check(bg, "DELETE", "https://f.example/o/r") == nil {
		t.Error("DELETE outside the API was let through")
	}
	for _, path := range []string{"repos/o/r/wiki/../x", "repos/o/%2e%2e", "repos/o/r%3Fx/issues", "repos/o/r//x"} {
		if check(bg, "POST", base+path) == nil {
			t.Errorf("POST %s was let through", path)
		}
	}
	for _, c := range [][2]string{
		{"DELETE", "repos/o/r/wiki/page/Home"}, {"DELETE", "repos/o/r/wiki/page/a%2Fb.-"}, {"DELETE", "repos/o/r/wiki/page/%C3%BCber%3F"},
		{"DELETE", "repos/o/r/branch_protections/release%2F%2A"}, {"DELETE", "repos/o/r/contents/a/b.txt"}, {"DELETE", "repos/o/r/keys/1"},
		{"GET", "repos/o/r"}, {"GET", "repos/o/r/contents/?ref=x"}, {"PATCH", "repos/o/r"}, {"POST", "user/repos"}, {"GET", "version"},
		{"GET", "repos/search?q=a/../b"}, {"GET", "repos/o/r/contents/100%25"},
	} {
		if err := check(bg, c[0], base+c[1]); err != nil {
			t.Errorf("%s %s refused: %v", c[0], c[1], err)
		}
	}

	// Deleting a repository needs the setting and the announcement, both.
	announced := context.WithValue(bg, repoDeletionKey{}, "repos/o/r")
	if check(announced, "DELETE", base+"repos/o/r") == nil {
		t.Error("announced deletion was let through while disabled")
	}
	t.Setenv(destructiveVar, "1")
	if check(bg, "DELETE", base+"repos/o/r") == nil {
		t.Error("unannounced deletion was let through")
	}
	if check(announced, "DELETE", base+"repos/o/other") == nil {
		t.Error("deletion of another repository was let through")
	}
	if err := check(announced, "DELETE", base+"repos/o/r"); err != nil {
		t.Errorf("announced and enabled deletion refused: %v", err)
	}
}

func countingServer(t *testing.T, h http.HandlerFunc) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var n atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		h(w, r)
	}))
	t.Cleanup(s.Close)
	return s, &n
}

func guardedClient(t *testing.T, s *httptest.Server, token string) *Client {
	t.Helper()
	cl, err := NewClient(s.URL, token, forgejo_version_to_test, s.Client())
	if err != nil {
		t.Fatal(err)
	}
	return cl
}

// The hand-written DELETE calls refuse bad names themselves, with a message
// about the argument and without relying on the transport.
func TestCustomDeletesRejectBadSegments(t *testing.T) {
	s, n := countingServer(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	cl := guardedClient(t, s, "tok")
	calls := map[string]func(owner, repo string) error{
		"wiki":       func(o, r string) error { return cl.MyDeleteWikiPage(o, r, "Home") },
		"attachment": func(o, r string) error { return cl.MyDeleteIssueAttachment(o, r, 1, 2) },
		"dependency": func(o, r string) error {
			_, err := cl.MyRemoveIssueDependency(o, r, 1, types.MyIssueMeta{})
			return err
		},
		"blocking":   func(o, r string) error { _, err := cl.MyRemoveIssueBlocking(o, r, 1, types.MyIssueMeta{}); return err },
		"protection": func(o, r string) error { return cl.MyDeleteBranchProtection(o, r, "main") },
		"auto merge": func(o, r string) error { return cl.MyCancelAutoMerge(o, r, 1) },
		"repository": func(o, r string) error { _, err := cl.DeleteRepository(context.Background(), o, r); return err },
	}
	for name, call := range calls {
		for _, bad := range badNames {
			for _, err := range []error{call(bad, "r"), call("o", bad)} {
				if err == nil || errors.Is(err, ErrRequestRefused) {
					t.Errorf("%s with %q: got %v, want a validation error", name, bad, err)
				}
			}
		}
	}
	for _, page := range []string{"", ".", "..", "../..", "a/../b", "a//b", "/a", "a/", "a\\..", "%2e%2e", "%2E%2e%2f..", "%252e%252e", "a\x00", "a\nb"} {
		if err := cl.MyDeleteWikiPage("o", "r", page); err == nil || errors.Is(err, ErrRequestRefused) {
			t.Errorf("wiki page %q: got %v, want a validation error", page, err)
		}
	}
	if err := cl.MyDeleteBranchProtection("o", "r", ""); err == nil {
		t.Error("empty rule name accepted")
	}
	if got := n.Load(); got != 0 {
		t.Errorf("%d requests were sent", got)
	}
}

func TestWikiPageNamesStayBelowWiki(t *testing.T) {
	var paths []string
	s, _ := countingServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "" {
			t.Errorf("page name became a query: %s", r.RequestURI)
		}
		paths = append(paths, r.URL.EscapedPath())
		w.WriteHeader(404)
	})
	cl := guardedClient(t, s, "tok")
	for _, page := range []string{"Home", "What?", "C#", "100% sure", "a/b", "a%2Fb.-", "x%2f?"} {
		before := len(paths)
		if err := cl.MyDeleteWikiPage("o", "r", page); !isNotFoundErr(err) {
			t.Errorf("%q: %v", page, err)
		}
		if len(paths) == before {
			t.Errorf("%q: no request", page)
		}
	}
	for _, p := range paths {
		if !strings.HasPrefix(p, "/api/v1/repos/o/r/wiki/page/") {
			t.Errorf("left the wiki: %s", p)
		}
	}
}

// 307 and 308 keep the method, so a redirect could turn an allowed DELETE into
// a repository deletion.
func TestRedirectedDeleteIsGuarded(t *testing.T) {
	for _, status := range []int{307, 308} {
		s, n := countingServer(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", "/api/v1/repos/o/r")
			w.WriteHeader(status)
		})
		cl := guardedClient(t, s, "tok")
		_, err := cl.DeleteDeployKey("o", "r", 1)
		if !errors.Is(err, ErrRequestRefused) || n.Load() != 1 {
			t.Errorf("%d: err=%v after %d requests", status, err, n.Load())
		}
	}
}

func TestSDKDeleteRepoIsAlwaysRefused(t *testing.T) {
	s, n := countingServer(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	cl := guardedClient(t, s, "tok")
	for _, value := range []string{"", "1"} {
		t.Setenv(destructiveVar, value)
		if _, err := cl.DeleteRepo("o", "r"); !errors.Is(err, ErrRequestRefused) {
			t.Errorf("flag %q: %v", value, err)
		}
	}
	t.Setenv(destructiveVar, "")
	if _, err := cl.DeleteRepository(context.Background(), "o", "r"); !errors.Is(err, ErrRequestRefused) {
		t.Errorf("DeleteRepository while disabled: %v", err)
	}
	if n.Load() != 0 {
		t.Errorf("%d requests were sent", n.Load())
	}
	t.Setenv(destructiveVar, "1")
	if status, err := cl.DeleteRepository(context.Background(), "o", "r"); err != nil || status != 204 || n.Load() != 1 {
		t.Errorf("enabled: status=%d err=%v requests=%d", status, err, n.Load())
	}
}

const fakeToken = "0123456789abcdef0123456789abcdef01234567"

func TestRedact(t *testing.T) {
	const s = "s3cr3tValue-0123456789"
	for _, in := range []string{
		"plain " + s, "https://user:" + s + "@host/x", "https://" + s + "@host/x", `Get "https://u:` + s + `@h/api": EOF`,
		"Authorization: token " + s, "authorization=Bearer " + s, `{"Authorization":["token ` + s + `"]}`, "bearer " + s, "Basic " + s,
		"Cookie: a=1; session=" + s, "token " + s, "access_token=" + s + "&x=1", `"password": "` + s + ` with spaces"`, "client_secret='" + s + "'",
		"api-key: " + s, "X-Forgejo-OTP: " + s, "-----BEGIN OPENSSH PRIVATE KEY-----\n" + s + "\n-----END OPENSSH PRIVATE KEY-----", "-----BEGIN PRIVATE KEY-----\n" + s,
	} {
		token := ""
		if strings.HasPrefix(in, "plain") {
			token = s // only recognizable because it is known
		}
		if out := Redact(in, token); strings.Contains(out, s) || !strings.Contains(out, redacted) {
			t.Errorf("%q -> %q", in, out)
		}
	}
	if out := Redact("x="+"a%2Fb%2Bcdefgh", "a/b+cdefgh"); strings.Contains(out, "cdefgh") {
		t.Errorf("escaped token kept: %s", out)
	}
	for _, keep := range []string{
		"token does not have at least one of required scope(s): [write:user]",
		"commit " + fakeToken + " not found",
		"https://git.example.com/o/r not reachable",
		"user does not exist [uid: 0, name: x]",
		"invalid basic information",
	} {
		if out := Redact(keep, "tok", ""); out != keep {
			t.Errorf("changed %q to %q", keep, out)
		}
	}
	var none *Client
	if out := none.Redact("bearer " + s); strings.Contains(out, s) {
		t.Error("nil client does not redact")
	}
}

func TestErrorBodiesAreSanitized(t *testing.T) {
	for name, c := range map[string]struct{ body, want string }{
		"message":     {`{"message":"scope write:user required, got token ` + fakeToken + `"}`, "scope write:user required"},
		"errors":      {`{"message":"m","errors":["one ` + fakeToken + `"]}`, "m"},
		"html":        {"<html>" + fakeToken + "</html>", "body withheld"},
		"other field": {`{"debug":"` + fakeToken + `"}`, ""},
		"array":       {`["` + fakeToken + `"]`, "body withheld"},
		"long":        {`{"message":"` + strings.Repeat("x", maxErrorText-10) + fakeToken + strings.Repeat("y", 5000) + `"}`, "xxx"},
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := countingServer(t, func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(403)
				w.Write([]byte(c.body))
			})
			cl := guardedClient(t, s, fakeToken)
			_, _, sdkErr := cl.GetRepo("o", "r")
			_, rawErr := cl.sendRawRequest("GET", "/api/v1/repos/o/r", nil)
			res, mergeErr := cl.MyMergePullRequest("o", "r", 1, MergePullRequestBody{Do: "merge"})
			if mergeErr != nil {
				t.Fatal(mergeErr)
			}
			for path, got := range map[string]string{
				"sdk": sdkErr.Error(), "custom": cl.sendSimpleRequest("GET", "/api/v1/repos/o/r", nil, nil).Error(),
				"raw": rawErr.Error(), "merge": res.Reason,
			} {
				// The first characters alone would show a cut token.
				if strings.Contains(got, fakeToken[:10]) {
					t.Errorf("%s leaks: %s", path, got)
				}
				if !strings.Contains(got, c.want) {
					t.Errorf("%s: missing %q in %q", path, c.want, got)
				}
				if len(got) > 2*maxErrorText {
					t.Errorf("%s: %d bytes", path, len(got))
				}
			}
		})
	}
}
