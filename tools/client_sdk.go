// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package tools

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"codeberg.org/mvdkleijn/forgejo-sdk/forgejo/v2"
	"github.com/hashicorp/go-version"
)

// This file is the only way from a tool to the Forgejo SDK. Every method names
// the one endpoint it is for, independently of the path the SDK builds; the
// transport refuses anything else (see guard.go). Errors are replaced by fixed
// text (see api_error.go).
//
// To use another SDK call, add a method here.

func esc(s string) string { return url.PathEscape(s) }

// segs escapes the parts of a path, but not the slashes between them.
func segs(path string) string { return strings.ReplaceAll(url.PathEscape(path), "%2F", "/") }

// namedEndpoint builds an API path below an organization or user.
func namedEndpoint(kind, name, rest string) (string, error) {
	if err := ValidateName("owner", name); err != nil {
		return "", err
	}
	return apiPrefix + kind + "/" + name + rest, nil
}

// sdkFor returns an SDK client that can send exactly one kind of request. The
// SDK keeps its context in the client, so sharing one would mix up the
// authorizations of concurrent calls.
func (c *Client) sdkFor(method, endpoint string) (*forgejo.Client, error) {
	ctx, err := authorize(c.ctx, method, endpoint)
	if err != nil {
		return nil, err
	}
	return forgejo.NewClient(c.base,
		forgejo.SetHTTPClient(c.cl),
		forgejo.SetToken(c.token),
		forgejo.SetUserAgent(UserAgent),
		forgejo.SetForgejoVersion(c.version),
		forgejo.SetContext(ctx),
	)
}

// The SDK works around bugs of old Gitea versions with additional requests,
// which the guard refuses because the operation is not authorized to send them.
// Those versions are not supported; these errors say so instead of reporting
// the refusal. They compare versions exactly as the SDK does.
var (
	// minFileWriteVersion: without a branch, the SDK looks up the default
	// branch before it writes a file.
	minFileWriteVersion = version.Must(version.NewVersion("1.12.0"))
	// minPullReadVersion: the SDK may look up the head commit of a pull
	// request.
	minPullReadVersion = version.Must(version.NewVersion("1.14.0"))

	// ErrBranchRequired is returned before anything is sent.
	ErrBranchRequired = errors.New("server too old: pass an explicit branch or upgrade (Gitea older than 1.12 is not supported)")
	// ErrServerTooOld is returned instead of the refusal of such a request, and
	// when the SDK itself finds the server too old.
	ErrServerTooOld = errors.New("server too old for this operation: it needs Forgejo or a newer Gitea")
)

func (c *Client) olderThan(v *version.Version) bool { return !c.parsed.GreaterThanOrEqual(v) }

// requireBranch guards file writes; see minFileWriteVersion. err is the error
// of the preceding step and takes precedence.
func (c *Client) requireBranch(branch string, err error) error {
	if err == nil && branch == "" && c.olderThan(minFileWriteVersion) {
		return ErrBranchRequired
	}
	return err
}

func sdkGet[T any](c *Client, method, endpoint string, err error, call func(*forgejo.Client) (T, *forgejo.Response, error)) (T, *forgejo.Response, error) {
	var none T
	if err != nil {
		return none, nil, err
	}
	sdk, err := c.sdkFor(method, endpoint)
	if err != nil {
		return none, nil, safeError(nil, err)
	}
	out, resp, err := call(sdk)
	if errors.Is(err, ErrRequestRefused) && c.olderThan(minPullReadVersion) {
		return none, resp, ErrServerTooOld
	}
	if err != nil {
		return none, resp, safeError(httpResponse(resp), err)
	}
	return out, resp, nil
}

func sdkDo(c *Client, method, endpoint string, err error, call func(*forgejo.Client) (*forgejo.Response, error)) (*forgejo.Response, error) {
	_, resp, err := sdkGet(c, method, endpoint, err, func(s *forgejo.Client) (struct{}, *forgejo.Response, error) {
		resp, err := call(s)
		return struct{}{}, resp, err
	})
	return resp, err
}

// AddCollaborator is the SDK's AddCollaborator, confined to its endpoint.
func (c *Client) AddCollaborator(user, repo, collaborator string, opt forgejo.AddCollaboratorOption) (*forgejo.Response, error) {
	endpoint, err := repoEndpoint(user, repo, "/collaborators/%s", esc(collaborator))
	return sdkDo(c, http.MethodPut, endpoint, err, func(s *forgejo.Client) (*forgejo.Response, error) {
		return s.AddCollaborator(user, repo, collaborator, opt)
	})
}

// AddIssueLabels is the SDK's AddIssueLabels, confined to its endpoint.
func (c *Client) AddIssueLabels(owner, repo string, index int64, opt forgejo.IssueLabelsOption) ([]*forgejo.Label, *forgejo.Response, error) {
	endpoint, err := repoEndpoint(owner, repo, "/issues/%d/labels", index)
	return sdkGet(c, http.MethodPost, endpoint, err, func(s *forgejo.Client) ([]*forgejo.Label, *forgejo.Response, error) {
		return s.AddIssueLabels(owner, repo, index, opt)
	})
}

