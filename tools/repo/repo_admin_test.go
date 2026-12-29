// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package repo

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/raohwork/forgejo-mcp/tools"
)

// fakeForge is a small stateful Forgejo with one repository, o/r. override
// answers a request itself by returning true.
type fakeForge struct {
	repo      map[string]any
	exists    bool
	collab    map[string]string // direct collaborators and their setting
	effective map[string]string // access from other sources, if higher
	override  func(r keyReq, w http.ResponseWriter) bool
	*keyServer
}

func reply(w http.ResponseWriter, status int, body any) {
	w.WriteHeader(status)
	if body != nil {
		json.NewEncoder(w).Encode(body)
	}
}

func message(s string) map[string]string { return map[string]string{"message": s} }

func newFakeForge(t *testing.T) *fakeForge {
	t.Helper()
	f := &fakeForge{
		repo: map[string]any{
			"id": 42, "name": "r", "full_name": "o/r", "private": true, "empty": true,
			"default_branch": "main", "clone_url": "https://f/o/r.git", "ssh_url": "ssh://f/o/r.git",
			"open_issues_count": 0, "open_pr_counter": 0, "release_counter": 3, "size": 77,
		},
		exists:    true,
		collab:    map[string]string{},
		effective: map[string]string{},
	}
	f.keyServer = newKeyServer(t, func(r keyReq, w http.ResponseWriter) {
		if f.override != nil && f.override(r, w) {
			return
		}
		path := strings.TrimPrefix(r.path, "/api/v1")
		const collabs = "/repos/o/r/collaborators"
		switch {
		case path == "/user":
			reply(w, 200, map[string]any{"id": 1, "login": "me"})
		case strings.HasPrefix(path, "/orgs/"):
			if path == "/orgs/someorg" {
				reply(w, 200, map[string]any{"id": 5, "username": "someorg"})
				return
			}
			reply(w, 404, message("no org"))
		case r.method == "POST" && (path == "/user/repos" || strings.HasPrefix(path, "/org/")):
			owner := "me"
			if path != "/user/repos" {
				owner = strings.Split(path, "/")[2]
				f.repo["permissions"] = map[string]bool{"admin": true, "push": true, "pull": true}
			}
			f.repo["name"] = r.body["name"]
			f.repo["full_name"] = fmt.Sprintf("%s/%s", owner, r.body["name"])
			f.repo["private"] = r.body["private"]
			reply(w, 201, f.repo)
		case path == collabs:
			var users []any
			for u := range f.collab {
				users = append(users, map[string]any{"login": u})
			}
			reply(w, 200, users)
		case strings.HasSuffix(path, "/permission"):
			user := strings.Split(path, "/")[5]
			access := "none"
			if a, ok := f.collab[user]; ok {
				access = a
			}
			if a, ok := f.effective[user]; ok {
				access = a
			}
			reply(w, 200, map[string]any{"permission": access})
		case strings.HasPrefix(path, collabs+"/"):
			user := strings.TrimPrefix(path, collabs+"/")
			_, is := f.collab[user]
			switch r.method {
			case "GET":
				if is {
					reply(w, 204, nil)
				} else {
					reply(w, 404, nil)
				}
			case "PUT":
				f.collab[user], _ = r.body["permission"].(string)
				reply(w, 204, nil)
			case "DELETE":
				delete(f.collab, user)
				reply(w, 204, nil)
			}
		case path == "/repositories/42" && !f.exists:
			reply(w, 404, message("gone"))
		case strings.HasPrefix(path, "/repos/"), path == "/repositories/42":
			if r.method == "DELETE" {
				f.exists = false
				reply(w, 204, nil)
				return
			}
			if !f.exists {
				reply(w, 404, message("gone"))
				return
			}
			reply(w, 200, f.repo)
		default:
			t.Errorf("unexpected request %s %s", r.method, r.path)
			reply(w, 500, nil)
		}
	})
	return f
}

// writes lists every request that is not a GET.
func (f *fakeForge) writes() []keyReq {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []keyReq
	for _, r := range f.reqs {
		if r.method != "GET" {
			out = append(out, r)
		}
	}
	return out
}

func call[P any](t *testing.T, h mcp.ToolHandlerFor[P, any], p P) (string, error) {
	t.Helper()
	res, _, err := h(context.Background(), nil, p)
	if err != nil {
		return "", err
	}
	return textOf(t, res), nil
}

func wantAll(t *testing.T, got string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(got, w) {
			t.Errorf("missing %q in: %s", w, got)
		}
	}
}

