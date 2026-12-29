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
		if out := Redact(keep, "tok12", ""); out != keep {
			t.Errorf("changed %q to %q", keep, out)
		}
	}
	var none *Client
	if out := none.Redact("bearer " + s); strings.Contains(out, s) {
		t.Error("nil client does not redact")
	}
}