// CollaboratorPermission is the SDK's CollaboratorPermission, confined to its endpoint.
func (c *Client) CollaboratorPermission(user, repo, collaborator string) (*forgejo.CollaboratorPermissionResult, *forgejo.Response, error) {
	endpoint, err := repoEndpoint(user, repo, "/collaborators/%s/permission", esc(collaborator))
	return sdkGet(c, http.MethodGet, endpoint, err, func(s *forgejo.Client) (*forgejo.CollaboratorPermissionResult, *forgejo.Response, error) {
		return s.CollaboratorPermission(user, repo, collaborator)
	})
}

// CreateBranch is the SDK's CreateBranch, confined to its endpoint.
func (c *Client) CreateBranch(owner, repo string, opt forgejo.CreateBranchOption) (*forgejo.Branch, *forgejo.Response, error) {
	endpoint, err := repoEndpoint(owner, repo, "/branches")
	return sdkGet(c, http.MethodPost, endpoint, err, func(s *forgejo.Client) (*forgejo.Branch, *forgejo.Response, error) {
		return s.CreateBranch(owner, repo, opt)
	})
}

// CreateDeployKey is the SDK's CreateDeployKey, confined to its endpoint.
func (c *Client) CreateDeployKey(user, repo string, opt forgejo.CreateKeyOption) (*forgejo.DeployKey, *forgejo.Response, error) {
	endpoint, err := repoEndpoint(user, repo, "/keys")
	return sdkGet(c, http.MethodPost, endpoint, err, func(s *forgejo.Client) (*forgejo.DeployKey, *forgejo.Response, error) {
		return s.CreateDeployKey(user, repo, opt)
	})
}

// CreateFile is the SDK's CreateFile, confined to its endpoint.
func (c *Client) CreateFile(owner, repo, filepath string, opt forgejo.CreateFileOptions) (*forgejo.FileResponse, *forgejo.Response, error) {
	endpoint, err := repoEndpoint(owner, repo, "/contents/%s", segs(filepath))
	return sdkGet(c, http.MethodPost, endpoint, c.requireBranch(opt.BranchName, err), func(s *forgejo.Client) (*forgejo.FileResponse, *forgejo.Response, error) {
		return s.CreateFile(owner, repo, filepath, opt)
	})
}

// CreateIssue is the SDK's CreateIssue, confined to its endpoint.
func (c *Client) CreateIssue(owner, repo string, opt forgejo.CreateIssueOption) (*forgejo.Issue, *forgejo.Response, error) {
	endpoint, err := repoEndpoint(owner, repo, "/issues")
	return sdkGet(c, http.MethodPost, endpoint, err, func(s *forgejo.Client) (*forgejo.Issue, *forgejo.Response, error) {
		return s.CreateIssue(owner, repo, opt)
	})
}

// CreateIssueComment is the SDK's CreateIssueComment, confined to its endpoint.
func (c *Client) CreateIssueComment(owner, repo string, index int64, opt forgejo.CreateIssueCommentOption) (*forgejo.Comment, *forgejo.Response, error) {
	endpoint, err := repoEndpoint(owner, repo, "/issues/%d/comments", index)
	return sdkGet(c, http.MethodPost, endpoint, err, func(s *forgejo.Client) (*forgejo.Comment, *forgejo.Response, error) {
		return s.CreateIssueComment(owner, repo, index, opt)
	})
}

// CreateLabel is the SDK's CreateLabel, confined to its endpoint.
func (c *Client) CreateLabel(owner, repo string, opt forgejo.CreateLabelOption) (*forgejo.Label, *forgejo.Response, error) {
	endpoint, err := repoEndpoint(owner, repo, "/labels")
	return sdkGet(c, http.MethodPost, endpoint, err, func(s *forgejo.Client) (*forgejo.Label, *forgejo.Response, error) {
		return s.CreateLabel(owner, repo, opt)
	})
}

// CreateMilestone is the SDK's CreateMilestone, confined to its endpoint.
func (c *Client) CreateMilestone(owner, repo string, opt forgejo.CreateMilestoneOption) (*forgejo.Milestone, *forgejo.Response, error) {
	endpoint, err := repoEndpoint(owner, repo, "/milestones")
	return sdkGet(c, http.MethodPost, endpoint, err, func(s *forgejo.Client) (*forgejo.Milestone, *forgejo.Response, error) {
		return s.CreateMilestone(owner, repo, opt)
	})
}

// CreateOrgRepo is the SDK's CreateOrgRepo, confined to its endpoint.
func (c *Client) CreateOrgRepo(org string, opt forgejo.CreateRepoOption) (*forgejo.Repository, *forgejo.Response, error) {
	endpoint, err := namedEndpoint("org", org, "/repos")
	return sdkGet(c, http.MethodPost, endpoint, err, func(s *forgejo.Client) (*forgejo.Repository, *forgejo.Response, error) {
		return s.CreateOrgRepo(org, opt)
	})
}

