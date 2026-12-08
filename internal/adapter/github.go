// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: The Pumi Authors

package adapter

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

// client calls the REST API of one repository.
type client struct {
	base  string
	token string
	http  *http.Client
}

func newClient(api, repository, token string) *client {
	return &client{base: api + "/repos/" + repository + "/", token: token, http: &http.Client{Timeout: time.Minute}}
}

// apiError is an answer of the REST API that is not a success.
type apiError struct {
	method, path string
	status       int
	message      string
}

func (e *apiError) Error() string {
	return fmt.Sprintf("%s %s answered %d: %s", e.method, e.path, e.status, e.message)
}

// call sends a request about the repository, with in as its JSON body when
// it is not nil, and reads a successful answer's JSON into out.
func (c *client) call(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", Name)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		var answer struct {
			Message string `json:"message"`
		}
		if json.Unmarshal(data, &answer) != nil || answer.Message == "" {
			// An answer that is not GitHub's JSON, such as a proxy's page.
			answer.Message = http.StatusText(resp.StatusCode)
		}
		return &apiError{method: method, path: path, status: resp.StatusCode, message: answer.Message}
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("%s %s: the answer does not parse: %w", method, path, err)
	}
	return nil
}

// pull is a pull request as the REST API gives it.
type pull struct {
	Number  int    `json:"number"`
	State   string `json:"state"`
	HTMLURL string `json:"html_url"`
	Merged  bool   `json:"merged"`
	Merge   string `json:"merge_commit_sha"`
	// MergedAt is set only when the pull request is merged. The listings of
	// pull requests have no "merged" field, which only a single pull request has.
	MergedAt *string `json:"merged_at"`
	Head     struct {
		Ref string `json:"ref"`
		SHA string `json:"sha"`
	} `json:"head"`
	Base struct {
		Ref string `json:"ref"`
	} `json:"base"`
}
