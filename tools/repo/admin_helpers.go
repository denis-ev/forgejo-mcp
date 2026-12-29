// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package repo

import (
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"codeberg.org/mvdkleijn/forgejo-sdk/forgejo/v2"

	"github.com/raohwork/forgejo-mcp/tools"
)

// Helpers shared by the repository creation, collaborator and deletion tools.
//
// Forgejo answers a request for a renamed repository with a 301, and Go's HTTP
// client repeats a redirected POST, PUT or DELETE as a GET. Such a write ends
// in a 200 having done nothing, so every write here first resolves the
// repository and afterwards requires the exact success status.

var segmentPattern = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// validateSegment checks a user, organization or repository name before it is
// put in a URL path. Names made only of dots matter most: a proxy may
// normalize ".../collaborators/.." to the repository itself, which would turn
// the removal of a collaborator into the deletion of the repository.
func validateSegment(field, value string) error {
	if value == "" {
		return fmt.Errorf("%s is required", field)
	}
	if !segmentPattern.MatchString(value) || strings.Trim(value, ".") == "" {
		return fmt.Errorf("%s %q is not a valid name; use letters, digits, '.', '_' and '-'", field, value)
	}
	return nil
}

func validateRepoRef(owner, repo string) error {
	if err := validateSegment("owner", owner); err != nil {
		return err
	}
	return validateSegment("repo", repo)
}

// repoAdminError builds an actionable error for a failed call. err may be nil
// when the SDK accepted a status the caller did not expect, and resp may be
// nil when no response arrived. write marks calls that change something: for
// them a missing response or a 5xx leaves the outcome unknown.
func repoAdminError(action string, resp *forgejo.Response, err error, write bool) error {
	status := statusOf(resp)
	if err == nil {
		err = fmt.Errorf("unexpected HTTP status %d", status)
	}
	var hint string
	switch {
	case status == http.StatusUnauthorized:
		hint = "the token is missing or invalid"
	case status == http.StatusForbidden:
		hint = "the token lacks a scope named above, the account lacks the rights, or the user is blocked"
	case status == http.StatusNotFound:
		hint = "not found, or not visible to this token"
	case status == http.StatusConflict:
		hint = "a repository with this name already exists; use get_repository"
	case status == http.StatusRequestEntityTooLarge:
		hint = "the storage quota is reached"
	case status == http.StatusUnprocessableEntity:
		hint = "usually an unknown user or organization, or a reserved name"
	case write && (status == 0 || status >= 500):
		hint = "the outcome is UNKNOWN; check the current state with a read tool before retrying"
	case write && status >= 200 && status < 400:
		hint = fmt.Sprintf("HTTP %d is not the expected success status, for example after a redirect; the change is not confirmed", status)
	}
	if hint == "" {
		return fmt.Errorf("failed to %s: %w", action, err)
	}
	return fmt.Errorf("failed to %s: %w (%s)", action, err, hint)
}

// requireStatus reports anything other than want as an error, even when the
// SDK returned no error.
func requireStatus(action string, resp *forgejo.Response, err error, want int) error {
	if err != nil || statusOf(resp) != want {
		return repoAdminError(action, resp, err, true)
	}
	return nil
}

// resolveRepo fetches owner/repo and refuses a repository that has moved, so
// that no write is sent to a name that only redirects.
func resolveRepo(cl *tools.Client, owner, repo string) (*forgejo.Repository, error) {
	if err := validateRepoRef(owner, repo); err != nil {
		return nil, err
	}
	want := owner + "/" + repo
	r, resp, err := cl.GetRepo(owner, repo)
	if err != nil {
		return nil, repoAdminError("look up repository "+want, resp, err, false)
	}
	if !strings.EqualFold(r.FullName, want) {
		return nil, fmt.Errorf("repository %s is now %q; nothing was changed, repeat the call with the current name", want, r.FullName)
	}
	return r, nil
}

// errUnknownUser is returned by isCollaborator for a user Forgejo does not know.
var errUnknownUser = errors.New("no such user")

// isCollaborator reports whether user is a direct collaborator. The SDK turns
// every status other than 204 into (false, nil), including 403 and 500, so the
// status is checked here.
func isCollaborator(cl *tools.Client, owner, repo, user string) (bool, error) {
	_, resp, err := cl.IsCollaborator(owner, repo, user)
	action := fmt.Sprintf("check whether %s is a collaborator of %s/%s", user, owner, repo)
	if err != nil {
		return false, repoAdminError(action, resp, err, false)
	}
	switch statusOf(resp) {
	case http.StatusNoContent:
		return true, nil
	case http.StatusNotFound:
		return false, nil
	case http.StatusUnprocessableEntity:
		return false, fmt.Errorf("failed to %s: %w", action, errUnknownUser)
	}
	return false, repoAdminError(action, resp, nil, false)
}

// effectiveAccess returns the access user has from every source: the
// collaborator setting, teams, ownership, site admin and public visibility.
func effectiveAccess(cl *tools.Client, owner, repo, user string) (forgejo.AccessMode, *forgejo.Response, error) {
	action := fmt.Sprintf("read the access of %s to %s/%s", user, owner, repo)
	p, resp, err := cl.CollaboratorPermission(owner, repo, user)
	if err != nil || p == nil {
		return "", resp, repoAdminError(action, resp, err, false)
	}
	if accessRank(p.Permission) < 0 {
		return "", resp, fmt.Errorf("failed to %s: unknown access level %q", action, p.Permission)
	}
	return p.Permission, resp, nil
}

// accessRank orders access levels; an unknown level is -1.
func accessRank(m forgejo.AccessMode) int {
	switch m {
	case forgejo.AccessModeNone:
		return 0
	case forgejo.AccessModeRead:
		return 1
	case forgejo.AccessModeWrite:
		return 2
	case forgejo.AccessModeAdmin:
		return 3
	case forgejo.AccessModeOwner:
		return 4
	}
	return -1
}

func visibilityOf(r *forgejo.Repository) string {
	if r.Private {
		return "private"
	}
	return "PUBLIC"
}
