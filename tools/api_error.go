// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package tools

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"syscall"

	"codeberg.org/mvdkleijn/forgejo-sdk/forgejo/v2"
)

// Errors shown to a caller consist of fixed text only. What the backend sends
// (bodies, status lines, header values) and what the SDK or the standard
// library makes of it is never quoted: any of it can contain a credential, and
// no pattern finds every credential. Forgejo's own explanations are useful,
// though, so its known messages are recognized and replaced by our copy of the
// text; everything else is withheld.

// APIError is a response from Forgejo other than the expected success.
type APIError struct {
	Status int
	// Reason is one of the fixed texts below, or empty.
	Reason string
	// Withheld tells that the response had an explanation we do not know.
	Withheld bool
}

func (e *APIError) Error() string {
	s := fmt.Sprintf("HTTP %d", e.Status)
	if text := http.StatusText(e.Status); text != "" {
		s += " " + text
	}
	switch {
	case e.Reason != "":
		s += ": " + e.Reason
	case e.Withheld:
		s += " (the server's explanation is not a known Forgejo message and was withheld)"
	}
	return s
}

// isNotFoundErr reports whether err is an HTTP 404 response.
func isNotFoundErr(err error) bool {
	var e *APIError
	return errors.As(err, &e) && e.Status == http.StatusNotFound
}

// knownMessages are texts Forgejo uses in error messages, collected from the
// v17.0.3 source. The first one contained in a message is what the caller gets
// to see, so specific texts come before general ones.
var knownMessages = []string{
	// authentication and permission
	"token is required", "access token does not exist", "invalid username, password or token",
	"user should be an owner or a collaborator with admin write of a repository",
	"user should have a permission to write to this branch",
	"user should have permission to write issue",
	"user should be the owner of the repo", "user should be a site admin",
	"Must be repo admin", "Not repo writer", "not issue/pull writer", "You do not have access to this key",
	"Only admins can query all permissions, repo admins can query all repo permissions, collaborators can query only their own",
	"Given user is not allowed to create repository in organization", "not allowed creating repository for organization",
	"Given user is not owner of organization", "user has no permission to cancel the scheduled auto merge",
	"user does not have access to repo", "user is blocked", "quota exceeded",
	// repositories
	"The repository with the same name already exists", "repository already exists", "repository does not exist",
	"repo name is already taken", "repo name is reserved", "repo name's pattern is not allowed",
	"name is reserved", "name pattern is not allowed", "cannot change private repository to public",
	"readme template does not exist", "Git Repository is empty", "repository is empty", "repo is empty", "Git Repository is a mirror", "is archived",
	// files, branches and tags
	"sha does not match", "file CommitID does not match", "repository file already exists", "repository file does not exist",
	"file already exists", "file does not exist", "invalid base64 encoding of content",
	"The branch with the same name already exists", "The branch with the same tag already exists", "branch already exists",
	"The old branch does not exist", "Branch doesn't exist", "branch does not exist",
	"tag already exists", "a tag attached to a release cannot be deleted directly",
	"user not allowed to create protected tag", "user not allowed to delete protected tag",
	"Branch protection already exist", "both rule_name and branch_name are empty", "object does not exist", "target not found",
	// merging
	"Not all required status checks successful", "Does not have enough approvals", "There are requested changes",
	"There are official review requests", "The head branch is behind the base branch", "Changed protected files",
	"the head branch is protected", "the head branch is the default branch", "insufficient permission to delete head branch",
	"is not an allowed merge style for this repository", "Invalid merge style", "User not allowed to merge PR",
	"Work in progress PRs cannot be merged", "Please try again later", "PR already merged", "has already been merged", "it was already merged",
	"head out of date", "merge push out of date", "merge failed because of conflict", "rebase failed because of conflict", "Merge Conflict Error",
	"requires signed commits but this merge would not be signed", "PushRejected",
	"is blocked by an open dependency", "still has open dependencies", "pull is closed", "not in mergeable state",
	"approve your own pull is not allowed", "reject your own pull is not allowed", "requires a body",
	"pull request already exists for these targets", "pull request does not exist",
	"branch is protected", "branch protected", "head branch",
	// deploy keys
	"This key has already been added to this repository", "Key content has been used as non-deploy key",
	"A key with the same name already exists", "Key title has been used", "Invalid key content", "Unable to verify key content",
	"SSH is disabled", "Deploy key does not exist",
	// everything else
	"issue dependency does already exist", "issue dependency does not exist", "circular dependencies exists",
	"CrossRepositoryDependencies not enabled", "release tag already exist", "Release has no Tag",
	"issue does not exist", "label does not exist", "milestone does not exist", "release does not exist", "comment does not exist",
	"attachment does not exist", "Assignee does not exist", "user does not exist", "organization does not exist", "wiki page already exists", "wiki page does not exist",
	"The target couldn't be found",
}