// CreatePullRequest is the SDK's CreatePullRequest, confined to its endpoint.
func (c *Client) CreatePullRequest(owner, repo string, opt forgejo.CreatePullRequestOption) (*forgejo.PullRequest, *forgejo.Response, error) {
	endpoint, err := repoEndpoint(owner, repo, "/pulls")
	return sdkGet(c, http.MethodPost, endpoint, err, func(s *forgejo.Client) (*forgejo.PullRequest, *forgejo.Response, error) {
		return s.CreatePullRequest(owner, repo, opt)
	})
}

// CreatePullReview is the SDK's CreatePullReview, confined to its endpoint.
func (c *Client) CreatePullReview(owner, repo string, index int64, opt forgejo.CreatePullReviewOptions) (*forgejo.PullReview, *forgejo.Response, error) {
	endpoint, err := repoEndpoint(owner, repo, "/pulls/%d/reviews", index)
	return sdkGet(c, http.MethodPost, endpoint, err, func(s *forgejo.Client) (*forgejo.PullReview, *forgejo.Response, error) {
		return s.CreatePullReview(owner, repo, index, opt)
	})
}

// CreateRelease is the SDK's CreateRelease, confined to its endpoint.
func (c *Client) CreateRelease(owner, repo string, opt forgejo.CreateReleaseOption) (*forgejo.Release, *forgejo.Response, error) {
	endpoint, err := repoEndpoint(owner, repo, "/releases")
	return sdkGet(c, http.MethodPost, endpoint, err, func(s *forgejo.Client) (*forgejo.Release, *forgejo.Response, error) {
		return s.CreateRelease(owner, repo, opt)
	})
}

// CreateRepo is the SDK's CreateRepo, confined to its endpoint.
func (c *Client) CreateRepo(opt forgejo.CreateRepoOption) (*forgejo.Repository, *forgejo.Response, error) {
	endpoint, err := "/api/v1/user/repos", error(nil)
	return sdkGet(c, http.MethodPost, endpoint, err, func(s *forgejo.Client) (*forgejo.Repository, *forgejo.Response, error) {
		return s.CreateRepo(opt)
	})
}

// CreateStatus is the SDK's CreateStatus, confined to its endpoint.
func (c *Client) CreateStatus(owner, repo, sha string, opts forgejo.CreateStatusOption) (*forgejo.Status, *forgejo.Response, error) {
	endpoint, err := repoEndpoint(owner, repo, "/statuses/%s", url.QueryEscape(sha))
	return sdkGet(c, http.MethodPost, endpoint, err, func(s *forgejo.Client) (*forgejo.Status, *forgejo.Response, error) {
		return s.CreateStatus(owner, repo, sha, opts)
	})
}

// CreateTag is the SDK's CreateTag, confined to its endpoint.
func (c *Client) CreateTag(user, repo string, opt forgejo.CreateTagOption) (*forgejo.Tag, *forgejo.Response, error) {
	endpoint, err := repoEndpoint(user, repo, "/tags")
	return sdkGet(c, http.MethodPost, endpoint, err, func(s *forgejo.Client) (*forgejo.Tag, *forgejo.Response, error) {
		return s.CreateTag(user, repo, opt)
	})
}

// DeleteCollaborator is the SDK's DeleteCollaborator, confined to its endpoint.
func (c *Client) DeleteCollaborator(user, repo, collaborator string) (*forgejo.Response, error) {
	endpoint, err := repoEndpoint(user, repo, "/collaborators/%s", esc(collaborator))
	return sdkDo(c, http.MethodDelete, endpoint, err, func(s *forgejo.Client) (*forgejo.Response, error) {
		return s.DeleteCollaborator(user, repo, collaborator)
	})
}

// DeleteDeployKey is the SDK's DeleteDeployKey, confined to its endpoint.
func (c *Client) DeleteDeployKey(owner, repo string, keyID int64) (*forgejo.Response, error) {
	endpoint, err := repoEndpoint(owner, repo, "/keys/%d", keyID)
	return sdkDo(c, http.MethodDelete, endpoint, err, func(s *forgejo.Client) (*forgejo.Response, error) {
		return s.DeleteDeployKey(owner, repo, keyID)
	})
}

// DeleteFile is the SDK's DeleteFile, confined to its endpoint.
func (c *Client) DeleteFile(owner, repo, filepath string, opt forgejo.DeleteFileOptions) (*forgejo.Response, error) {
	endpoint, err := repoEndpoint(owner, repo, "/contents/%s", segs(filepath))
	return sdkDo(c, http.MethodDelete, endpoint, c.requireBranch(opt.BranchName, err), func(s *forgejo.Client) (*forgejo.Response, error) {
		return s.DeleteFile(owner, repo, filepath, opt)
	})
}

// DeleteIssueComment is the SDK's DeleteIssueComment, confined to its endpoint.
func (c *Client) DeleteIssueComment(owner, repo string, commentID int64) (*forgejo.Response, error) {
	endpoint, err := repoEndpoint(owner, repo, "/issues/comments/%d", commentID)
	return sdkDo(c, http.MethodDelete, endpoint, err, func(s *forgejo.Client) (*forgejo.Response, error) {
		return s.DeleteIssueComment(owner, repo, commentID)
	})
}

