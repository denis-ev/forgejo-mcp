// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.
//
// Copyright © 2025 Ronmi Ren <ronmi.ren@gmail.com>

package cmd

import (
	"os"

	"github.com/raohwork/forgejo-mcp/tools"
	"github.com/raohwork/forgejo-mcp/tools/action"
	"github.com/raohwork/forgejo-mcp/tools/help"
	"github.com/raohwork/forgejo-mcp/tools/issue"
	"github.com/raohwork/forgejo-mcp/tools/label"
	"github.com/raohwork/forgejo-mcp/tools/milestone"
	"github.com/raohwork/forgejo-mcp/tools/pullreq"
	"github.com/raohwork/forgejo-mcp/tools/release"
	"github.com/raohwork/forgejo-mcp/tools/repo"
	"github.com/raohwork/forgejo-mcp/tools/wiki"
	"github.com/raohwork/forgejo-mcp/types"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// destructiveEnabled reports whether the operator allowed the tools that
// destroy a whole repository. Only the exact value 1 counts. It is read from
// the environment directly, not through viper, so that neither a command line
// flag nor a config file can switch it on.
func destructiveEnabled() bool {
	return os.Getenv("FORGEJOMCP_ENABLE_DESTRUCTIVE") == "1"
}

func registerCommands(s *mcp.Server, cl *tools.Client) {
	// Help tool. Registered first so it is the first thing a client sees in
	// the tool list, but it describes whatever ends up registered below.
	tools.Register(s, &help.HelpImpl{})

	// Issue tools
	tools.Register(s, &issue.ListRepoIssuesImpl{Client: cl})
	tools.Register(s, &issue.GetIssueImpl{Client: cl})
	tools.Register(s, &issue.CreateIssueImpl{Client: cl})
	tools.Register(s, &issue.EditIssueImpl{Client: cl})

	// Issue label tools
	tools.Register(s, &issue.AddIssueLabelsImpl{Client: cl})
	tools.Register(s, &issue.RemoveIssueLabelImpl{Client: cl})
	tools.Register(s, &issue.ReplaceIssueLabelsImpl{Client: cl})

	// Issue comment tools
	tools.Register(s, &issue.ListIssueCommentsImpl{Client: cl})
	tools.Register(s, &issue.CreateIssueCommentImpl{Client: cl})
	tools.Register(s, &issue.EditIssueCommentImpl{Client: cl})
	tools.Register(s, &issue.DeleteIssueCommentImpl{Client: cl})

	// Issue attachment tools
	tools.Register(s, &issue.ListIssueAttachmentsImpl{Client: cl})
	tools.Register(s, &issue.DeleteIssueAttachmentImpl{Client: cl})
	tools.Register(s, &issue.EditIssueAttachmentImpl{Client: cl})

	// Issue dependency tools
	tools.Register(s, &issue.ListIssueDependenciesImpl{Client: cl})
	tools.Register(s, &issue.AddIssueDependencyImpl{Client: cl})
	tools.Register(s, &issue.RemoveIssueDependencyImpl{Client: cl})

	// Issue blocking tools
	tools.Register(s, &issue.ListIssueBlockingImpl{Client: cl})
	tools.Register(s, &issue.AddIssueBlockingImpl{Client: cl})
	tools.Register(s, &issue.RemoveIssueBlockingImpl{Client: cl})

	// Label tools
	tools.Register(s, &label.ListRepoLabelsImpl{Client: cl})
	tools.Register(s, &label.CreateLabelImpl{Client: cl})
	tools.Register(s, &label.EditLabelImpl{Client: cl})
	tools.Register(s, &label.DeleteLabelImpl{Client: cl})

	// Milestone tools
	tools.Register(s, &milestone.ListRepoMilestonesImpl{Client: cl})
	tools.Register(s, &milestone.CreateMilestoneImpl{Client: cl})
	tools.Register(s, &milestone.EditMilestoneImpl{Client: cl})
	tools.Register(s, &milestone.DeleteMilestoneImpl{Client: cl})

	// Release tools
	tools.Register(s, &release.ListReleasesImpl{Client: cl})
	tools.Register(s, &release.CreateReleaseImpl{Client: cl})
	tools.Register(s, &release.EditReleaseImpl{Client: cl})
	tools.Register(s, &release.DeleteReleaseImpl{Client: cl})

	// Release attachment tools
	tools.Register(s, &release.ListReleaseAttachmentsImpl{Client: cl})
	tools.Register(s, &release.EditReleaseAttachmentImpl{Client: cl})
	tools.Register(s, &release.DeleteReleaseAttachmentImpl{Client: cl})

	// Pull request tools
	tools.Register(s, &pullreq.ListPullRequestsImpl{Client: cl})
	tools.Register(s, &pullreq.GetPullRequestImpl{Client: cl})
	tools.Register(s, &pullreq.CreatePullRequestImpl{Client: cl})

	// Pull request review tools
	tools.Register(s, &pullreq.ListPullRequestReviewsImpl{Client: cl})
	tools.Register(s, &pullreq.ListPullRequestReviewCommentsImpl{Client: cl})
	tools.Register(s, &pullreq.CreatePullRequestReviewImpl{Client: cl})
	tools.Register(s, &pullreq.ReplyToReviewCommentImpl{Client: cl})
	tools.Register(s, &pullreq.MergePullRequestImpl{Client: cl})
	tools.Register(s, &pullreq.CancelAutoMergeImpl{Client: cl})
	tools.Register(s, &pullreq.IsPullRequestMergedImpl{Client: cl})
	tools.Register(s, &pullreq.GetPullRequestFilesImpl{Client: cl})
	tools.Register(s, &pullreq.GetPullRequestDiffImpl{Client: cl})

	// Repository tools
	tools.Register(s, &repo.SearchRepositoriesImpl{Client: cl})
	tools.Register(s, &repo.ListMyRepositoriesImpl{Client: cl})
	tools.Register(s, &repo.ListUserRepositoriesImpl{Client: cl})
	tools.Register(s, &repo.ListOrgRepositoriesImpl{Client: cl})
	tools.Register(s, &repo.GetRepositoryImpl{Client: cl})
	tools.Register(s, &repo.EditRepositoryImpl{Client: cl})
	tools.Register(s, &repo.CreateRepositoryImpl{Client: cl})
	tools.Register(s, &repo.ListCollaboratorsImpl{Client: cl})
	tools.Register(s, &repo.GetCollaboratorPermissionImpl{Client: cl})
	tools.Register(s, &repo.AddCollaboratorImpl{Client: cl})
	tools.Register(s, &repo.RemoveCollaboratorImpl{Client: cl})
	// Off by default: unless the operator enables it, the tool is neither
	// listed nor callable.
	if destructiveEnabled() {
		tools.Register(s, &repo.DeleteRepositoryImpl{Client: cl, Enabled: true})
	}
	tools.Register(s, &repo.GetFileContentsImpl{Client: cl})
	tools.Register(s, &repo.CreateFileImpl{Client: cl})
	tools.Register(s, &repo.UpdateFileImpl{Client: cl})
	tools.Register(s, &repo.DeleteFileImpl{Client: cl})
	tools.Register(s, &repo.PushFilesImpl{Client: cl})
	tools.Register(s, &repo.ListCommitsImpl{Client: cl})
	tools.Register(s, &repo.GetCommitImpl{Client: cl})
	tools.Register(s, &repo.ListBranchesImpl{Client: cl})
	tools.Register(s, &repo.CreateBranchImpl{Client: cl})
	tools.Register(s, &repo.ListBranchProtectionsImpl{Client: cl})
	tools.Register(s, &repo.GetBranchProtectionImpl{Client: cl})
	tools.Register(s, &repo.CreateBranchProtectionImpl{Client: cl})
	tools.Register(s, &repo.EditBranchProtectionImpl{Client: cl})
	tools.Register(s, &repo.DeleteBranchProtectionImpl{Client: cl})
	tools.Register(s, &repo.ListDeployKeysImpl{Client: cl})
	tools.Register(s, &repo.GetDeployKeyImpl{Client: cl})
	tools.Register(s, &repo.AddDeployKeyImpl{Client: cl})
	tools.Register(s, &repo.DeleteDeployKeyImpl{Client: cl})
	tools.Register(s, &repo.ListTagsImpl{Client: cl})
	tools.Register(s, &repo.CreateTagImpl{Client: cl})
	tools.Register(s, &repo.GetCommitStatusImpl{Client: cl})
	tools.Register(s, &repo.CreateCommitStatusImpl{Client: cl})
	tools.Register(s, &repo.GetCIStatusImpl{Client: cl})

	// Wiki tools
	tools.Register(s, &wiki.GetWikiPageImpl{Client: cl})
	tools.Register(s, &wiki.CreateWikiPageImpl{Client: cl})
	tools.Register(s, &wiki.EditWikiPageImpl{Client: cl})
	tools.Register(s, &wiki.DeleteWikiPageImpl{Client: cl})
	tools.Register(s, &wiki.ListWikiPagesImpl{Client: cl})

	// Action tools
	tools.Register(s, &action.ListActionTasksImpl{Client: cl})
	tools.Register(s, &action.ListActionRunsImpl{Client: cl})
	tools.Register(s, &action.GetActionRunImpl{Client: cl})
	tools.Register(s, &action.ListActionRunJobsImpl{Client: cl})
	tools.Register(s, &action.GetActionJobLogsImpl{Client: cl})
}

func createServer(cl *tools.Client) *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{
		Title:   "Forgejo MCP Server",
		Version: types.VERSION[1:], // strip leading 'v'
	}, &mcp.ServerOptions{
		// Keep the SDK's 1000-item default so clients that ignore nextCursor
		// discover the entire current tool catalog in their first response.
		Instructions: "An MCP server to interact with repositories on a Forgejo/Gitea instance.",
	})
	// Enrich schema validation errors so a rejected field name also reports
	// the accepted ones. Must be added before any request is served.
	server.AddReceivingMiddleware(tools.ValidationErrorMiddleware())

	registerCommands(server, cl)

	return server
}
