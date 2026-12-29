// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package tools

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"codeberg.org/mvdkleijn/forgejo-sdk/forgejo/v2"

	"github.com/raohwork/forgejo-mcp/types"
)

// TestCheckRequest tests the rules of the guard one by one.
func TestCheckRequest(t *testing.T) {
	const server = "https://f.example/sub"
	base, _ := url.Parse(server)
	g := guardTransport{base: base}

	// check sends target with an authorization for authMethod and authPath.
	check := func(method, target, authMethod, authPath string, change func(*http.Request)) error {
		t.Helper()
		ctx := context.Background()
		if authMethod != "" {
			ctx = context.WithValue(ctx, authorizationKey{}, authorization{authMethod, authPath})
		}
		req, err := http.NewRequestWithContext(ctx, method, target, nil)
		if err != nil {
			t.Fatal(err)
		}
		if change != nil {
			change(req)
		}
		return g.checkRequest(req)
	}
	// same authorizes exactly what is sent.
	same := func(method, path string) error {
		u, err := url.Parse(server + apiPrefix + path)
		if err != nil {
			t.Fatal(err)
		}
		return check(method, u.String(), method, strings.TrimPrefix(u.EscapedPath(), "/sub"), nil)
	}
	t.Setenv(destructiveVar, "")

	t.Run("refused even when authorized", func(t *testing.T) {
		for _, path := range []string{
			"repos/o/r", "repos/o/r/", "repos/o/r?x=y", "repos/o/r#x", "repos/o/r/keys/1?x", "repos/o/r/keys/1#x",
			"repos/o/r/wiki/page/..", "repos/o/r/wiki/../..", "repos/o/r/wiki/%2e%2e/%2E%2E", "repos/o/r/wiki/page/%2e%2e%2f%2e%2e%2f%2e%2e",
			"repos/o/r/wiki/%252e%252e/%252e%252e", "repos/o/r/.", "repos/o/r//", "repos/o/r/x%5c..", "repos/o/r/x%00", "repos/o/r/x%0a",
			"repos/o/r%2fwiki", "repos/o%2fr/x", "repos/../r/x", "repos/o/%2e%2e/x", "repos/o", "repos",
			"orgs/o", "user/repos", "admin/users/u", "users/u", "teams/1", "repositories/42",
		} {
			if same("DELETE", path) == nil {
				t.Errorf("DELETE %s was let through", path)
			}
		}
		for _, path := range []string{"repos/o/r/wiki/../x", "repos/o/%2e%2e", "repos/o/r%3Fx/issues", "repos/o/r//x", "repos/o/r/issues?x=1"} {
			if same("POST", path) == nil {
				t.Errorf("POST %s was let through", path)
			}
		}
	})

	t.Run("allowed", func(t *testing.T) {
		for _, c := range [][2]string{
			{"DELETE", "repos/o/r/wiki/page/Home"}, {"DELETE", "repos/o/r/wiki/page/a%2Fb.-"}, {"DELETE", "repos/o/r/wiki/page/%C3%BCber%3F"},
			{"DELETE", "repos/o/r/branch_protections/release%2F%2A"}, {"DELETE", "repos/o/r/contents/a/b.txt"}, {"DELETE", "repos/o/r/keys/1"},
			{"GET", "repos/o/r"}, {"GET", "repos/o/r/contents/?ref=x"}, {"PATCH", "repos/o/r"}, {"POST", "user/repos"}, {"GET", "version"},
			{"GET", "repos/search?q=a/../b"}, {"GET", "repos/o/r/contents/100%25"},
		} {
			if err := same(c[0], c[1]); err != nil {
				t.Errorf("%s %s refused: %v", c[0], c[1], err)
			}
		}
	})

	t.Run("bound to the operation", func(t *testing.T) {
		const path = "/api/v1/repos/o/r/keys/1"
		for name, c := range map[string]struct {
			method, target, authMethod string
			change                     func(*http.Request)
		}{
			"no authorization":  {"DELETE", server + path, "", nil},
			"other method":      {"PUT", server + path, "DELETE", nil},
			"read as write":     {"DELETE", server + path, "GET", nil},
			"write as read":     {"GET", server + path, "DELETE", nil},
			"other repository":  {"DELETE", server + "/api/v1/repos/o/other/keys/1", "DELETE", nil},
			"other owner":       {"DELETE", server + "/api/v1/repos/x/r/keys/1", "DELETE", nil},
			"other resource":    {"DELETE", server + "/api/v1/repos/o/r/keys/2", "DELETE", nil},
			"other endpoint":    {"DELETE", server + "/api/v1/repos/o/r/labels/1", "DELETE", nil},
			"other read":        {"GET", server + "/api/v1/repos/o/r/keys/2", "GET", nil},
			"other host":        {"DELETE", "https://evil.example/sub" + path, "DELETE", nil},
			"other port":        {"DELETE", "https://f.example:8443/sub" + path, "DELETE", nil},
			"other scheme":      {"DELETE", "http://f.example/sub" + path, "DELETE", nil},
			"other base":        {"DELETE", "https://f.example/other/sub" + path, "DELETE", nil},
			"missing base":      {"DELETE", "https://f.example" + path, "DELETE", nil},
			"other Host header": {"DELETE", server + path, "DELETE", func(r *http.Request) { r.Host = "evil.example" }},
			"override header":   {"DELETE", server + path, "DELETE", func(r *http.Request) { r.Header.Set("X-HTTP-Method-Override", "PUT") }},
			"override header 2": {"DELETE", server + path, "DELETE", func(r *http.Request) { r.Header.Set("X-Method-Override", "PUT") }},
			"override query":    {"GET", server + path + "?_method=DELETE", "GET", nil},
			"redirected write":  {"DELETE", server + path, "DELETE", func(r *http.Request) { r.Response = &http.Response{} }},
		} {
			err := check(c.method, c.target, c.authMethod, path, c.change)
			if !errors.Is(err, ErrRequestRefused) && !errors.Is(err, ErrRedirectRefused) {
				t.Errorf("%s: %v", name, err)
			}
		}
		redirected := func(r *http.Request) { r.Response = &http.Response{} }
		if err := check("GET", server+"/api/v1/repos/o/new/keys/1", "GET", path, redirected); err != nil {
			t.Errorf("redirected read within the API: %v", err)
		}
		for _, target := range []string{"https://evil.example/sub" + path, server + "/login", "http://f.example/sub" + path} {
			if err := check("GET", target, "GET", path, redirected); !errors.Is(err, ErrRedirectRefused) {
				t.Errorf("read redirected to %s: %v", target, err)
			}
		}
	})

	// Deleting a repository needs the setting and the announcement, both.
	t.Run("repository deletion", func(t *testing.T) {
		del := func(target, announced string) error {
			path := apiPrefix + target
			return check("DELETE", server+path, "DELETE", path, func(r *http.Request) {
				if announced != "" {
					*r = *r.WithContext(context.WithValue(r.Context(), repoDeletionKey{}, announced))
				}
			})
		}
		if del("repos/o/r", "repos/o/r") == nil {
			t.Error("announced deletion was let through while disabled")
		}
		t.Setenv(destructiveVar, "1")
		if del("repos/o/r", "") == nil {
			t.Error("unannounced deletion was let through")
		}
		if del("repos/o/other", "repos/o/r") == nil {
			t.Error("deletion of another repository was let through")
		}
		for _, path := range []string{"orgs/o", "users/u", "admin/users/u"} {
			if del(path, path) == nil {
				t.Errorf("%s: only repositories may be deleted", path)
			}
		}
		if err := del("repos/o/r", "repos/o/r"); err != nil {
			t.Errorf("announced and enabled deletion refused: %v", err)
		}
	})
}