// DeleteIssueLabel is the SDK's DeleteIssueLabel, confined to its endpoint.
func (c *Client) DeleteIssueLabel(owner, repo string, index, label int64) (*forgejo.Response, error) {
	endpoint, err := repoEndpoint(owner, repo, "/issues/%d/labels/%d", index, label)
	return sdkDo(c, http.MethodDelete, endpoint, err, func(s *forgejo.Client) (*forgejo.Response, error) {
		return s.DeleteIssueLabel(owner, repo, index, label)
	})
}

// DeleteLabel is the SDK's DeleteLabel, confined to its endpoint.
func (c *Client) DeleteLabel(owner, repo string, id int64) (*forgejo.Response, error) {
	endpoint, err := repoEndpoint(owner, repo, "/labels/%d", id)
	return sdkDo(c, http.MethodDelete, endpoint, err, func(s *forgejo.Client) (*forgejo.Response, error) {
		return s.DeleteLabel(owner, repo, id)
	})
}

// DeleteMilestone is the SDK's DeleteMilestone, confined to its endpoint.
func (c *Client) DeleteMilestone(owner, repo string, id int64) (*forgejo.Response, error) {
	endpoint, err := repoEndpoint(owner, repo, "/milestones/%d", id)
	return sdkDo(c, http.MethodDelete, endpoint, err, func(s *forgejo.Client) (*forgejo.Response, error) {
		return s.DeleteMilestone(owner, repo, id)
	})
}

// DeleteRelease is the SDK's DeleteRelease, confined to its endpoint.
func (c *Client) DeleteRelease(user, repo string, id int64) (*forgejo.Response, error) {
	endpoint, err := repoEndpoint(user, repo, "/releases/%d", id)
	return sdkDo(c, http.MethodDelete, endpoint, err, func(s *forgejo.Client) (*forgejo.Response, error) {
		return s.DeleteRelease(user, repo, id)
	})
}

// DeleteReleaseAttachment is the SDK's DeleteReleaseAttachment, confined to its endpoint.
func (c *Client) DeleteReleaseAttachment(user, repo string, release, id int64) (*forgejo.Response, error) {
	endpoint, err := repoEndpoint(user, repo, "/releases/%d/assets/%d", release, id)
	return sdkDo(c, http.MethodDelete, endpoint, err, func(s *forgejo.Client) (*forgejo.Response, error) {
		return s.DeleteReleaseAttachment(user, repo, release, id)
	})
}

// EditIssue is the SDK's EditIssue, confined to its endpoint.
func (c *Client) EditIssue(owner, repo string, index int64, opt forgejo.EditIssueOption) (*forgejo.Issue, *forgejo.Response, error) {
	endpoint, err := repoEndpoint(owner, repo, "/issues/%d", index)
	return sdkGet(c, http.MethodPatch, endpoint, err, func(s *forgejo.Client) (*forgejo.Issue, *forgejo.Response, error) {
		return s.EditIssue(owner, repo, index, opt)
	})
}

// EditIssueComment is the SDK's EditIssueComment, confined to its endpoint.
func (c *Client) EditIssueComment(owner, repo string, commentID int64, opt forgejo.EditIssueCommentOption) (*forgejo.Comment, *forgejo.Response, error) {
	endpoint, err := repoEndpoint(owner, repo, "/issues/comments/%d", commentID)
	return sdkGet(c, http.MethodPatch, endpoint, err, func(s *forgejo.Client) (*forgejo.Comment, *forgejo.Response, error) {
		return s.EditIssueComment(owner, repo, commentID, opt)
	})
}

// EditLabel is the SDK's EditLabel, confined to its endpoint.
func (c *Client) EditLabel(owner, repo string, id int64, opt forgejo.EditLabelOption) (*forgejo.Label, *forgejo.Response, error) {
	endpoint, err := repoEndpoint(owner, repo, "/labels/%d", id)
	return sdkGet(c, http.MethodPatch, endpoint, err, func(s *forgejo.Client) (*forgejo.Label, *forgejo.Response, error) {
		return s.EditLabel(owner, repo, id, opt)
	})
}

// EditMilestone is the SDK's EditMilestone, confined to its endpoint.
func (c *Client) EditMilestone(owner, repo string, id int64, opt forgejo.EditMilestoneOption) (*forgejo.Milestone, *forgejo.Response, error) {
	endpoint, err := repoEndpoint(owner, repo, "/milestones/%d", id)
	return sdkGet(c, http.MethodPatch, endpoint, err, func(s *forgejo.Client) (*forgejo.Milestone, *forgejo.Response, error) {
		return s.EditMilestone(owner, repo, id, opt)
	})
}

// EditRelease is the SDK's EditRelease, confined to its endpoint.
func (c *Client) EditRelease(owner, repo string, id int64, form forgejo.EditReleaseOption) (*forgejo.Release, *forgejo.Response, error) {
	endpoint, err := repoEndpoint(owner, repo, "/releases/%d", id)
	return sdkGet(c, http.MethodPatch, endpoint, err, func(s *forgejo.Client) (*forgejo.Release, *forgejo.Response, error) {
		return s.EditRelease(owner, repo, id, form)
	})
}

