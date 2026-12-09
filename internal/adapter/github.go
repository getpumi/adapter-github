// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: The Pumi Authors

package adapter

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"time"
)

// client calls the REST API of one repository.
type client struct {
	root  string
	base  string
	token string
	http  *http.Client
}

func newClient(api, repository, token string) *client {
	return &client{root: api, base: api + "/repos/" + repository + "/", token: token, http: &http.Client{Timeout: time.Minute}}
}

// user is a user as the REST API gives it, such as the author of a review
// or a comment, or the token's own user.
type user struct {
	Login string `json:"login"`
}

// arrayPage is a page of a list that the REST API gives as a JSON array,
// without a total, so that only a short page ends the list.
type arrayPage[T any] []T

func (p arrayPage[T]) list() ([]T, int) { return p, math.MaxInt }

// apiError is an answer of the REST API that is not a success.
type apiError struct {
	method, path string
	status       int
	message      string
}

func (e *apiError) Error() string {
	return fmt.Sprintf("%s %s answered %d: %s", e.method, e.path, e.status, e.message)
}

// errorMessage returns the message of an answer that is not a success:
// GitHub's top-level message followed by each entry of its errors list, which
// says what was refused, such as a body that is too long. An entry is an
// object with a message, an object with only a resource, field and code, or a
// string; any other entry, and an errors value that is not a list, is left out,
// so that the top-level message is always kept.
func errorMessage(status int, data []byte) string {
	var answer struct {
		Message string          `json:"message"`
		Errors  json.RawMessage `json:"errors"`
	}
	if json.Unmarshal(data, &answer) != nil || answer.Message == "" {
		// An answer that is not GitHub's JSON, such as a proxy's page.
		return http.StatusText(status)
	}
	parts := []string{answer.Message}
	var list []json.RawMessage
	_ = json.Unmarshal(answer.Errors, &list)
	for _, raw := range list {
		var text string
		if json.Unmarshal(raw, &text) == nil {
			if text != "" {
				parts = append(parts, text)
			}
			continue
		}
		var entry struct {
			Resource string `json:"resource"`
			Field    string `json:"field"`
			Code     string `json:"code"`
			Message  string `json:"message"`
		}
		if json.Unmarshal(raw, &entry) != nil {
			continue
		}
		if entry.Message != "" {
			parts = append(parts, entry.Message)
			continue
		}
		if words := strings.Fields(entry.Resource + " " + entry.Field + " " + entry.Code); len(words) > 0 {
			parts = append(parts, strings.Join(words, " "))
		}
	}
	return strings.Join(parts, "; ")
}

// call sends a request about the repository, at path below the repository's
// URL, with in as its JSON body when it is not nil, and reads a successful
// answer's JSON into out.
func (c *client) call(ctx context.Context, method, path string, in, out any) error {
	return c.send(ctx, method, c.base+path, path, in, out)
}

// callRoot sends a request at path below the API's root, such as /user,
// which is about no repository, as call does.
func (c *client) callRoot(ctx context.Context, method, path string, in, out any) error {
	return c.send(ctx, method, c.root+path, path, in, out)
}

// send sends a request to the URL at, whose path an error names as path.
func (c *client) send(ctx context.Context, method, at, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, at, body)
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
		return &apiError{method: method, path: path, status: resp.StatusCode, message: errorMessage(resp.StatusCode, data)}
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