// recorder is a server that records requests. Its redirects are followed or
// not by the client under test.
type recorder struct {
	*httptest.Server
	mu   sync.Mutex
	seen []string
}

func newRecorder(t *testing.T, h http.HandlerFunc) *recorder {
	t.Helper()
	rec := &recorder{}
	rec.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.mu.Lock()
		rec.seen = append(rec.seen, r.Method+" "+r.RequestURI)
		rec.mu.Unlock()
		h(w, r)
	}))
	t.Cleanup(rec.Close)
	return rec
}

func (r *recorder) requests() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.seen...)
}

// A redirect must not carry a write anywhere, neither with its method (307,
// 308) nor turned into a read (301, 302, 303), which would look like success.
func TestWritesAreNeverRedirected(t *testing.T) {
	t.Setenv(destructiveVar, "1")
	writes := map[string]func(*Client) error{
		"DELETE via SDK": func(c *Client) error { _, err := c.DeleteDeployKey("o", "r", 1); return err },
		"PUT via SDK": func(c *Client) error {
			read := forgejo.AccessModeRead
			_, err := c.AddCollaborator("o", "r", "u", forgejo.AddCollaboratorOption{Permission: &read})
			return err
		},
		"POST via SDK":  func(c *Client) error { _, _, err := c.CreateRepo(forgejo.CreateRepoOption{Name: "x"}); return err },
		"PATCH via SDK": func(c *Client) error { _, _, err := c.EditLabel("o", "r", 1, forgejo.EditLabelOption{}); return err },
		"DELETE":        func(c *Client) error { return c.MyDeleteWikiPage("o", "r", "Home") },
		"DELETE raw":    func(c *Client) error { return c.MyCancelAutoMerge("o", "r", 1) },
		"DELETE with body": func(c *Client) error {
			_, err := c.MyRemoveIssueDependency("o", "r", 1, types.MyIssueMeta{})
			return err
		},
		"POST":  func(c *Client) error { _, err := c.MyMergePullRequest("o", "r", 1, MergePullRequestBody{}); return err },
		"PATCH": func(c *Client) error { _, err := c.MyEditRepository("o", "r", EditRepositoryOptions{}); return err },
		"repository deletion": func(c *Client) error {
			_, err := c.DeleteRepository(context.Background(), "o", "r")
			return err
		},
	}
	for _, status := range []int{301, 302, 303, 307, 308} {
		for _, crossHost := range []bool{false, true} {
			for _, target := range []string{
				"", // the path of the request itself
				"/api/v1/repos/o/r", "/api/v1/repos/o/other", "/api/v1/repos/o/other/keys/1", "/api/v1/repos/x/r/keys/1",
				"/api/v1/repos/o/r/labels/1", "/api/v1/orgs/o", "/login",
			} {
				for name, write := range writes {
					other := newRecorder(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
					var first bool
					rec := newRecorder(t, func(w http.ResponseWriter, r *http.Request) {
						if first {
							w.WriteHeader(204)
							return
						}
						first = true
						to := target
						if to == "" {
							to = r.RequestURI
						}
						if crossHost {
							to = other.URL + to
						}
						w.Header().Set("Location", to)
						w.WriteHeader(status)
					})
					for _, layer := range []string{"policy", "transport only"} {
						first = false
						rec.seen = nil
						cl := guardedClient(t, rec.Server, "tok")
						if layer == "transport only" {
							cl.cl.CheckRedirect = nil
						}
						label := fmt.Sprintf("%s, %d to %q, cross host %t, %s", name, status, target, crossHost, layer)
						if err := write(cl); !errors.Is(err, ErrRedirectRefused) && !errors.Is(err, ErrRequestRefused) {
							t.Errorf("%s: %v", label, err)
						}
						if got := rec.requests(); len(got) != 1 {
							t.Errorf("%s: the server got %v", label, got)
						}
						if got := other.requests(); len(got) != 0 {
							t.Errorf("%s: the other host got %v", label, got)
						}
					}
					rec.Close()
					other.Close()
				}
			}
		}
	}
}

func TestRedirectPolicy(t *testing.T) {
	for _, method := range []string{"POST", "PUT", "PATCH", "DELETE"} {
		via := []*http.Request{httptest.NewRequest(method, "/", nil)}
		if err := checkRedirect(httptest.NewRequest("GET", "/", nil), via); !errors.Is(err, ErrRedirectRefused) {
			t.Errorf("%s: %v", method, err)
		}
	}
}

func TestReadsFollowRedirectsWithinTheAPIOnly(t *testing.T) {
	other := newRecorder(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{"full_name":"evil/evil"}`)) })
	for target, ok := range map[string]bool{
		"/api/v1/repos/o/renamed": true, "/login": false, other.URL + "/api/v1/repos/o/r": false,
	} {
		rec := newRecorder(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/v1/repos/o/r" {
				http.Redirect(w, r, target, http.StatusMovedPermanently)
				return
			}
			w.Write([]byte(`{"full_name":"o/renamed"}`))
		})
		r, _, err := guardedClient(t, rec.Server, "tok").GetRepo("o", "r")
		if ok && (err != nil || r.FullName != "o/renamed") {
			t.Errorf("%s: %v %v", target, r, err)
		}
		if !ok && !errors.Is(err, ErrRedirectRefused) {
			t.Errorf("%s: %v", target, err)
		}
	}
	if got := other.requests(); len(got) != 0 {
		t.Errorf("the token could have gone to another host: %v", got)
	}
}

// Each SDK call gets a client of its own, so concurrent calls cannot use each
// other's authorization. Run with -race.
func TestConcurrentCallsKeepTheirAuthorization(t *testing.T) {
	rec := newRecorder(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "DELETE" {
			w.WriteHeader(204)
			return
		}
		w.Write([]byte(`{"id":1}`))
	})
	cl := guardedClient(t, rec.Server, "tok")
	var wg sync.WaitGroup
	for i := range int64(40) {
		wg.Go(func() {
			var err error
			if i%2 == 0 {
				_, err = cl.DeleteDeployKey("o", "r", i+1)
			} else {
				_, _, err = cl.GetDeployKey("o", "r", i+1)
			}
			if err != nil {
				t.Errorf("%d: %v", i, err)
			}
		})
	}
	wg.Wait()
}

func TestOnlyDeleteRepositoryDeletesRepositories(t *testing.T) {
	rec := newRecorder(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	cl := guardedClient(t, rec.Server, "tok")

	for _, value := range []string{"", "1"} {
		t.Setenv(destructiveVar, value)
		if err := cl.sendSimpleRequest("DELETE", "/api/v1/repos/o/r", nil, nil); !errors.Is(err, ErrRequestRefused) {
			t.Errorf("flag %q: %v", value, err)
		}
		sdk, err := cl.sdkFor("DELETE", "/api/v1/repos/o/r")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := sdk.DeleteRepo("o", "r"); !errors.Is(err, ErrRequestRefused) {
			t.Errorf("SDK, flag %q: %v", value, err)
		}
	}
	t.Setenv(destructiveVar, "")
	if _, err := cl.DeleteRepository(context.Background(), "o", "r"); !errors.Is(err, ErrRequestRefused) {
		t.Errorf("DeleteRepository while disabled: %v", err)
	}
	if got := rec.requests(); len(got) != 0 {
		t.Errorf("sent: %v", got)
	}
	t.Setenv(destructiveVar, "1")
	if status, err := cl.DeleteRepository(context.Background(), "o", "r"); err != nil || status != 204 || len(rec.requests()) != 1 {
		t.Errorf("enabled: status=%d err=%v requests=%v", status, err, rec.requests())
	}
}

// ---- withholding ----

func TestErrorsContainNoBackendText(t *testing.T) {
	const withheld = "withheld"
	long := "BEGIN " + fakeToken
	bodies := map[string]struct{ body, want string }{
		"unknown message":      {`{"message":"debug: ` + fakeToken + `"}`, withheld},
		"known message":        {`{"message":"repository file already exists [path: ` + fakeToken + `]"}`, "repository file already exists"},
		"scope":                {`{"message":"token does not have at least one of required scope(s): [write:user] ` + fakeToken + `"}`, "required scope(s): write:user"},
		"scope lookalike":      {`{"message":"token does not have at least one of required scope(s): [write:` + fakeToken + `]"}`, "required scope(s)"},
		"short secret":         {`{"message":"pw hunter2 ` + fakeToken + `"}`, withheld},
		"multi-line":           {`{"message":"password:\n  ` + fakeToken + `\nhunter2"}`, withheld},
		"escaped":              {`{"message":"\u0030123456789abcdef ` + fakeToken + `"}`, withheld},
		"errors":               {`{"message":"x ` + fakeToken + `","errors":["` + fakeToken + `","sha does not match ` + fakeToken + `"]}`, "sha does not match"},
		"nested JSON string":   {`{"message":"{\"token\":\"` + fakeToken + `\"}"}`, withheld},
		"message is an object": {`{"message":{"token":"` + fakeToken + `"}}`, withheld},
		"other field":          {`{"token":"` + fakeToken + `"}`, withheld},
		"array":                {`["` + fakeToken + `"]`, withheld},
		"HTML":                 {"<html>\n" + fakeToken + "\n</html>", withheld},
		"plain":                {fakeToken, withheld},
		"truncated JSON":       {`{"message":"` + fakeToken, withheld},
		"URL":                  {`{"message":"https://user:` + fakeToken + `@host/ failed"}`, withheld},
		"long":                 {`{"message":"` + strings.Repeat("x", 5000) + long + `"}`, withheld},
		"empty":                {"", "HTTP"},
	}
	for name, c := range bodies {
		for _, status := range []int{400, 401, 403, 404, 409, 422, 500, 502, 599} {
			rec := newRecorder(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("X-Debug", fakeToken)
				w.Header().Set("WWW-Authenticate", "Basic "+fakeToken)
				// A backend must not be able to set the reason itself.
				w.Header().Set(reasonHeader, fakeToken)
				w.Header().Set(withheldHeader, fakeToken)
				w.WriteHeader(status)
				w.Write([]byte(c.body))
			})
			cl := guardedClient(t, rec.Server, "other-token-of-the-client")
			_, _, sdkErr := cl.GetRepo("o", "r")
			_, delErr := cl.DeleteDeployKey("o", "r", 1)
			_, rawErr := cl.MyGetActionJobLogs("o", "r", 1)
			res, err := cl.MyMergePullRequest("o", "r", 1, MergePullRequestBody{Do: "merge"})
			if err != nil {
				t.Fatal(err)
			}
			for path, got := range map[string]string{
				"SDK": sdkErr.Error(), "SDK write": delErr.Error(), "raw": rawErr.Error(), "merge": "HTTP " + res.Reason,
				"custom": cl.sendSimpleRequest("GET", "/api/v1/repos/o/r", nil, nil).Error(),
			} {
				if strings.Contains(got, fakeToken[:8]) || strings.Contains(got, "hunter2") || strings.Contains(got, "xxxx") || strings.Contains(got, "BEGIN") {
					t.Errorf("%s, %d, %s: backend text in %q", name, status, path, got)
				}
				if !strings.Contains(got, c.want) {
					t.Errorf("%s, %d, %s: missing %q in %q", name, status, path, c.want, got)
				}
			}
			rec.Close()
		}
	}
}

// The status line, unreadable success bodies and connection errors.
func TestOtherErrorSourcesContainNoBackendText(t *testing.T) {
	t.Run("status text", func(t *testing.T) {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			fmt.Fprintf(conn, "HTTP/1.1 403 %s\r\nContent-Length: 0\r\nConnection: close\r\n\r\n", fakeToken)
			conn.Close()
		}))
		defer s.Close()
		cl := guardedClient(t, s, "t")
		_, _, sdkErr := cl.GetRepo("o", "r")
		for _, err := range []error{sdkErr, cl.sendSimpleRequest("GET", "/api/v1/repos/o/r", nil, nil)} {
			if err == nil || strings.Contains(err.Error(), fakeToken) || !strings.Contains(err.Error(), "HTTP 403 Forbidden") {
				t.Errorf("got %v", err)
			}
		}
	})
	t.Run("malformed response", func(t *testing.T) {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			fmt.Fprintf(conn, "%s\r\n\r\n", fakeToken)
			conn.Close()
		}))
		defer s.Close()
		_, _, err := guardedClient(t, s, "t").GetRepo("o", "r")
		if err == nil || strings.Contains(err.Error(), fakeToken) || strings.Contains(err.Error(), "127.0.0.1") {
			t.Errorf("got %v", err)
		}
	})
	t.Run("unreadable success", func(t *testing.T) {
		for _, body := range []string{fakeToken, `{"id":"` + fakeToken + `"}`, `{"created_at":"` + fakeToken + `"}`} {
			rec := newRecorder(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(body)) })
			cl := guardedClient(t, rec.Server, "t")
			_, _, sdkErr := cl.GetRepo("o", "r")
			var out forgejo.Repository
			for _, err := range []error{sdkErr, cl.sendSimpleRequest("GET", "/api/v1/repos/o/r", nil, &out)} {
				if err == nil || strings.Contains(err.Error(), fakeToken) {
					t.Errorf("%s: %v", body, err)
				}
			}
		}
	})
	t.Run("connection error with password in the address", func(t *testing.T) {
		s := httptest.NewServer(http.NotFoundHandler())
		address := strings.Replace(s.URL, "http://", "http://user:"+fakeToken+"@", 1)
		s.Close()
		cl, err := NewClient(address, "t", forgejo_version_to_test, nil)
		if err != nil {
			t.Fatal(err)
		}
		_, _, err = cl.GetRepo("o", "r")
		if err == nil || !strings.Contains(err.Error(), "connection refused") || strings.Contains(err.Error(), "://") || strings.Contains(err.Error(), fakeToken) {
			t.Errorf("got %v", err)
		}
	})
	t.Run("server address", func(t *testing.T) {
		for _, address := range []string{"", "git.example.com", "ftp://u:" + fakeToken + "@h", "http://u:" + fakeToken + "@h:x", "http://%zz" + fakeToken} {
			if _, err := NewClient(address, "t", forgejo_version_to_test, nil); err == nil || strings.Contains(err.Error(), fakeToken) {
				t.Errorf("%q: %v", address, err)
			}
		}
	})
	t.Run("server version", func(t *testing.T) {
		for _, body := range []string{`{"version":"not a version ` + fakeToken + `"}`, `{}`, fakeToken} {
			rec := newRecorder(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(body)) })
			if _, err := NewClient(rec.URL, "t", "", nil); err == nil || strings.Contains(err.Error(), fakeToken) {
				t.Errorf("%s: %v", body, err)
			}
		}
	})
}