// EditReleaseAttachment is the SDK's EditReleaseAttachment, confined to its endpoint.
func (c *Client) EditReleaseAttachment(user, repo string, release, attachment int64, form forgejo.EditAttachmentOptions) (*forgejo.Attachment, *forgejo.Response, error) {
	endpoint, err := repoEndpoint(user, repo, "/releases/%d/assets/%d", release, attachment)
	return sdkGet(c, http.MethodPatch, endpoint, err, func(s *forgejo.Client) (*forgejo.Attachment, *forgejo.Response, error) {
		return s.EditReleaseAttachment(user, repo, release, attachment, form)
	})
}

// GetCombinedStatus is the SDK's GetCombinedStatus, confined to its endpoint.
func (c *Client) GetCombinedStatus(owner, repo, ref string) (*forgejo.CombinedStatus, *forgejo.Response, error) {
	endpoint, err := repoEndpoint(owner, repo, "/commits/%s/status", esc(ref))
	return sdkGet(c, http.MethodGet, endpoint, err, func(s *forgejo.Client) (*forgejo.CombinedStatus, *forgejo.Response, error) {
		return s.GetCombinedStatus(owner, repo, ref)
	})
}

// GetCommitDiff is the SDK's GetCommitDiff, confined to its endpoint.
func (c *Client) GetCommitDiff(user, repo, commitID string) ([]byte, *forgejo.Response, error) {
	endpoint, err := repoEndpoint(user, repo, "/git/commits/%s.diff", segs(commitID))
	return sdkGet(c, http.MethodGet, endpoint, err, func(s *forgejo.Client) ([]byte, *forgejo.Response, error) {
		return s.GetCommitDiff(user, repo, commitID)
	})
}

// GetContents is the SDK's GetContents, confined to its endpoint.
func (c *Client) GetContents(owner, repo, ref, filepath string) (*forgejo.ContentsResponse, *forgejo.Response, error) {
	endpoint, err := repoEndpoint(owner, repo, "/contents/%s", segs(strings.TrimPrefix(filepath, "/")))
	return sdkGet(c, http.MethodGet, endpoint, err, func(s *forgejo.Client) (*forgejo.ContentsResponse, *forgejo.Response, error) {
		return s.GetContents(owner, repo, ref, filepath)
	})
}

// GetDeployKey is the SDK's GetDeployKey, confined to its endpoint.
func (c *Client) GetDeployKey(user, repo string, keyID int64) (*forgejo.DeployKey, *forgejo.Response, error) {
	endpoint, err := repoEndpoint(user, repo, "/keys/%d", keyID)
	return sdkGet(c, http.MethodGet, endpoint, err, func(s *forgejo.Client) (*forgejo.DeployKey, *forgejo.Response, error) {
		return s.GetDeployKey(user, repo, keyID)
	})
}

// GetIssue is the SDK's GetIssue, confined to its endpoint.
func (c *Client) GetIssue(owner, repo string, index int64) (*forgejo.Issue, *forgejo.Response, error) {
	endpoint, err := repoEndpoint(owner, repo, "/issues/%d", index)
	return sdkGet(c, http.MethodGet, endpoint, err, func(s *forgejo.Client) (*forgejo.Issue, *forgejo.Response, error) {
		return s.GetIssue(owner, repo, index)
	})
}

// GetMyUserInfo is the SDK's GetMyUserInfo, confined to its endpoint.
func (c *Client) GetMyUserInfo() (*forgejo.User, *forgejo.Response, error) {
	endpoint, err := "/api/v1/user", error(nil)
	return sdkGet(c, http.MethodGet, endpoint, err, func(s *forgejo.Client) (*forgejo.User, *forgejo.Response, error) {
		return s.GetMyUserInfo()
	})
}

// GetOrg is the SDK's GetOrg, confined to its endpoint.
func (c *Client) GetOrg(orgname string) (*forgejo.Organization, *forgejo.Response, error) {
	endpoint, err := namedEndpoint("orgs", orgname, "")
	return sdkGet(c, http.MethodGet, endpoint, err, func(s *forgejo.Client) (*forgejo.Organization, *forgejo.Response, error) {
		return s.GetOrg(orgname)
	})
}

// GetPullRequest is the SDK's GetPullRequest, confined to its endpoint.
func (c *Client) GetPullRequest(owner, repo string, index int64) (*forgejo.PullRequest, *forgejo.Response, error) {
	endpoint, err := repoEndpoint(owner, repo, "/pulls/%d", index)
	return sdkGet(c, http.MethodGet, endpoint, err, func(s *forgejo.Client) (*forgejo.PullRequest, *forgejo.Response, error) {
		return s.GetPullRequest(owner, repo, index)
	})
}

