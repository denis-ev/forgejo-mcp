// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.
//
// Copyright © 2025 Ronmi Ren <ronmi.ren@gmail.com>

package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"

	"github.com/hashicorp/go-version"
	"github.com/raohwork/forgejo-mcp/types"
)

var UserAgent = "Forgejo-MCP/" + types.VERSION

// Client wraps the Forgejo SDK client with additional functionality for
// unsupported API endpoints. It provides methods for JSON requests and
// multipart file uploads with manual authentication.
//
// The SDK client itself is not exposed: client_sdk.go has a method for every
// SDK call in use, which confines the request and replaces its errors.
type Client struct {
	ctx     context.Context
	cl      *http.Client
	base    string
	token   string
	version string
	// parsed is version in comparable form.
	parsed *version.Version
}

// NewClient creates a new Client instance with extended functionality beyond
// the standard Forgejo SDK. This client supports custom API endpoints that
// are not available in the SDK, such as issue dependencies, wiki pages,
// and Forgejo Actions.
//
// Parameters:
//   - base: Forgejo server base URL (e.g., "https://git.example.com")
//   - token: API access token for authentication
//   - serverVersion: Forgejo version string to skip version check, empty to auto-detect
//   - cl: HTTP client to use, nil for http.DefaultClient
//
// The client uses manual token authentication for custom endpoints while
// preserving full SDK functionality for supported operations.
func NewClient(base, token, serverVersion string, cl *http.Client) (*Client, error) {
	if cl == nil {
		cl = http.DefaultClient
	}
	base = strings.TrimRight(base, "/")
	u, err := url.Parse(base)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		// The address may contain a password, so it is not repeated.
		return nil, errors.New("the server address must be a URL such as https://git.example.com")
	}
	c := &Client{
		ctx: context.Background(),
		// Every request, including those of the SDK, passes the guard.
		cl:      guardClient(cl, u),
		base:    base,
		token:   token,
		version: serverVersion,
	}
	if c.version == "" {
		var v struct {
			Version string `json:"version"`
		}
		if err := c.sendSimpleRequest(http.MethodGet, apiPrefix+"version", nil, &v); err != nil {
			return nil, fmt.Errorf("could not read the version of the server: %w", err)
		}
		if c.version = v.Version; c.version == "" {
			return nil, errors.New("the server did not report its version")
		}
	}
	// Let the SDK check the version once, with an operation that sends nothing.
	if _, err := c.sdkFor(http.MethodGet, apiPrefix+"version"); err != nil {
		return nil, errors.New("the version of the server is not supported or not recognizable")
	}
	if c.parsed, err = version.NewVersion(c.version); err != nil {
		return nil, errors.New("the version of the server is not supported or not recognizable")
	}
	return c, nil
}

// newRequest builds a request for an API endpoint and authorizes exactly that.
func (c *Client) newRequest(ctx context.Context, method, endpoint string, body io.Reader) (*http.Request, error) {
	ctx, err := authorize(ctx, method, endpoint)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+endpoint, body)
	if err != nil {
		return nil, safeError(nil, err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", UserAgent)
	if c.token != "" {
		req.Header.Set("Authorization", "token "+c.token)
	}
	return req, nil
}

// sendJSON sends a request with param as its JSON body, if it is not nil. The
// caller closes the body of the response, whose status can be anything.
func (c *Client) sendJSON(ctx context.Context, method, endpoint string, param any) (*http.Response, error) {
	var body io.Reader
	if param != nil {
		data, err := json.Marshal(param)
		if err != nil {
			return nil, fmt.Errorf("failed to marshal request: %w", err)
		}
		body = bytes.NewReader(data)
	}
	req, err := c.newRequest(ctx, method, endpoint, body)
	if err != nil {
		return nil, err
	}
	if param != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.cl.Do(req)
	if err != nil {
		return nil, safeError(nil, err)
	}
	return resp, nil
}

// decodeResponse handles the response of a call that returns JSON or nothing.
func decodeResponse(resp *http.Response, out any) error {
	if resp.StatusCode >= 300 {
		return newAPIError(resp)
	}
	// Some endpoints answer 204 No Content on success.
	if resp.StatusCode == http.StatusNoContent || out == nil {
		return nil
	}
	return safeError(resp, json.NewDecoder(resp.Body).Decode(out))
}

// sendSimpleRequest handles pure JSON API requests
// method: HTTP method (GET, POST, PATCH, DELETE)
// endpoint: API endpoint path (relative to base URL)
// paramObj: request parameter object (JSON serialized), can be nil for GET/DELETE
// respObj: response data receiver object (JSON deserialized)
func (c *Client) sendSimpleRequest(method, endpoint string, paramObj, respObj any) error {
	resp, err := c.sendJSON(c.ctx, method, endpoint, paramObj)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return decodeResponse(resp, respObj)
}

// sendRawRequest performs a JSON GET/DELETE/POST request but returns the raw
// response body instead of decoding it as JSON. This is needed for endpoints
// that return plaintext (e.g. Actions job logs) rather than a JSON payload.
func (c *Client) sendRawRequest(method, endpoint string, paramObj any) ([]byte, error) {
	resp, err := c.sendJSON(c.ctx, method, endpoint, paramObj)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return nil, newAPIError(resp)
	}
	data, err := io.ReadAll(resp.Body)
	return data, safeError(resp, err)
}

// sendUploadRequest handles file upload requests (multipart/form-data)
// endpoint: API endpoint path (fixed to use POST)
// filename: upload file name
// file: file content
// extraFields: additional form fields
// respObj: response data receiver object (JSON deserialized)
func (c *Client) sendUploadRequest(endpoint, filename string, file io.Reader, extraFields map[string]string, respObj any) error {
	// Create multipart form data
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)

	// Add extra fields
	for key, value := range extraFields {
		if err := writer.WriteField(key, value); err != nil {
			return fmt.Errorf("failed to write field %s: %w", key, err)
		}
	}

	// Add file
	part, err := writer.CreateFormFile("attachment", filename)
	if err != nil {
		return fmt.Errorf("failed to create form file: %w", err)
	}

	if _, err := io.Copy(part, file); err != nil {
		return fmt.Errorf("failed to copy file content: %w", err)
	}

	if err := writer.Close(); err != nil {
		return fmt.Errorf("failed to close multipart writer: %w", err)
	}

	req, err := c.newRequest(c.ctx, http.MethodPost, endpoint, &buf)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())
	resp, err := c.cl.Do(req)
	if err != nil {
		return safeError(nil, err)
	}
	defer resp.Body.Close()
	return decodeResponse(resp, respObj)
}