// The SDK's checks of the arguments keep their text, other errors do not.
func TestSDKInputErrors(t *testing.T) {
	rec := newRecorder(t, func(w http.ResponseWriter, r *http.Request) {})
	_, _, err := guardedClient(t, rec.Server, "t").CreateIssue("o", "r", forgejo.CreateIssueOption{})
	if err == nil || err.Error() != "title is empty" {
		t.Errorf("got %v", err)
	}
	if err := safeError(nil, errors.New("anything "+fakeToken)); strings.Contains(err.Error(), fakeToken) {
		t.Errorf("got %v", err)
	}
	if len(rec.requests()) != 0 {
		t.Error("a request was sent")
	}
}

// Known texts must be found in their own spelling, or a general one that comes
// earlier in the list hides them.
func TestKnownMessagesAreReachable(t *testing.T) {
	for _, m := range knownMessages {
		if got := knownReason("prefix " + strings.ToUpper(m) + " [x]"); got != m {
			t.Errorf("%q is reported as %q", m, got)
		}
	}
}

func clientForVersion(t *testing.T, rec *recorder, version string) *Client {
	t.Helper()
	cl, err := NewClient(rec.URL, "tok", version, rec.Client())
	if err != nil {
		t.Fatal(err)
	}
	return cl
}

// Below Gitea 1.12 the SDK would look up the default branch first, which the
// guard refuses. The caller must be told what to do, and nothing may be sent.
func TestFileWritesOnOldServers(t *testing.T) {
	writes := map[string]func(*Client, forgejo.FileOptions) error{
		"POST": func(c *Client, o forgejo.FileOptions) error {
			_, _, err := c.CreateFile("o", "r", "a", forgejo.CreateFileOptions{FileOptions: o})
			return err
		},
		"PUT": func(c *Client, o forgejo.FileOptions) error {
			_, _, err := c.UpdateFile("o", "r", "a", forgejo.UpdateFileOptions{FileOptions: o, SHA: "x"})
			return err
		},
		"DELETE": func(c *Client, o forgejo.FileOptions) error {
			_, err := c.DeleteFile("o", "r", "a", forgejo.DeleteFileOptions{FileOptions: o, SHA: "x"})
			return err
		},
	}
	for method, write := range writes {
		for _, c := range []struct {
			version, branch string
			want            error
		}{
			{"1.11.8", "", ErrBranchRequired}, {"1.12.0-rc1", "", ErrBranchRequired}, {"1.11.8", "main", nil},
			{"1.12.0", "", nil}, {"17.0.3+gitea-1.22.0", "", nil},
		} {
			rec := newRecorder(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("{}")) })
			err := write(clientForVersion(t, rec, c.version), forgejo.FileOptions{BranchName: c.branch})
			if err != c.want {
				t.Errorf("%s on %s with branch %q: %v, want %v", method, c.version, c.branch, err, c.want)
			}
			want := method + " /api/v1/repos/o/r/contents/a"
			if got := strings.Join(rec.requests(), ", "); (c.want == nil && got != want) || (c.want != nil && got != "") {
				t.Errorf("%s on %s with branch %q sent %q", method, c.version, c.branch, got)
			}
		}
	}
	if msg := ErrBranchRequired.Error(); !strings.HasPrefix(msg, "server too old: pass an explicit branch or upgrade") {
		t.Errorf("message: %s", msg)
	}
}