// GetPullRequestDiff is the SDK's GetPullRequestDiff, confined to its endpoint.
func (c *Client) GetPullRequestDiff(owner, repo string, index int64, opts forgejo.PullRequestDiffOptions) ([]byte, *forgejo.Response, error) {
	endpoint, err := repoEndpoint(owner, repo, "/pulls/%d.diff", index)
	return sdkGet(c, http.MethodGet, endpoint, err, func(s *forgejo.Client) ([]byte, *forgejo.Response, error) {
		return s.GetPullRequestDiff(owner, repo, index, opts)
	})
}

// GetRepo is the SDK's GetRepo, confined to its endpoint.
func (c *Client) GetRepo(owner, reponame string) (*forgejo.Repository, *forgejo.Response, error) {
	endpoint, err := repoEndpoint(owner, reponame, "")
	return sdkGet(c, http.MethodGet, endpoint, err, func(s *forgejo.Client) (*forgejo.Repository, *forgejo.Response, error) {
		return s.GetRepo(owner, reponame)
	})
}

// GetRepoByID is the SDK's GetRepoByID, confined to its endpoint.
func (c *Client) GetRepoByID(id int64) (*forgejo.Repository, *forgejo.Response, error) {
	endpoint, err := fmt.Sprintf("/api/v1/repositories/%d", id), error(nil)
	return sdkGet(c, http.MethodGet, endpoint, err, func(s *forgejo.Client) (*forgejo.Repository, *forgejo.Response, error) {
		return s.GetRepoByID(id)
	})
}

// GetSingleCommit is the SDK's GetSingleCommit, confined to its endpoint.
func (c *Client) GetSingleCommit(user, repo, commitID string) (*forgejo.Commit, *forgejo.Response, error) {
	endpoint, err := repoEndpoint(user, repo, "/git/commits/%s", esc(commitID))
	return sdkGet(c, http.MethodGet, endpoint, err, func(s *forgejo.Client) (*forgejo.Commit, *forgejo.Response, error) {
		return s.GetSingleCommit(user, repo, commitID)
	})
}

// IsCollaborator is the SDK's IsCollaborator, confined to its endpoint.
func (c *Client) IsCollaborator(user, repo, collaborator string) (bool, *forgejo.Response, error) {
	endpoint, err := repoEndpoint(user, repo, "/collaborators/%s", esc(collaborator))
	return sdkGet(c, http.MethodGet, endpoint, err, func(s *forgejo.Client) (bool, *forgejo.Response, error) {
		return s.IsCollaborator(user, repo, collaborator)
	})
}

// IsPullRequestMerged is the SDK's IsPullRequestMerged, confined to its endpoint.
func (c *Client) IsPullRequestMerged(owner, repo string, index int64) (bool, *forgejo.Response, error) {
	endpoint, err := repoEndpoint(owner, repo, "/pulls/%d/merge", index)
	return sdkGet(c, http.MethodGet, endpoint, err, func(s *forgejo.Client) (bool, *forgejo.Response, error) {
		return s.IsPullRequestMerged(owner, repo, index)
	})
}

// ListCollaborators is the SDK's ListCollaborators, confined to its endpoint.
func (c *Client) ListCollaborators(user, repo string, opt forgejo.ListCollaboratorsOptions) ([]*forgejo.User, *forgejo.Response, error) {
	endpoint, err := repoEndpoint(user, repo, "/collaborators")
	return sdkGet(c, http.MethodGet, endpoint, err, func(s *forgejo.Client) ([]*forgejo.User, *forgejo.Response, error) {
		return s.ListCollaborators(user, repo, opt)
	})
}

// ListContents is the SDK's ListContents, confined to its endpoint.
func (c *Client) ListContents(owner, repo, ref, filepath string) ([]*forgejo.ContentsResponse, *forgejo.Response, error) {
	endpoint, err := repoEndpoint(owner, repo, "/contents/%s", segs(strings.TrimPrefix(filepath, "/")))
	return sdkGet(c, http.MethodGet, endpoint, err, func(s *forgejo.Client) ([]*forgejo.ContentsResponse, *forgejo.Response, error) {
		return s.ListContents(owner, repo, ref, filepath)
	})
}

// ListDeployKeys is the SDK's ListDeployKeys, confined to its endpoint.
func (c *Client) ListDeployKeys(user, repo string, opt forgejo.ListDeployKeysOptions) ([]*forgejo.DeployKey, *forgejo.Response, error) {
	endpoint, err := repoEndpoint(user, repo, "/keys")
	return sdkGet(c, http.MethodGet, endpoint, err, func(s *forgejo.Client) ([]*forgejo.DeployKey, *forgejo.Response, error) {
		return s.ListDeployKeys(user, repo, opt)
	})
}

// ListIssueComments is the SDK's ListIssueComments, confined to its endpoint.
func (c *Client) ListIssueComments(owner, repo string, index int64, opt forgejo.ListIssueCommentOptions) ([]*forgejo.Comment, *forgejo.Response, error) {
	endpoint, err := repoEndpoint(owner, repo, "/issues/%d/comments", index)
	return sdkGet(c, http.MethodGet, endpoint, err, func(s *forgejo.Client) ([]*forgejo.Comment, *forgejo.Response, error) {
		return s.ListIssueComments(owner, repo, index, opt)
	})
}