func wantErr(t *testing.T, err error, wants ...string) {
	t.Helper()
	if err == nil {
		t.Fatal("no error")
	}
	wantAll(t, err.Error(), wants...)
}

func (f *fakeForge) wantNoWrites(t *testing.T) {
	t.Helper()
	if w := f.writes(); len(w) != 0 {
		t.Errorf("writes were sent: %v", w)
	}
}

// failOn answers method+path suffix with status and a message.
func failOn(method, suffix string, status int, msg string) func(keyReq, http.ResponseWriter) bool {
	return func(r keyReq, w http.ResponseWriter) bool {
		if r.method != method || !strings.HasSuffix(r.path, suffix) {
			return false
		}
		reply(w, status, message(msg))
		return true
	}
}

// moved redirects the repository to its new name, as Forgejo does after a
// rename.
func moved(r keyReq, w http.ResponseWriter) bool {
	switch {
	case strings.HasPrefix(r.path, "/api/v1/repos/o/r"):
		w.Header().Set("Location", "/api/v1/new-location")
		w.WriteHeader(301)
	case r.path == "/api/v1/new-location":
		reply(w, 200, map[string]any{"id": 42, "full_name": "o/renamed"})
	default:
		return false
	}
	return true
}

// ---- create_repository ----

func TestCreateRepository(t *testing.T) {
	cases := []struct {
		name    string
		p       CreateRepositoryParams
		path    string
		private bool
		want    []string
	}{
		{"private by default", CreateRepositoryParams{Name: "x"}, "/api/v1/user/repos", true, []string{"me/x", "private", "main", "empty", "https://f/", "ssh://f/"}},
		{"explicit true", CreateRepositoryParams{Name: "x", Private: ptr(true)}, "/api/v1/user/repos", true, []string{"private"}},
		{"explicit public", CreateRepositoryParams{Name: "x", Private: ptr(false)}, "/api/v1/user/repos", false, []string{"This repository is PUBLIC"}},
		{"own login", CreateRepositoryParams{Name: "x", Owner: "ME"}, "/api/v1/user/repos", true, []string{"me/x"}},
		{"organization", CreateRepositoryParams{Name: "x", Owner: "someorg"}, "/api/v1/org/someorg/repos", true, []string{"someorg/x", "Access of me: admin"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFakeForge(t)
			out, err := call(t, CreateRepositoryImpl{Client: f.client(t)}.Handler(), c.p)
			if err != nil {
				t.Fatal(err)
			}
			w := f.writes()
			if len(w) != 1 || w[0].method != "POST" || w[0].path != c.path {
				t.Fatalf("writes %v", w)
			}
			if got, ok := w[0].body["private"]; !ok || got != c.private {
				t.Errorf("private sent as %v", got)
			}
			if c.private && strings.Contains(out, "PUBLIC") {
				t.Errorf("private repo called public: %s", out)
			}
			wantAll(t, out, c.want...)
			if strings.Contains(f.methods(), "/admin/") {
				t.Errorf("admin endpoint used: %s", f.methods())
			}
		})
	}
}

func TestCreateRepositoryPassesOptions(t *testing.T) {
	f := newFakeForge(t)
	_, err := call(t, CreateRepositoryImpl{Client: f.client(t)}.Handler(), CreateRepositoryParams{
		Name: "x", Description: "d", DefaultBranch: "trunk", AutoInit: true, Gitignores: "Go", License: "MIT", Readme: "Default"})
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range map[string]any{"description": "d", "default_branch": "trunk", "auto_init": true, "gitignores": "Go", "license": "MIT", "readme": "Default"} {
		if got := f.writes()[0].body[k]; got != v {
			t.Errorf("%s = %v, want %v", k, got, v)
		}
	}
}

func TestCreateRepositoryRejectsBeforeAnyRequest(t *testing.T) {
	f := newFakeForge(t)
	h := CreateRepositoryImpl{Client: f.client(t)}.Handler()
	for _, p := range []CreateRepositoryParams{
		{Name: ""}, {Name: "."}, {Name: ".."}, {Name: "-"}, {Name: "a b"}, {Name: "a/b"}, {Name: "ü"}, {Name: "a\n"},
		{Name: "x.git"}, {Name: "x.WIKI"}, {Name: "x.rss"}, {Name: "x.atom"}, {Name: strings.Repeat("a", 101)},
		{Name: "x", Owner: "a/b"}, {Name: "x", Owner: ".."},
		{Name: "x", Description: strings.Repeat("d", 2049)}, {Name: "x", DefaultBranch: strings.Repeat("b", 101)},
		{Name: "x", License: "MIT"}, {Name: "x", Gitignores: "Go"}, {Name: "x", Readme: "Default"},
	} {
		if _, err := call(t, h, p); err == nil {
			t.Errorf("accepted %+v", p)
		}
	}
	if len(f.reqs) != 0 {
		t.Errorf("requests sent: %s", f.methods())
	}
}