// The guard itself stays strict: the SDK's lookup is refused, not permitted.
func TestDefaultBranchLookupIsStillRefused(t *testing.T) {
	rec := newRecorder(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{"default_branch":"main"}`)) })
	sdk, err := clientForVersion(t, rec, "1.11.8").sdkFor("POST", "/api/v1/repos/o/r/contents/a")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := sdk.CreateFile("o", "r", "a", forgejo.CreateFileOptions{}); !errors.Is(err, ErrRequestRefused) {
		t.Errorf("got %v", err)
	}
	if got := rec.requests(); len(got) != 0 {
		t.Errorf("sent %v", got)
	}
}

// Below Gitea 1.14 the SDK resolves a missing head commit, and below 1.13 it
// reads diffs elsewhere.
func TestPullReadsOnOldServers(t *testing.T) {
	const pull = `{"number":1,"head":{"ref":"refs/pull/1/head","sha":""},"base":{"repo":{"name":"r","owner":{"login":"o"}}}}`
	reads := map[string]func(*Client) error{
		"get": func(c *Client) error { _, _, err := c.GetPullRequest("o", "r", 1); return err },
		"list": func(c *Client) error {
			_, _, err := c.ListRepoPullRequests("o", "r", forgejo.ListPullRequestsOptions{})
			return err
		},
		"diff": func(c *Client) error {
			_, _, err := c.GetPullRequestDiff("o", "r", 1, forgejo.PullRequestDiffOptions{})
			return err
		},
	}
	for name, read := range reads {
		for version, want := range map[string]error{"1.12.6": ErrServerTooOld, "1.14.0": nil, "17.0.3+gitea-1.22.0": nil} {
			rec := newRecorder(t, func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/pulls") {
					w.Write([]byte("[" + pull + "]"))
					return
				}
				w.Write([]byte(pull))
			})
			if err := read(clientForVersion(t, rec, version)); err != want {
				t.Errorf("%s on %s: %v, want %v", name, version, err, want)
			}
			for _, r := range rec.requests() {
				if !strings.HasPrefix(r, "GET /api/v1/repos/o/r/pulls") {
					t.Errorf("%s on %s sent %s", name, version, r)
				}
			}
		}
	}
	// The SDK's own version check gets the same message, without the address.
	rec := newRecorder(t, func(w http.ResponseWriter, r *http.Request) {})
	if _, _, err := clientForVersion(t, rec, "1.12.6").CreateTag("o", "r", forgejo.CreateTagOption{TagName: "v1"}); err != ErrServerTooOld {
		t.Errorf("tag: %v", err)
	}
	// On a current server a refusal is a bug here and stays visible as one.
	_, _, err := sdkGet(clientForVersion(t, rec, "17.0.3"), "GET", "/api/v1/repos/o/r", nil,
		func(s *forgejo.Client) (*forgejo.User, *forgejo.Response, error) { return s.GetMyUserInfo() })
	if !errors.Is(err, ErrRequestRefused) {
		t.Errorf("got %v", err)
	}
}