// ListMyRepos is the SDK's ListMyRepos, confined to its endpoint.
func (c *Client) ListMyRepos(opt forgejo.ListReposOptions) ([]*forgejo.Repository, *forgejo.Response, error) {
	endpoint, err := "/api/v1/user/repos", error(nil)
	return sdkGet(c, http.MethodGet, endpoint, err, func(s *forgejo.Client) ([]*forgejo.Repository, *forgejo.Response, error) {
		return s.ListMyRepos(opt)
	})
}

// ListOrgRepos is the SDK's ListOrgRepos, confined to its endpoint.
func (c *Client) ListOrgRepos(org string, opt forgejo.ListOrgReposOptions) ([]*forgejo.Repository, *forgejo.Response, error) {
	endpoint, err := namedEndpoint("orgs", org, "/repos")
	return sdkGet(c, http.MethodGet, endpoint, err, func(s *forgejo.Client) ([]*forgejo.Repository, *forgejo.Response, error) {
		return s.ListOrgRepos(org, opt)
	})
}

// ListPullRequestFiles is the SDK's ListPullRequestFiles, confined to its endpoint.
func (c *Client) ListPullRequestFiles(owner, repo string, index int64, opt forgejo.ListPullRequestFilesOptions) ([]*forgejo.ChangedFile, *forgejo.Response, error) {
	endpoint, err := repoEndpoint(owner, repo, "/pulls/%d/files", index)
	return sdkGet(c, http.MethodGet, endpoint, err, func(s *forgejo.Client) ([]*forgejo.ChangedFile, *forgejo.Response, error) {
		return s.ListPullRequestFiles(owner, repo, index, opt)
	})
}

// ListPullReviewComments is the SDK's ListPullReviewComments, confined to its endpoint.
func (c *Client) ListPullReviewComments(owner, repo string, index, id int64) ([]*forgejo.PullReviewComment, *forgejo.Response, error) {
	endpoint, err := repoEndpoint(owner, repo, "/pulls/%d/reviews/%d/comments", index, id)
	return sdkGet(c, http.MethodGet, endpoint, err, func(s *forgejo.Client) ([]*forgejo.PullReviewComment, *forgejo.Response, error) {
		return s.ListPullReviewComments(owner, repo, index, id)
	})
}

// ListPullReviews is the SDK's ListPullReviews, confined to its endpoint.
func (c *Client) ListPullReviews(owner, repo string, index int64, opt forgejo.ListPullReviewsOptions) ([]*forgejo.PullReview, *forgejo.Response, error) {
	endpoint, err := repoEndpoint(owner, repo, "/pulls/%d/reviews", index)
	return sdkGet(c, http.MethodGet, endpoint, err, func(s *forgejo.Client) ([]*forgejo.PullReview, *forgejo.Response, error) {
		return s.ListPullReviews(owner, repo, index, opt)
	})
}

// ListReleaseAttachments is the SDK's ListReleaseAttachments, confined to its endpoint.
func (c *Client) ListReleaseAttachments(user, repo string, release int64, opt forgejo.ListReleaseAttachmentsOptions) ([]*forgejo.Attachment, *forgejo.Response, error) {
	endpoint, err := repoEndpoint(user, repo, "/releases/%d/assets", release)
	return sdkGet(c, http.MethodGet, endpoint, err, func(s *forgejo.Client) ([]*forgejo.Attachment, *forgejo.Response, error) {
		return s.ListReleaseAttachments(user, repo, release, opt)
	})
}

// ListReleases is the SDK's ListReleases, confined to its endpoint.
func (c *Client) ListReleases(owner, repo string, opt forgejo.ListReleasesOptions) ([]*forgejo.Release, *forgejo.Response, error) {
	endpoint, err := repoEndpoint(owner, repo, "/releases")
	return sdkGet(c, http.MethodGet, endpoint, err, func(s *forgejo.Client) ([]*forgejo.Release, *forgejo.Response, error) {
		return s.ListReleases(owner, repo, opt)
	})
}

// ListRepoBranches is the SDK's ListRepoBranches, confined to its endpoint.
func (c *Client) ListRepoBranches(user, repo string, opt forgejo.ListRepoBranchesOptions) ([]*forgejo.Branch, *forgejo.Response, error) {
	endpoint, err := repoEndpoint(user, repo, "/branches")
	return sdkGet(c, http.MethodGet, endpoint, err, func(s *forgejo.Client) ([]*forgejo.Branch, *forgejo.Response, error) {
		return s.ListRepoBranches(user, repo, opt)
	})
}

// ListRepoCommits is the SDK's ListRepoCommits, confined to its endpoint.
func (c *Client) ListRepoCommits(user, repo string, opt forgejo.ListCommitOptions) ([]*forgejo.Commit, *forgejo.Response, error) {
	endpoint, err := repoEndpoint(user, repo, "/commits")
	return sdkGet(c, http.MethodGet, endpoint, err, func(s *forgejo.Client) ([]*forgejo.Commit, *forgejo.Response, error) {
		return s.ListRepoCommits(user, repo, opt)
	})
}