const missingScope = "token does not have at least one of required scope(s)"

var scopePattern = regexp.MustCompile(`\b(?:read|write):(?:activitypub|admin|misc|notification|organization|package|issue|repository|user)\b`)

// knownReason translates a message from Forgejo into fixed text, or returns ""
// if it is not known. No part of the message itself is returned, except the
// names of token scopes, which come from a closed set.
func knownReason(message string) string {
	lower := strings.ToLower(message)
	if strings.Contains(lower, missingScope) {
		scopes := scopePattern.FindAllString(message, -1)
		slices.Sort(scopes)
		if scopes = slices.Compact(scopes); len(scopes) > 0 {
			return missingScope + ": " + strings.Join(scopes, ", ")
		}
		return missingScope
	}
	for _, known := range knownMessages {
		if strings.Contains(lower, strings.ToLower(known)) {
			return known
		}
	}
	return ""
}

// The transport hands its verdict on a response over in these headers. It
// always overwrites them, so a backend cannot set them.
const (
	reasonHeader   = "X-Forgejo-Mcp-Reason"
	withheldHeader = "X-Forgejo-Mcp-Withheld"
)

// withholdBody drops the body of an unsuccessful response and records the
// known reason in it, if any. Only the JSON string fields "message" and
// "errors" are looked at.
func withholdBody(resp *http.Response) {
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	resp.Body.Close()

	var body struct {
		Message string   `json:"message"`
		Errors  []string `json:"errors"`
	}
	reason := ""
	if json.Unmarshal(data, &body) == nil {
		reason = knownReason(body.Message)
		for _, e := range body.Errors {
			if reason == "" {
				reason = knownReason(e)
			}
		}
	}
	withheld := ""
	if text := strings.TrimSpace(string(data)); reason == "" && text != "" && text != "{}" && text != "null" {
		withheld = "1"
	}
	resp.Header.Set(reasonHeader, reason)
	resp.Header.Set(withheldHeader, withheld)

	safe, _ := json.Marshal(map[string]string{"message": reason})
	resp.Body = io.NopCloser(strings.NewReader(string(safe)))
	resp.ContentLength = int64(len(safe))
	resp.Header.Del("Content-Length")
}

func newAPIError(resp *http.Response) *APIError {
	return &APIError{
		Status:   resp.StatusCode,
		Reason:   resp.Header.Get(reasonHeader),
		Withheld: resp.Header.Get(withheldHeader) != "",
	}
}

// sdkInputErrors are the messages of the SDK's own checks of the arguments,
// made before anything is sent.
var sdkInputErrors = []string{
	"title is empty", "body is empty", "name is empty", "empty name not allowed", "invalid color format", "BranchName is empty",
	"BranchName to long", "OldBranchName to long", "TagName is required", "permission mode invalid",
	"name has more than 100 chars", "description has more than 2048 chars", "default branch name has more than 100 chars",
	"old and new line num are set, cant identify the code comment position",
}

// safeError replaces err by an error with fixed text. resp may be nil.
func safeError(resp *http.Response, err error) error {
	if err == nil {
		return nil
	}
	var refused *refusal
	if errors.As(err, &refused) {
		return refused // without the URL that net/http puts around it
	}
	if resp != nil {
		if resp.StatusCode >= 300 {
			return newAPIError(resp)
		}
		return fmt.Errorf("HTTP %d, but the response could not be understood", resp.StatusCode)
	}

	var (
		urlErr  *url.Error
		dnsErr  *net.DNSError
		certErr *tls.CertificateVerificationError
	)
	switch {
	case errors.Is(err, context.Canceled):
		return fmt.Errorf("the request was cancelled: %w", context.Canceled)
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &urlErr) && urlErr.Timeout():
		return errors.New("no response from the Forgejo server: timeout")
	case errors.As(err, &dnsErr):
		return errors.New("no response from the Forgejo server: its host name could not be resolved")
	case errors.As(err, &certErr):
		return errors.New("no response from the Forgejo server: its TLS certificate is not trusted")
	case errors.Is(err, syscall.ECONNREFUSED):
		return errors.New("no response from the Forgejo server: connection refused")
	case urlErr != nil:
		return errors.New("no response from the Forgejo server: connection failed")
	}
	// The SDK's own version check, made before anything is sent.
	if m := err.Error(); strings.HasPrefix(m, "forgejo server at ") && strings.Contains(m, " is older than ") {
		return ErrServerTooOld
	}
	if slices.Contains(sdkInputErrors, err.Error()) {
		return errors.New(err.Error())
	}
	return errors.New("the request could not be made with these arguments")
}

func httpResponse(resp *forgejo.Response) *http.Response {
	if resp == nil {
		return nil
	}
	return resp.Response
}
