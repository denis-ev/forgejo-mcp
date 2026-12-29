// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package repo

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/raohwork/forgejo-mcp/tools"
)

type keyReq struct {
	method, path, query string
	body                map[string]any
}

// keyServer answers every deploy key request through fn and records them.
type keyServer struct {
	*httptest.Server
	mu   sync.Mutex
	reqs []keyReq
}

func newKeyServer(t *testing.T, fn func(r keyReq, w http.ResponseWriter)) *keyServer {
	t.Helper()
	ks := &keyServer{}
	ks.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if versionHandler(w, r) {
			return
		}
		kr := keyReq{method: r.Method, path: r.URL.Path, query: r.URL.RawQuery}
		if r.Method == "POST" || r.Method == "PUT" {
			json.NewDecoder(r.Body).Decode(&kr.body)
		}
		ks.mu.Lock()
		ks.reqs = append(ks.reqs, kr)
		ks.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		fn(kr, w)
	}))
	t.Cleanup(ks.Close)
	return ks
}

func (ks *keyServer) client(t *testing.T) *tools.Client {
	t.Helper()
	cl, err := tools.NewClient(ks.URL, "tok", testForgejoVersion, ks.Client())
	if err != nil {
		t.Fatal(err)
	}
	return cl
}

func (ks *keyServer) methods() string {
	ks.mu.Lock()
	defer ks.mu.Unlock()
	var m []string
	for _, r := range ks.reqs {
		m = append(m, r.method+" "+r.path)
	}
	return strings.Join(m, ", ")
}

const keySecretText = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIKEYTEXTMUSTNEVERAPPEAR"

func keyJSON(id int64, title string, ro bool) map[string]any {
	return map[string]any{
		"id": id, "key_id": 900 + id, "key": keySecretText, "title": title,
		"fingerprint": "SHA256:fp" + title, "created_at": "2026-12-25T10:00:00Z", "read_only": ro,
	}
}

func okKeyServer(t *testing.T, echoReadOnly *bool) *keyServer {
	return newKeyServer(t, func(r keyReq, w http.ResponseWriter) {
		switch {
		case r.method == "POST":
			ro := r.body["read_only"] == true
			if echoReadOnly != nil {
				ro = *echoReadOnly
			}
			w.WriteHeader(201)
			json.NewEncoder(w).Encode(keyJSON(7, r.body["title"].(string), ro))
		default:
			json.NewEncoder(w).Encode(keyJSON(7, "ci", true))
		}
	})
}

func TestAddDeployKeyDefaultsToReadOnly(t *testing.T) {
	ks := okKeyServer(t, nil)
	line := goodKeys(t)["ssh-ed25519"]
	res, _, err := AddDeployKeyImpl{Client: ks.client(t)}.Handler()(context.Background(), nil,
		AddDeployKeyParams{Owner: "o", Repo: "r", Title: " ci ", Key: line + "\n"})
	if err != nil {
		t.Fatal(err)
	}
	r := ks.reqs[len(ks.reqs)-1]
	if r.method != "POST" || r.path != "/api/v1/repos/o/r/keys" {
		t.Errorf("request %s %s", r.method, r.path)
	}
	if v, ok := r.body["read_only"]; !ok || v != true {
		t.Errorf("read_only must be sent and true, body=%v", r.body)
	}
	if r.body["title"] != "ci" || r.body["key"] != line {
		t.Errorf("body %v", r.body)
	}
	out := textOf(t, res)
	if !strings.Contains(out, "read-only") || strings.Contains(out, "WRITE") || strings.Contains(out, "KEYTEXT") {
		t.Errorf("output: %s", out)
	}
}

func TestAddDeployKeyExplicitFalseWarns(t *testing.T) {
	ks := okKeyServer(t, nil)
	line := goodKeys(t)["ssh-ed25519"]
	res, _, err := AddDeployKeyImpl{Client: ks.client(t)}.Handler()(context.Background(), nil,
		AddDeployKeyParams{Owner: "o", Repo: "r", Title: "w", Key: line, ReadOnly: ptr(false)})
	if err != nil {
		t.Fatal(err)
	}
	if v, ok := ks.reqs[len(ks.reqs)-1].body["read_only"]; !ok || v != false {
		t.Errorf("read_only must be sent as false, got %v", v)
	}
	out := textOf(t, res)
	if !strings.Contains(out, "READ-WRITE") || !strings.Contains(out, "can push") {
		t.Errorf("no push warning: %s", out)
	}
}

