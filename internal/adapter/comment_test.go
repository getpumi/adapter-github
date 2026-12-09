// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: The Pumi Authors

package adapter

import (
	"encoding/json"
	"net/http"
	"testing"

	forgev1alpha1 "getpumi.dev/pumi/api/gen/pumi/forge/v1alpha1"
)

// commentStub is a forge whose pull request 7 holds the head commit and has
// the comments, whose token is of the user pumi-bot, and which records the
// bodies posted.
func commentStub(t *testing.T, comments []map[string]any) (*action, *[]string) {
	t.Helper()
	var posted []string
	a := githubStub(t, map[string]func(*http.Request) any{
		"GET commits/abc/pulls": func(*http.Request) any {
			return []map[string]any{{"number": 7, "state": "open", "base": map[string]any{"ref": "main"}}}
		},
		"GET issues/7/comments": func(*http.Request) any { return comments },
		"GET /user":             func(*http.Request) any { return map[string]any{"login": "pumi-bot"} },
		"POST issues/7/comments": func(r *http.Request) any {
			var b struct {
				Body string `json:"body"`
			}
			_ = json.NewDecoder(r.Body).Decode(&b)
			posted = append(posted, b.Body)
			return map[string]any{"id": 900, "html_url": "https://x/7#issuecomment-900", "body": b.Body, "user": map[string]any{"login": "pumi-bot"}}
		},
	})
	a.do.Body = "Proposed follow-ups of the plan p\n\nNothing is proposed."
	return a, &posted
}

// commentOf runs the comment action and returns its output.
func commentOf(t *testing.T, a *action) *forgev1alpha1.CommentPosted {
	t.Helper()
	out, err := a.comment(t.Context())
	if err != nil {
		t.Fatalf("comment: %v", err)
	}
	c, ok := out.(*forgev1alpha1.CommentPosted)
	if !ok {
		t.Fatalf("the output is a %T, want CommentPosted", out)
	}
	return c
}

// TestAnotherUsersCommentWithTheFirstLineIsNotTheAdapters: a comment of
// another user with the body's first line does not count as posted, so the
// body is posted (decision 0573).
func TestAnotherUsersCommentWithTheFirstLineIsNotTheAdapters(t *testing.T) {
	a, posted := commentStub(t, []map[string]any{
		{"id": 1, "user": map[string]any{"login": "mallory"}, "body": "Proposed follow-ups of the plan p\n\nNothing is proposed.", "html_url": "https://x/1"},
	})
	c := commentOf(t, a)
	if len(*posted) != 1 || (*posted)[0] != a.do.GetBody() {
		t.Errorf("posted %q, want the body once", *posted)
	}
	if c.GetId() != "900" || c.GetUrl() != "https://x/7#issuecomment-900" {
		t.Errorf("the output is %v, want the posted comment 900", c)
	}
}

// TestTheAdaptersEarlierCommentIsReturned: a comment of the token's own user
// whose first line is the body's is the comment, whatever its other lines,
// and nothing is posted.
func TestTheAdaptersEarlierCommentIsReturned(t *testing.T) {
	a, posted := commentStub(t, []map[string]any{
		{"id": 1, "user": map[string]any{"login": "alice"}, "body": "Looks fine", "html_url": "https://x/1"},
		{"id": 2, "user": map[string]any{"login": "pumi-bot"}, "body": "Proposed follow-ups of the plan p\n\nOther text.", "html_url": "https://x/2"},
	})
	c := commentOf(t, a)
	if len(*posted) != 0 {
		t.Errorf("posted %q, want nothing", *posted)
	}
	if c.GetId() != "2" || c.GetUrl() != "https://x/2" {
		t.Errorf("the output is %v, want the earlier comment 2", c)
	}
}

// TestACommentWithNoBodyFails: the action must give the body to post.
func TestACommentWithNoBodyFails(t *testing.T) {
	a, posted := commentStub(t, nil)
	a.do.Body = ""
	if _, err := a.comment(t.Context()); err == nil {
		t.Error("a comment with no body succeeded, want an error")
	}
	if len(*posted) != 0 {
		t.Errorf("posted %q, want nothing", *posted)
	}
}