// ListRepoIssues is the SDK's ListRepoIssues, confined to its endpoint.
func (c *Client) ListRepoIssues(owner, repo string, opt forgejo.ListIssueOption) ([]*forgejo.Issue, *forgejo.Response, error) {
	endpoint, err := repoEndpoint(owner, repo, "/issues")
	return sdkGet(c, http.MethodGet, endpoint, err, func(s *forgejo.Client) ([]*forgejo.Issue, *forgejo.Response, error) {
		return s.ListRepoIssues(owner, repo, opt)
	})
}

// ListRepoLabels is the SDK's ListRepoLabels, confined to its endpoint.
func (c *Client) ListRepoLabels(owner, repo string, opt forgejo.ListLabelsOptions) ([]*forgejo.Label, *forgejo.Response, error) {
	endpoint, err := repoEndpoint(owner, repo, "/labels")
	return sdkGet(c, http.MethodGet, endpoint, err, func(s *forgejo.Client) ([]*forgejo.Label, *forgejo.Response, error) {
		return s.ListRepoLabels(owner, repo, opt)
	})
}

// ListRepoMilestones is the SDK's ListRepoMilestones, confined to its endpoint.
func (c *Client) ListRepoMilestones(owner, repo string, opt forgejo.ListMilestoneOption) ([]*forgejo.Milestone, *forgejo.Response, error) {
	endpoint, err := repoEndpoint(owner, repo, "/milestones")
	return sdkGet(c, http.MethodGet, endpoint, err, func(s *forgejo.Client) ([]*forgejo.Milestone, *forgejo.Response, error) {
		return s.ListRepoMilestones(owner, repo, opt)
	})
}

// ListRepoPullRequests is the SDK's ListRepoPullRequests, confined to its endpoint.
func (c *Client) ListRepoPullRequests(owner, repo string, opt forgejo.ListPullRequestsOptions) ([]*forgejo.PullRequest, *forgejo.Response, error) {
	endpoint, err := repoEndpoint(owner, repo, "/pulls")
	return sdkGet(c, http.MethodGet, endpoint, err, func(s *forgejo.Client) ([]*forgejo.PullRequest, *forgejo.Response, error) {
		return s.ListRepoPullRequests(owner, repo, opt)
	})
}

// ListRepoTags is the SDK's ListRepoTags, confined to its endpoint.
func (c *Client) ListRepoTags(user, repo string, opt forgejo.ListRepoTagsOptions) ([]*forgejo.Tag, *forgejo.Response, error) {
	endpoint, err := repoEndpoint(user, repo, "/tags")
	return sdkGet(c, http.MethodGet, endpoint, err, func(s *forgejo.Client) ([]*forgejo.Tag, *forgejo.Response, error) {
		return s.ListRepoTags(user, repo, opt)
	})
}

// ListUserRepos is the SDK's ListUserRepos, confined to its endpoint.
func (c *Client) ListUserRepos(user string, opt forgejo.ListReposOptions) ([]*forgejo.Repository, *forgejo.Response, error) {
	endpoint, err := namedEndpoint("users", user, "/repos")
	return sdkGet(c, http.MethodGet, endpoint, err, func(s *forgejo.Client) ([]*forgejo.Repository, *forgejo.Response, error) {
		return s.ListUserRepos(user, opt)
	})
}

// ReplaceIssueLabels is the SDK's ReplaceIssueLabels, confined to its endpoint.
func (c *Client) ReplaceIssueLabels(owner, repo string, index int64, opt forgejo.IssueLabelsOption) ([]*forgejo.Label, *forgejo.Response, error) {
	endpoint, err := repoEndpoint(owner, repo, "/issues/%d/labels", index)
	return sdkGet(c, http.MethodPut, endpoint, err, func(s *forgejo.Client) ([]*forgejo.Label, *forgejo.Response, error) {
		return s.ReplaceIssueLabels(owner, repo, index, opt)
	})
}

// SearchRepos is the SDK's SearchRepos, confined to its endpoint.
func (c *Client) SearchRepos(opt forgejo.SearchRepoOptions) ([]*forgejo.Repository, *forgejo.Response, error) {
	endpoint, err := "/api/v1/repos/search", error(nil)
	return sdkGet(c, http.MethodGet, endpoint, err, func(s *forgejo.Client) ([]*forgejo.Repository, *forgejo.Response, error) {
		return s.SearchRepos(opt)
	})
}

// UpdateFile is the SDK's UpdateFile, confined to its endpoint.
func (c *Client) UpdateFile(owner, repo, filepath string, opt forgejo.UpdateFileOptions) (*forgejo.FileResponse, *forgejo.Response, error) {
	endpoint, err := repoEndpoint(owner, repo, "/contents/%s", segs(filepath))
	return sdkGet(c, http.MethodPut, endpoint, c.requireBranch(opt.BranchName, err), func(s *forgejo.Client) (*forgejo.FileResponse, *forgejo.Response, error) {
		return s.UpdateFile(owner, repo, filepath, opt)
	})
}
