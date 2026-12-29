// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.
//
// Copyright © 2025 Ronmi Ren <ronmi.ren@gmail.com>

package tools

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/raohwork/forgejo-mcp/types"
)

// nameToWikiSubURL converts a wiki page title (as displayed by the Forgejo/
// Gitea UI and returned by list_wiki_pages) into the URL-encoded sub_url
// slug expected by the wiki page endpoints:
//   - Spaces become hyphens
//   - Each path segment is percent-encoded and joined with "%2F"
//   - Nested pages (title contains "/") get a ".-" suffix appended, matching
//     what Gitea/Forgejo actually returns as sub_url (verified against a
//     live Gitea 1.25.4 instance; see raohwork/forgejo-mcp#6)
//   - Input that already looks like an encoded sub_url (contains "%2f",
//     case-insensitive) is returned unchanged to avoid double-encoding
func nameToWikiSubURL(name string) string {
	if strings.Contains(strings.ToLower(name), "%2f") {
		return name
	}

	slug := strings.ReplaceAll(name, " ", "-")

	if !strings.Contains(slug, "/") {
		return url.PathEscape(slug)
	}

	parts := strings.Split(slug, "/")
	for i, part := range parts {
		parts[i] = url.PathEscape(part)
	}
	result := strings.Join(parts, "%2F")

	if !strings.HasSuffix(result, ".-") {
		result += ".-"
	}

	return result
}

// wikiPageEndpoints returns the paths to try for a wiki page: first pageName as
// given, which may be a sub_url slug, then the slug derived from it as a title.
// There is only one path when both are the same.
func wikiPageEndpoints(owner, repo, pageName string) ([]string, error) {
	if err := checkPathText(pageName, false); err != nil {
		return nil, fmt.Errorf("invalid page_name: %w", err)
	}
	given := strings.NewReplacer("?", "%3F", "#", "%23").Replace(pageName)
	if _, err := url.PathUnescape(given); err != nil {
		// A title with a literal percent sign, not an encoded slug.
		given = strings.ReplaceAll(url.PathEscape(pageName), "%2F", "/")
	}
	names := []string{given}
	if slug := nameToWikiSubURL(pageName); slug != given {
		// A title containing "%2f" is passed through unescaped.
		names = append(names, strings.NewReplacer("?", "%3F", "#", "%23").Replace(slug))
	}
	var out []string
	for _, name := range names {
		endpoint, err := repoEndpoint(owner, repo, "/wiki/page/%s", name)
		if err != nil {
			return nil, err
		}
		out = append(out, endpoint)
	}
	return out, nil
}

// sendWikiPageRequest sends a request for one page. The API only accepts the
// slug form, so if the first path answers 404 the second one is tried; if that
// fails too, the first error is returned.
func (c *Client) sendWikiPageRequest(method, owner, repo, pageName string, param, result any) error {
	endpoints, err := wikiPageEndpoints(owner, repo, pageName)
	if err != nil {
		return err
	}
	first := c.sendSimpleRequest(method, endpoints[0], param, result)
	if first == nil || !isNotFoundErr(first) || len(endpoints) == 1 {
		return first
	}
	if c.sendSimpleRequest(method, endpoints[1], param, result) == nil {
		return nil
	}
	return first
}

// MyListWikiPages lists all wiki pages in a repository.
// It paginates through all results since the Gitea/Forgejo API defaults
// to returning only 30 items per page.
// GET /repos/{owner}/{repo}/wiki/pages
func (c *Client) MyListWikiPages(owner, repo string) ([]*types.MyWikiPageMetaData, error) {
	var allPages []*types.MyWikiPageMetaData
	page := 1
	limit := 50

	for {
		endpoint, err := repoEndpoint(owner, repo, "/wiki/pages?page=%d&limit=%d", page, limit)
		if err != nil {
			return nil, err
		}

		var result []*types.MyWikiPageMetaData
		err = c.sendSimpleRequest("GET", endpoint, nil, &result)
		if err != nil {
			// First page error means wiki not initialized or other failure
			if page == 1 {
				return nil, err
			}
			// Later page errors mean we've exhausted results
			break
		}

		allPages = append(allPages, result...)

		// If we got fewer than limit, we've reached the last page
		if len(result) < limit {
			break
		}
		page++
	}

	return allPages, nil
}

// MyGetWikiPage gets a single wiki page by name.
// GET /repos/{owner}/{repo}/wiki/page/{pageName}
//
// pageName may be either the raw sub_url slug (as returned by
// list_wiki_pages) or the human-readable page title (as displayed by the
// UI). The API only accepts the slug form, so if the first request 404s,
// pageName is converted via nameToWikiSubURL and retried once. This avoids
// forcing callers to know about Gitea's internal slug encoding.
func (c *Client) MyGetWikiPage(owner, repo, pageName string) (*types.MyWikiPage, error) {
	var result types.MyWikiPage
	if err := c.sendWikiPageRequest("GET", owner, repo, pageName, nil, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

// MyCreateWikiPage creates a new wiki page.
// POST /repos/{owner}/{repo}/wiki/new
func (c *Client) MyCreateWikiPage(owner, repo string, options types.MyCreateWikiPageOptions) (*types.MyWikiPage, error) {
	endpoint, err := repoEndpoint(owner, repo, "/wiki/new")
	if err != nil {
		return nil, err
	}
	var result types.MyWikiPage
	if err := c.sendSimpleRequest("POST", endpoint, options, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

// MyDeleteWikiPage deletes a wiki page.
// DELETE /repos/{owner}/{repo}/wiki/page/{pageName}
//
// See MyGetWikiPage for why pageName is retried as a slug on 404.
func (c *Client) MyDeleteWikiPage(owner, repo, pageName string) error {
	return c.sendWikiPageRequest("DELETE", owner, repo, pageName, nil, nil)
}

// MyEditWikiPage edits an existing wiki page.
// PATCH /repos/{owner}/{repo}/wiki/page/{pageName}
//
// See MyGetWikiPage for why pageName is retried as a slug on 404.
func (c *Client) MyEditWikiPage(owner, repo, pageName string, options types.MyCreateWikiPageOptions) (*types.MyWikiPage, error) {
	var result types.MyWikiPage
	if err := c.sendWikiPageRequest("PATCH", owner, repo, pageName, options, &result); err != nil {
		return nil, err
	}
	return &result, nil
}