func TestAddDeployKeyReadOnlyMismatch(t *testing.T) {
	rw := false
	ks := okKeyServer(t, &rw)
	_, _, err := AddDeployKeyImpl{Client: ks.client(t)}.Handler()(context.Background(), nil,
		AddDeployKeyParams{Owner: "o", Repo: "r", Title: "x", Key: goodKeys(t)["ssh-ed25519"]})
	if err == nil || !strings.Contains(err.Error(), "deploy key 7") || !strings.Contains(err.Error(), "delete_deploy_key") {
		t.Errorf("want mismatch error naming key 7, got %v", err)
	}
}

func TestAddDeployKeyRejectsBeforeAnyRequest(t *testing.T) {
	ks := okKeyServer(t, nil)
	h := AddDeployKeyImpl{Client: ks.client(t)}.Handler()
	good := goodKeys(t)["ssh-ed25519"]
	for name, p := range map[string]AddDeployKeyParams{
		"private":     {Owner: "o", Repo: "r", Title: "t", Key: "-----BEGIN OPENSSH PRIVATE KEY-----\n" + marker},
		"empty-title": {Owner: "o", Repo: "r", Title: "  ", Key: good},
		"title-ctrl":  {Owner: "o", Repo: "r", Title: "a\nb" + marker, Key: good},
		"title-priv":  {Owner: "o", Repo: "r", Title: "BEGIN PRIVATE KEY " + marker, Key: good},
	} {
		_, _, err := h(context.Background(), nil, p)
		if err == nil {
			t.Errorf("%s: accepted", name)
			continue
		}
		if strings.Contains(err.Error(), marker) {
			t.Errorf("%s: error echoes input: %v", name, err)
		}
	}
	if n := len(ks.reqs); n != 0 {
		t.Errorf("%d HTTP requests made for rejected input: %s", n, ks.methods())
	}
}

func TestListDeployKeys(t *testing.T) {
	t.Run("empty", func(t *testing.T) {
		ks := newKeyServer(t, func(r keyReq, w http.ResponseWriter) { w.Write([]byte("[]")) })
		res, _, err := ListDeployKeysImpl{Client: ks.client(t)}.Handler()(context.Background(), nil, ListDeployKeysParams{Owner: "o", Repo: "r"})
		if err != nil || !strings.Contains(textOf(t, res), "No deploy keys") {
			t.Fatalf("%v %v", err, res)
		}
		r := ks.reqs[0]
		if r.method != "GET" || r.path != "/api/v1/repos/o/r/keys" || !strings.Contains(r.query, "limit=20") {
			t.Errorf("request %+v", r)
		}
	})
	t.Run("several, no key text, page and limit", func(t *testing.T) {
		ks := newKeyServer(t, func(r keyReq, w http.ResponseWriter) {
			w.Header().Set("X-Total-Count", "5")
			json.NewEncoder(w).Encode([]any{keyJSON(1, "a", true), keyJSON(2, "b", false)})
		})
		res, _, err := ListDeployKeysImpl{Client: ks.client(t)}.Handler()(context.Background(), nil, ListDeployKeysParams{Owner: "o", Repo: "r", Page: 2, Limit: 2})
		if err != nil {
			t.Fatal(err)
		}
		out := textOf(t, res)
		if q := ks.reqs[0].query; !strings.Contains(q, "page=2") || !strings.Contains(q, "limit=2") {
			t.Errorf("query %q", q)
		}
		for _, want := range []string{"Found 2 deploy keys", `"a"`, "read-only", "READ-WRITE", "SHA256:fpb", "Showing 2 of 5"} {
			if !strings.Contains(out, want) {
				t.Errorf("missing %q in %s", want, out)
			}
		}
		if strings.Contains(out, "KEYTEXT") || strings.Contains(out, "AAAAC3") || strings.Contains(out, "key_id") || strings.Contains(out, "907") {
			t.Errorf("key material or key_id printed: %s", out)
		}
	})
}

func TestGetDeployKey(t *testing.T) {
	ks := okKeyServer(t, nil)
	res, _, err := GetDeployKeyImpl{Client: ks.client(t)}.Handler()(context.Background(), nil, GetDeployKeyParams{Owner: "o", Repo: "r", ID: 7})
	if err != nil {
		t.Fatal(err)
	}
	if r := ks.reqs[0]; r.method != "GET" || r.path != "/api/v1/repos/o/r/keys/7" {
		t.Errorf("request %+v", r)
	}
	if out := textOf(t, res); !strings.Contains(out, "ID 7") || strings.Contains(out, "KEYTEXT") {
		t.Errorf("output %s", out)
	}
	if _, _, err := (GetDeployKeyImpl{Client: ks.client(t)}).Handler()(context.Background(), nil, GetDeployKeyParams{Owner: "o", Repo: "r", ID: 0}); err == nil {
		t.Error("id 0 accepted")
	}
}