func TestCreateRepositoryErrors(t *testing.T) {
	for _, c := range []struct {
		status int
		want   string
	}{
		{401, "missing or invalid"}, {403, "scope"}, {409, "already exists"}, {413, "quota"}, {422, "reserved name"},
		{500, "UNKNOWN"}, {200, "not the expected success status"},
	} {
		f := newFakeForge(t)
		f.override = failOn("POST", "/user/repos", c.status, "server says so")
		_, err := call(t, CreateRepositoryImpl{Client: f.client(t)}.Handler(), CreateRepositoryParams{Name: "x"})
		wantErr(t, err, c.want)
		if strings.Contains(err.Error(), "server says so") {
			t.Errorf("an unknown message was passed on: %v", err)
		}

	}

	t.Run("unknown organization", func(t *testing.T) {
		f := newFakeForge(t)
		f.override = failOn("POST", "/repos", 404, "nope")
		_, err := call(t, CreateRepositoryImpl{Client: f.client(t)}.Handler(), CreateRepositoryParams{Name: "x", Owner: "denis"})
		wantErr(t, err, "belongs to me")
	})
	t.Run("account lookup fails", func(t *testing.T) {
		f := newFakeForge(t)
		f.override = failOn("GET", "/user", 403, "scope")
		_, err := call(t, CreateRepositoryImpl{Client: f.client(t)}.Handler(), CreateRepositoryParams{Name: "x"})
		wantErr(t, err, "nothing was created")
		f.wantNoWrites(t)
	})
	t.Run("visibility mismatch says it exists", func(t *testing.T) {
		f := newFakeForge(t)
		f.override = func(r keyReq, w http.ResponseWriter) bool {
			if r.method != "GET" || r.path != "/api/v1/repos/me/x" {
				return false
			}
			reply(w, 200, map[string]any{"full_name": "me/x", "private": false})
			return true
		}
		_, err := call(t, CreateRepositoryImpl{Client: f.client(t)}.Handler(), CreateRepositoryParams{Name: "x"})
		wantErr(t, err, "WAS CREATED", "private=false")
	})
	t.Run("read-back failure says it exists", func(t *testing.T) {
		f := newFakeForge(t)
		f.override = failOn("GET", "/repos/me/x", 500, "boom")
		_, err := call(t, CreateRepositoryImpl{Client: f.client(t)}.Handler(), CreateRepositoryParams{Name: "x"})
		wantErr(t, err, "WAS CREATED")
	})
}

// ---- collaborators ----

func TestListCollaborators(t *testing.T) {
	f := newFakeForge(t)
	h := ListCollaboratorsImpl{Client: f.client(t)}.Handler()
	out, err := call(t, h, ListCollaboratorsParams{Owner: "o", Repo: "r"})
	if err != nil {
		t.Fatal(err)
	}
	wantAll(t, out, "No direct collaborators", "not listed")
	wantAll(t, f.reqs[0].query, "limit=20")

	f.collab["agent"] = "write"
	f.override = func(r keyReq, w http.ResponseWriter) bool {
		w.Header().Set("X-Total-Count", "9")
		return false
	}
	out, err = call(t, h, ListCollaboratorsParams{Owner: "o", Repo: "r", Page: 2, Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	wantAll(t, out, "- agent", "Showing 1 of 9", "get_collaborator_permission")
	wantAll(t, f.reqs[1].query, "page=2", "limit=1")
	f.wantNoWrites(t)

	f.override = failOn("GET", "/collaborators", 403, "no")
	_, err = call(t, h, ListCollaboratorsParams{Owner: "o", Repo: "r"})
	wantErr(t, err, "rights")
}

func TestGetCollaboratorPermission(t *testing.T) {
	f := newFakeForge(t)
	f.collab["agent"] = "write"
	f.effective["teamie"] = "admin"
	h := GetCollaboratorPermissionImpl{Client: f.client(t)}.Handler()
	for user, want := range map[string][]string{
		"agent":  {"Direct collaborator: yes", "source: write"},
		"teamie": {"Direct collaborator: no", "source: admin"},
		"nobody": {"Direct collaborator: no", "source: none"},
	} {
		out, err := call(t, h, CollaboratorParams{Owner: "o", Repo: "r", Collaborator: user})
		if err != nil {
			t.Fatal(err)
		}
		wantAll(t, out, want...)
	}

	f.override = failOn("GET", "/permission", 403, "admins only")
	out, err := call(t, h, CollaboratorParams{Owner: "o", Repo: "r", Collaborator: "agent"})
	if err != nil {
		t.Fatal(err)
	}
	wantAll(t, out, "Direct collaborator: yes", "only repository admins")

	f.override = failOn("GET", "/permission", 500, "boom")
	_, err = call(t, h, CollaboratorParams{Owner: "o", Repo: "r", Collaborator: "agent"})
	wantErr(t, err, "HTTP 500")
	f.wantNoWrites(t)
}

func TestAddCollaborator(t *testing.T) {
	add := func(p string) AddCollaboratorParams {
		return AddCollaboratorParams{Owner: "o", Repo: "r", Collaborator: "agent", Permission: p}
	}
	t.Run("add, repeat, change", func(t *testing.T) {
		f := newFakeForge(t)
		h := AddCollaboratorImpl{Client: f.client(t)}.Handler()
		out, err := call(t, h, add("read"))
		if err != nil {
			t.Fatal(err)
		}
		wantAll(t, out, "Added agent", "o/r", "setting: read, accepted", "none before, read now")

		out, err = call(t, h, add("read"))
		if err != nil {
			t.Fatal(err)
		}
		wantAll(t, out, "existing collaborator", "read before, read now")

		out, err = call(t, h, add("write"))
		if err != nil {
			t.Fatal(err)
		}
		wantAll(t, out, "Set the access of existing collaborator", "read before, write now")
		if strings.Contains(out, "Added") {
			t.Errorf("a change is worded as an addition: %s", out)
		}
		for i, want := range []string{"read", "read", "write"} {
			w := f.writes()[i]
			if w.method != "PUT" || w.path != "/api/v1/repos/o/r/collaborators/agent" || w.body["permission"] != want {
				t.Errorf("write %d: %+v", i, w)
			}
		}
	})
	// A team already gives the access asked for. The direct grant must be made
	// anyway, or the user silently drops back when the team access ends.
	t.Run("team access does not replace the direct setting", func(t *testing.T) {
		f := newFakeForge(t)
		f.collab["agent"], f.effective["agent"] = "read", "write"
		out, err := call(t, AddCollaboratorImpl{Client: f.client(t)}.Handler(), add("write"))
		if err != nil {
			t.Fatal(err)
		}
		if w := f.writes(); len(w) != 1 || w[0].method != "PUT" || w[0].body["permission"] != "write" {
			t.Fatalf("writes %v, want one PUT for write", w)
		}
		if f.collab["agent"] != "write" {
			t.Errorf("direct setting is still %q", f.collab["agent"])
		}
		wantAll(t, out, "setting: write, accepted", "cannot read this setting back")
	})
	t.Run("team access of a user who is not a collaborator", func(t *testing.T) {
		f := newFakeForge(t)
		f.effective["agent"] = "write"
		out, err := call(t, AddCollaboratorImpl{Client: f.client(t)}.Handler(), add("write"))
		if err != nil {
			t.Fatal(err)
		}
		wantAll(t, out, "Added agent", "write before, write now")
		if f.collab["agent"] != "write" {
			t.Error("no direct grant was made")
		}
	})
	t.Run("invalid permission sends nothing at all", func(t *testing.T) {
		f := newFakeForge(t)
		h := AddCollaboratorImpl{Client: f.client(t)}.Handler()
		for _, p := range []string{"", "none", "owner", "Write", "push"} {
			_, err := call(t, h, add(p))
			wantErr(t, err, "read, write or admin")
		}
		if len(f.reqs) != 0 {
			t.Errorf("requests: %s", f.methods())
		}
	})
	t.Run("refuses owner and organization", func(t *testing.T) {
		f := newFakeForge(t)
		h := AddCollaboratorImpl{Client: f.client(t)}.Handler()
		_, err := call(t, h, AddCollaboratorParams{Owner: "o", Repo: "r", Collaborator: "O", Permission: "write"})
		wantErr(t, err, "owns")
		_, err = call(t, h, AddCollaboratorParams{Owner: "o", Repo: "r", Collaborator: "someorg", Permission: "write"})
		wantErr(t, err, "organization")
		f.wantNoWrites(t)
	})
	t.Run("higher access from elsewhere is explained", func(t *testing.T) {
		f := newFakeForge(t)
		f.effective["agent"] = "admin"
		out, err := call(t, AddCollaboratorImpl{Client: f.client(t)}.Handler(), add("read"))
		if err != nil {
			t.Fatal(err)
		}
		wantAll(t, out, "higher than the setting")
	})
	t.Run("lower access than requested is an error", func(t *testing.T) {
		f := newFakeForge(t)
		f.effective["agent"] = "read"
		_, err := call(t, AddCollaboratorImpl{Client: f.client(t)}.Handler(), add("write"))
		wantErr(t, err, "could not be verified", "read access")
	})
	t.Run("write failures", func(t *testing.T) {
		for status, want := range map[int]string{200: "not the expected success status", 403: "rights", 422: "unknown user", 500: "UNKNOWN"} {
			f := newFakeForge(t)
			f.override = failOn("PUT", "/agent", status, "msg")
			_, err := call(t, AddCollaboratorImpl{Client: f.client(t)}.Handler(), add("write"))
			wantErr(t, err, want)
		}
	})
}

func TestRemoveCollaborator(t *testing.T) {
	p := CollaboratorParams{Owner: "o", Repo: "r", Collaborator: "agent"}
	t.Run("removes and verifies", func(t *testing.T) {
		f := newFakeForge(t)
		f.collab["agent"] = "write"
		out, err := call(t, RemoveCollaboratorImpl{Client: f.client(t)}.Handler(), p)
		if err != nil {
			t.Fatal(err)
		}
		wantAll(t, out, "Removed collaborator agent", "Remaining access: none")
		w := f.writes()
		if len(w) != 1 || w[0].method != "DELETE" || w[0].path != "/api/v1/repos/o/r/collaborators/agent" {
			t.Errorf("writes %v", w)
		}
	})
	t.Run("remaining access is reported", func(t *testing.T) {
		f := newFakeForge(t)
		f.collab["agent"], f.effective["agent"] = "write", "read"
		out, err := call(t, RemoveCollaboratorImpl{Client: f.client(t)}.Handler(), p)
		if err != nil {
			t.Fatal(err)
		}
		wantAll(t, out, "Remaining access: read")
	})
	t.Run("not a collaborator sends no DELETE", func(t *testing.T) {
		f := newFakeForge(t)
		out, err := call(t, RemoveCollaboratorImpl{Client: f.client(t)}.Handler(), p)
		if err != nil {
			t.Fatal(err)
		}
		wantAll(t, out, "nothing was changed")
		f.wantNoWrites(t)
	})
	t.Run("a removal that did nothing is an error", func(t *testing.T) {
		f := newFakeForge(t)
		f.collab["agent"] = "write"
		f.override = func(r keyReq, w http.ResponseWriter) bool {
			if r.method == "DELETE" {
				w.WriteHeader(204)
				return true
			}
			return false
		}
		_, err := call(t, RemoveCollaboratorImpl{Client: f.client(t)}.Handler(), p)
		wantErr(t, err, "still a collaborator")
	})
	// ".../collaborators/.." could be normalized to the repository itself.
	t.Run("dot names never reach the server", func(t *testing.T) {
		f := newFakeForge(t)
		for _, user := range []string{"", ".", "..", "a/b", "../..", "%2e%2e"} {
			if _, err := call(t, RemoveCollaboratorImpl{Client: f.client(t)}.Handler(), CollaboratorParams{Owner: "o", Repo: "r", Collaborator: user}); err == nil {
				t.Errorf("accepted %q", user)
			}
		}
		if len(f.reqs) != 0 {
			t.Errorf("requests: %s", f.methods())
		}
	})
}

// The SDK reports (false, nil) for these, which must not read as "not a
// collaborator".
func TestCollaboratorCheckErrorsAreNotANo(t *testing.T) {
	for status, want := range map[int]string{403: "rights", 422: "no such user", 500: "500", 200: "200"} {
		f := newFakeForge(t)
		f.override = failOn("GET", "/collaborators/agent", status, "msg")
		cl := f.client(t)
		_, err := call(t, AddCollaboratorImpl{Client: cl}.Handler(), AddCollaboratorParams{Owner: "o", Repo: "r", Collaborator: "agent", Permission: "read"})
		wantErr(t, err, want, "nothing was changed")
		_, err = call(t, RemoveCollaboratorImpl{Client: cl}.Handler(), CollaboratorParams{Owner: "o", Repo: "r", Collaborator: "agent"})
		wantErr(t, err, want, "nothing was changed")
		_, err = call(t, GetCollaboratorPermissionImpl{Client: cl}.Handler(), CollaboratorParams{Owner: "o", Repo: "r", Collaborator: "agent"})
		wantErr(t, err, want)
		f.wantNoWrites(t)
	}
}

// ---- delete_repository ----

func deleter(cl *tools.Client, log *bytes.Buffer) mcp.ToolHandlerFor[DeleteRepositoryParams, any] {
	return DeleteRepositoryImpl{Client: cl, Log: log}.Handler()
}

var reallyDelete = DeleteRepositoryParams{Owner: "o", Repo: "r", ConfirmName: "o/r", DryRun: ptr(false)}

const destructiveVar = "FORGEJOMCP_ENABLE_DESTRUCTIVE"

func TestDeleteRepositoryRefusedWhenNotEnabled(t *testing.T) {
	t.Setenv(destructiveVar, "")
	f := newFakeForge(t)
	_, err := call(t, DeleteRepositoryImpl{Client: f.client(t)}.Handler(), reallyDelete)
	wantErr(t, err, "disabled", "nothing was deleted")
	if len(f.reqs) != 0 {
		t.Errorf("requests: %s", f.methods())
	}
}

func TestDeleteRepositoryDryRun(t *testing.T) {
	t.Setenv(destructiveVar, "1")
	for name, dry := range map[string]*bool{"unset": nil, "true": ptr(true)} {
		t.Run(name, func(t *testing.T) {
			f := newFakeForge(t)
			var log bytes.Buffer
			p := reallyDelete
			p.DryRun = dry
			out, err := call(t, deleter(f.client(t), &log), p)
			if err != nil {
				t.Fatal(err)
			}
			wantAll(t, out, "DRY RUN", "nothing was deleted", "o/r", "ID: 42", "Releases: 3", "would be sent")
			wantAll(t, log.String(), "mode=dry-run")

			f.repo["open_issues_count"] = 2
			out, err = call(t, deleter(f.client(t), &log), p)
			if err != nil {
				t.Fatal(err)
			}
			wantAll(t, out, "Open issues: 2", "REFUSED")
			f.wantNoWrites(t)
		})
	}
}

func TestDeleteRepositoryConfirmName(t *testing.T) {
	t.Setenv(destructiveVar, "1")
	f := newFakeForge(t)
	var log bytes.Buffer
	for _, c := range []string{"", "r", "O/r", "o/r ", "o/other"} {
		p := reallyDelete
		p.ConfirmName = c
		_, err := call(t, deleter(f.client(t), &log), p)
		wantErr(t, err, "confirm_name", "nothing was deleted")
	}
	if len(f.reqs) != 0 {
		t.Errorf("requests: %s", f.methods())
	}
	// Matches the input, but not Forgejo's own spelling.
	_, err := call(t, deleter(f.client(t), &log), DeleteRepositoryParams{Owner: "O", Repo: "R", ConfirmName: "O/R", DryRun: ptr(false)})
	wantErr(t, err, `"o/r"`, "nothing was deleted")
	f.wantNoWrites(t)
}

func TestDeleteRepositoryOpenItems(t *testing.T) {
	t.Setenv(destructiveVar, "1")
	for _, field := range []string{"open_issues_count", "open_pr_counter"} {
		f := newFakeForge(t)
		f.repo[field] = 1
		var log bytes.Buffer
		_, err := call(t, deleter(f.client(t), &log), reallyDelete)
		wantErr(t, err, "allow_open_items", "nothing was deleted")
		f.wantNoWrites(t)

		p := reallyDelete
		p.AllowOpenItems = true
		if _, err := call(t, deleter(f.client(t), &log), p); err != nil {
			t.Errorf("%s with allow_open_items: %v", field, err)
		}
	}
}

func TestDeleteRepositorySuccess(t *testing.T) {
	t.Setenv(destructiveVar, "1")
	f := newFakeForge(t)
	var log bytes.Buffer
	out, err := call(t, deleter(f.client(t), &log), reallyDelete)
	if err != nil {
		t.Fatal(err)
	}
	wantAll(t, out, "Deleted repository o/r")
	if w := f.writes(); len(w) != 1 || w[0].method != "DELETE" || w[0].path != "/api/v1/repos/o/r" {
		t.Errorf("writes %v", w)
	}
	wantAll(t, log.String(), `account="me"`, `repo="o/r"`, "id=42", "mode=real", "sending DELETE", `result="deleted"`)
	// newKeyServer clients use the token "tok".
	if strings.Contains(log.String(), "tok") {
		t.Errorf("token in log: %s", log.String())
	}
}

func TestDeleteRepositoryNeverReportsFalseSuccess(t *testing.T) {
	t.Setenv(destructiveVar, "1")
	for name, c := range map[string]struct {
		override func(keyReq, http.ResponseWriter) bool
		want     string
	}{
		"200 to DELETE": {failOn("DELETE", "/o/r", 200, "ok"), "not the expected success status"},
		"403":           {failOn("DELETE", "/o/r", 403, "no"), "rights"},
		"500":           {failOn("DELETE", "/o/r", 500, "boom"), "UNKNOWN"},
		"redirected DELETE": {func(r keyReq, w http.ResponseWriter) bool {
			if r.method == "DELETE" {
				w.Header().Set("Location", "/api/v1/repos/o/r")
				w.WriteHeader(301)
				return true
			}
			return false
		}, "redirect"},
		"still there": {func(r keyReq, w http.ResponseWriter) bool {
			if r.method == "DELETE" {
				w.WriteHeader(204)
				return true
			}
			return false
		}, "UNCONFIRMED"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeForge(t)
			f.override = c.override
			var log bytes.Buffer
			_, err := call(t, deleter(f.client(t), &log), reallyDelete)
			wantErr(t, err, c.want)
			if strings.Contains(log.String(), `result="deleted"`) {
				t.Errorf("log claims success: %s", log.String())
			}
		})
	}
	// The name answers 404 but the ID still exists, as after a rename.
	t.Run("renamed instead of deleted", func(t *testing.T) {
		f := newFakeForge(t)
		f.override = func(r keyReq, w http.ResponseWriter) bool {
			if r.path == "/api/v1/repositories/42" {
				reply(w, 200, f.repo)
				return true
			}
			return false
		}
		var log bytes.Buffer
		_, err := call(t, deleter(f.client(t), &log), reallyDelete)
		wantErr(t, err, "UNCONFIRMED")
	})
	t.Run("missing or invalid ID", func(t *testing.T) {
		for _, id := range []any{nil, 0, -1} {
			f := newFakeForge(t)
			f.repo["id"] = id
			var log bytes.Buffer
			_, err := call(t, deleter(f.client(t), &log), reallyDelete)
			wantErr(t, err, "did not report the ID", "nothing was deleted")
			f.wantNoWrites(t)
		}
	})
	t.Run("missing counts", func(t *testing.T) {
		for _, field := range []string{"open_issues_count", "open_pr_counter"} {
			f := newFakeForge(t)
			delete(f.repo, field)
			var log bytes.Buffer
			_, err := call(t, deleter(f.client(t), &log), reallyDelete)
			wantErr(t, err, "did not report", "nothing was deleted")
			f.wantNoWrites(t)
		}
	})
	t.Run("account unknown", func(t *testing.T) {
		f := newFakeForge(t)
		f.override = failOn("GET", "/user", 401, "bad token")
		var log bytes.Buffer
		_, err := call(t, deleter(f.client(t), &log), reallyDelete)
		wantErr(t, err, "nothing was deleted")
		f.wantNoWrites(t)
	})
}

// ---- all write tools ----

func TestMovedRepositoryGetsNoWrite(t *testing.T) {
	t.Setenv(destructiveVar, "1")
	f := newFakeForge(t)
	f.override = moved
	cl := f.client(t)
	var log bytes.Buffer
	_, err := call(t, AddCollaboratorImpl{Client: cl}.Handler(), AddCollaboratorParams{Owner: "o", Repo: "r", Collaborator: "agent", Permission: "read"})
	wantErr(t, err, "o/renamed", "nothing was changed")
	_, err = call(t, RemoveCollaboratorImpl{Client: cl}.Handler(), CollaboratorParams{Owner: "o", Repo: "r", Collaborator: "agent"})
	wantErr(t, err, "o/renamed", "nothing was changed")
	_, err = call(t, deleter(cl, &log), reallyDelete)
	wantErr(t, err, "o/renamed", "nothing was deleted")
	f.wantNoWrites(t)
}

// A name from the server is only repeated in an error if it is a name.
func TestInvalidReportedNameIsNotRepeated(t *testing.T) {
	f := newFakeForge(t)
	f.repo["full_name"] = "token s3cr3t"
	_, err := call(t, RemoveCollaboratorImpl{Client: f.client(t)}.Handler(), CollaboratorParams{Owner: "o", Repo: "r", Collaborator: "agent"})
	wantErr(t, err, "invalid name", "nothing was changed")
	if strings.Contains(err.Error(), "s3cr3t") {
		t.Errorf("repeated: %v", err)
	}
}

func TestRepoAdminToolsOnClosedServer(t *testing.T) {
	t.Setenv(destructiveVar, "1")
	f := newFakeForge(t)
	cl := f.client(t)
	f.Close()
	var log bytes.Buffer
	c := CollaboratorParams{Owner: "o", Repo: "r", Collaborator: "agent"}
	for name, run := range map[string]func() error{
		"create": func() error {
			_, err := call(t, CreateRepositoryImpl{Client: cl}.Handler(), CreateRepositoryParams{Name: "x"})
			return err
		},
		"list": func() error {
			_, err := call(t, ListCollaboratorsImpl{Client: cl}.Handler(), ListCollaboratorsParams{Owner: "o", Repo: "r"})
			return err
		},
		"get": func() error {
			_, err := call(t, GetCollaboratorPermissionImpl{Client: cl}.Handler(), c)
			return err
		},
		"add": func() error {
			_, err := call(t, AddCollaboratorImpl{Client: cl}.Handler(), AddCollaboratorParams{Owner: "o", Repo: "r", Collaborator: "agent", Permission: "read"})
			return err
		},
		"remove": func() error { _, err := call(t, RemoveCollaboratorImpl{Client: cl}.Handler(), c); return err },
		"delete": func() error { _, err := call(t, deleter(cl, &log), reallyDelete); return err },
	} {
		if run() == nil {
			t.Errorf("%s: no error on a closed server", name)
		}
	}
}

// A connection that breaks during the write leaves the outcome unknown.
func TestDroppedWriteIsReportedAsUnknown(t *testing.T) {
	f := newFakeForge(t)
	f.override = func(r keyReq, w http.ResponseWriter) bool {
		if r.method == "GET" {
			return false
		}
		panic(http.ErrAbortHandler)
	}
	_, err := call(t, CreateRepositoryImpl{Client: f.client(t)}.Handler(), CreateRepositoryParams{Name: "x"})
	wantErr(t, err, "UNKNOWN", "before retrying")
}

// Each new handler against a backend that echoes the token (newKeyServer
// clients normally use "tok", too short to look for in ordinary text).
func TestRepoAdminErrorsDoNotEchoCredentials(t *testing.T) {
	t.Setenv(destructiveVar, "1")
	const secret = "0123456789abcdef0123456789abcdef01234567"
	c := CollaboratorParams{Owner: "o", Repo: "r", Collaborator: "agent"}
	for _, body := range []string{
		`{"message":"bad header Authorization: token ` + secret + `; required=[write:user]"}`,
		`<html>upstream said ` + secret + `</html>`,
		`{"detail":"` + secret + `"}`,
	} {
		for _, failing := range []string{"GET", "POST", "PUT", "DELETE"} {
			f := newFakeForge(t)
			f.collab["agent"] = "read"
			f.override = func(r keyReq, w http.ResponseWriter) bool {
				if r.method != failing {
					return false
				}
				w.WriteHeader(403)
				w.Write([]byte(body))
				return true
			}
			cl, err := tools.NewClient(f.URL, secret, testForgejoVersion, f.Client())
			if err != nil {
				t.Fatal(err)
			}
			var log bytes.Buffer
			failed := 0
			for name, run := range map[string]func() (string, error){
				"create": func() (string, error) {
					return call(t, CreateRepositoryImpl{Client: cl}.Handler(), CreateRepositoryParams{Name: "x"})
				},
				"list": func() (string, error) {
					return call(t, ListCollaboratorsImpl{Client: cl}.Handler(), ListCollaboratorsParams{Owner: "o", Repo: "r"})
				},
				"get": func() (string, error) { return call(t, GetCollaboratorPermissionImpl{Client: cl}.Handler(), c) },
				"add": func() (string, error) {
					return call(t, AddCollaboratorImpl{Client: cl}.Handler(), AddCollaboratorParams{Owner: "o", Repo: "r", Collaborator: "agent", Permission: "read"})
				},
				"remove": func() (string, error) { return call(t, RemoveCollaboratorImpl{Client: cl}.Handler(), c) },
				"delete": func() (string, error) { return call(t, deleter(cl, &log), reallyDelete) },
			} {
				out, err := run()
				if err != nil {
					failed++
					out += err.Error()
				}
				if strings.Contains(out, secret) {
					t.Errorf("%s with failing %s echoes the token: %s", name, failing, out)
				}
			}
			if failed == 0 {
				t.Errorf("no tool failed with failing %s", failing)
			}
			if strings.Contains(log.String(), secret) {
				t.Errorf("token in the log: %s", log.String())
			}
		}
	}
}