func TestDeleteDeployKey(t *testing.T) {
	t.Run("get then delete", func(t *testing.T) {
		ks := newKeyServer(t, func(r keyReq, w http.ResponseWriter) {
			if r.method == "DELETE" {
				w.WriteHeader(204)
				return
			}
			json.NewEncoder(w).Encode(keyJSON(7, "ci", true))
		})
		res, _, err := DeleteDeployKeyImpl{Client: ks.client(t)}.Handler()(context.Background(), nil, DeleteDeployKeyParams{Owner: "o", Repo: "r", ID: 7})
		if err != nil {
			t.Fatal(err)
		}
		if got := ks.methods(); got != "GET /api/v1/repos/o/r/keys/7, DELETE /api/v1/repos/o/r/keys/7" {
			t.Errorf("requests: %s", got)
		}
		if out := textOf(t, res); !strings.Contains(out, "Deleted") || !strings.Contains(out, `"ci"`) || !strings.Contains(out, "SHA256:fpci") {
			t.Errorf("output %s", out)
		}
	})
	t.Run("404 on lookup sends no delete", func(t *testing.T) {
		ks := newKeyServer(t, func(r keyReq, w http.ResponseWriter) {
			w.WriteHeader(404)
			w.Write([]byte(`{"message":"not found"}`))
		})
		_, _, err := DeleteDeployKeyImpl{Client: ks.client(t)}.Handler()(context.Background(), nil, DeleteDeployKeyParams{Owner: "o", Repo: "r", ID: 7})
		if err == nil || !strings.Contains(err.Error(), "nothing was deleted") {
			t.Errorf("err %v", err)
		}
		if strings.Contains(ks.methods(), "DELETE") {
			t.Errorf("DELETE sent: %s", ks.methods())
		}
	})
}

func TestDeployKeyErrorMapping(t *testing.T) {
	line := goodKeys(t)["ssh-ed25519"]
	b64 := strings.Fields(line)[1]
	cases := []struct {
		status int
		msg    string
		want   string
	}{
		{401, "token is required", "missing or invalid"},
		{403, "You do not have access to this key", "admin rights"},
		{404, "repository does not exist", "not found"},
		{422, "This key has already been added to this repository", "list_deploy_keys"},
		{422, "Key content has been used as non-deploy key", "generate a new key pair"},
		{422, "A key with the same name already exists", "another title"},
		{422, "Invalid key content: RSA key too short", "RSA key is too short"},
		{500, "boom", ""},
		// a server parser error quoting the submitted key
		{422, "Invalid key content: cannot parse " + line, "Invalid key content"},
		{422, "Invalid key content: bad data " + b64, "Invalid key content"},
	}
	for i, c := range cases {
		t.Run(fmt.Sprintf("%d-%d", c.status, i), func(t *testing.T) {
			ks := newKeyServer(t, func(r keyReq, w http.ResponseWriter) {
				w.WriteHeader(c.status)
				json.NewEncoder(w).Encode(map[string]string{"message": c.msg})
			})
			_, _, err := AddDeployKeyImpl{Client: ks.client(t)}.Handler()(context.Background(), nil,
				AddDeployKeyParams{Owner: "o", Repo: "r", Title: "t", Key: line})
			if err == nil {
				t.Fatal("no error")
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Errorf("want %q in %v", c.want, err)
			}
			if strings.Contains(err.Error(), b64) {
				t.Errorf("key material in error: %v", err)
			}
		})
	}
}

func TestDeployKeyNetworkError(t *testing.T) {
	ks := okKeyServer(t, nil)
	cl := ks.client(t)
	ks.Close()
	for name, run := range map[string]func() error{
		"list": func() error {
			_, _, err := ListDeployKeysImpl{Client: cl}.Handler()(context.Background(), nil, ListDeployKeysParams{Owner: "o", Repo: "r"})
			return err
		},
		"add": func() error {
			_, _, err := AddDeployKeyImpl{Client: cl}.Handler()(context.Background(), nil, AddDeployKeyParams{Owner: "o", Repo: "r", Title: "t", Key: goodKeys(t)["ssh-ed25519"]})
			return err
		},
		"delete": func() error {
			_, _, err := DeleteDeployKeyImpl{Client: cl}.Handler()(context.Background(), nil, DeleteDeployKeyParams{Owner: "o", Repo: "r", ID: 1})
			return err
		},
	} {
		if err := run(); err == nil {
			t.Errorf("%s: no error on closed server", name)
		}
	}
}
