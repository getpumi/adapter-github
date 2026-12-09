// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: The Pumi Authors

package adapter

import (
	"encoding/json"
	"net/http"
	"strconv"
	"testing"

	forgev1alpha1 "getpumi.dev/pumi/api/gen/pumi/forge/v1alpha1"
)

// TestTheLinesOfALineComment: the lines a comment names are the last lines
// of its diff hunk, without their diff prefix and never the hunk's header.
func TestTheLinesOfALineComment(t *testing.T) {
	for _, c := range []struct {
		hunk        string
		start, line int32
		want        string
	}{
		{"@@ -10,3 +10,3 @@\n func f() {\n-\told()\n+\tnew()", 0, 12, "\tnew()"},
		{"@@ -1,4 +1,4 @@\n package b\n \n+var third = 3\n+var fourth = 4", 3, 4, "var third = 3\nvar fourth = 4"},
		{"@@ -7 +7 @@\n+var seventh = 7", 5, 7, "var seventh = 7"},
		{"", 0, 1, ""},
	} {
		if got := commentedLines(c.hunk, "RIGHT", c.start, c.line); got != c.want {
			t.Errorf("commentedLines(%q, %d, %d) = %q, want %q", c.hunk, c.start, c.line, got, c.want)
		}
	}
}

// reviewsStub is a forge whose pull request 7 holds the head commit, with
// count reviews, each with one line comment.
func reviewsStub(t *testing.T, count int) *action {
	t.Helper()
	page := func(r *http.Request, items func(i int) map[string]any) any {
		n, _ := strconv.Atoi(r.URL.Query().Get("page"))
		size, _ := strconv.Atoi(r.URL.Query().Get("per_page"))
		if size == 0 {
			size = 30
		}
		out := []map[string]any{}
		for i := max(n-1, 0) * size; i < min(max(n, 1)*size, count); i++ {
			out = append(out, items(i))
		}
		return out
	}
	routes := map[string]func(*http.Request) any{
		"GET commits/abc/pulls": func(*http.Request) any {
			return []map[string]any{{"number": 7, "state": "open", "base": map[string]any{"ref": "main"}}}
		},
		"GET pulls/7/reviews": func(r *http.Request) any {
			return page(r, func(i int) map[string]any {
				state := "COMMENTED"
				if i == count-1 {
					state = "DISMISSED"
				}
				return map[string]any{"id": 1000 + i, "user": map[string]any{"login": "u" + strconv.Itoa(i)}, "state": state,
					"body": "b", "commit_id": "abc", "html_url": "https://x/" + strconv.Itoa(i)}
			})
		},
	}
	for i := range count {
		routes["GET pulls/7/reviews/"+strconv.Itoa(1000+i)+"/comments"] = func(*http.Request) any {
			return []map[string]any{{"id": 5000 + i, "user": map[string]any{"login": "u"}, "path": "a.go", "line": nil,
				"original_line": 3, "body": "c", "diff_hunk": "@@ -1 +1,3 @@\n+x\n+y\n+z"}}
		}
	}
	return githubStub(t, routes)
}

// TestEveryReviewOfEveryPageIsRead: the reviews of every page count, each
// with its state and its line comments; an outdated comment, which has no
// line, gives its original one.
func TestEveryReviewOfEveryPageIsRead(t *testing.T) {
	a := reviewsStub(t, 120)
	out, err := a.reviews(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	got, ok := out.(*forgev1alpha1.Reviews)
	if !ok {
		t.Fatalf("the output is a %T, want Reviews", out)
	}
	if got.GetHeadCommit() != "abc" || got.GetPullRequest() != "7" || len(got.GetReviews()) != 120 {
		t.Fatalf("the output is of %q and %q with %d reviews, want abc, 7 and 120", got.GetHeadCommit(), got.GetPullRequest(), len(got.GetReviews()))
	}
	last := got.GetReviews()[119]
	if last.GetState() != forgev1alpha1.Reviews_Review_STATE_DISMISSED || last.GetId() != "1119" || last.GetLogin() != "u119" || last.GetUrl() != "https://x/119" {
		t.Errorf("the last review is %v, want 1119 of u119, dismissed", last)
	}
	c := last.GetComments()
	if len(c) != 1 || c[0].GetLine() != 3 || c[0].GetLines() != "z" || c[0].GetPath() != "a.go" || c[0].GetId() != "5119" {
		t.Errorf("the last review's comments are %v, want 5119 on line 3 of a.go with \"z\"", c)
	}
}

// TestTheLinesOfACommentAreOfItsSide: a comment on the new file's lines
// (side RIGHT) names no removed line, and one on the old file's lines (side
// LEFT) names no added line, also when the hunk mixes them; an outdated
// comment gives the lines of its original side.
func TestTheLinesOfACommentAreOfItsSide(t *testing.T) {
	for _, c := range []struct{ name, json, want string }{
		{"right", `{"id":1,"path":"a.go","side":"RIGHT","start_side":"RIGHT","line":3,"start_line":2,` +
			`"diff_hunk":"@@ -1,4 +1,4 @@\n a\n-old1\n+new1\n-old2\n+new2"}`, "new1\nnew2"},
		{"left", `{"id":2,"path":"a.go","side":"LEFT","start_side":"LEFT","line":3,"start_line":2,` +
			`"diff_hunk":"@@ -1,4 +1,4 @@\n a\n-old1\n+new1\n-old2"}`, "old1\nold2"},
		{"outdated left", `{"id":3,"path":"a.go","side":"LEFT","start_side":"LEFT","line":null,"original_line":3,"original_start_line":2,` +
			`"diff_hunk":"@@ -1,4 +1,4 @@\n a\n-old1\n+new1\n-old2"}`, "old1\nold2"},
	} {
		t.Run(c.name, func(t *testing.T) {
			var l lineComment
			if err := json.Unmarshal([]byte(c.json), &l); err != nil {
				t.Fatal(err)
			}
			if got := l.output().GetLines(); got != c.want {
				t.Errorf("the lines are %q, want %q", got, c.want)
			}
		})
	}
}

// TestAPendingReviewIsNotReported: a pending review, which only its author
// sees and which GitHub has not submitted, is left out.
func TestAPendingReviewIsNotReported(t *testing.T) {
	a := githubStub(t, map[string]func(*http.Request) any{
		"GET commits/abc/pulls": func(*http.Request) any {
			return []map[string]any{{"number": 7, "state": "open", "base": map[string]any{"ref": "main"}}}
		},
		"GET pulls/7/reviews": func(*http.Request) any {
			return []map[string]any{
				{"id": 1, "user": map[string]any{"login": "u"}, "state": "PENDING", "body": "draft", "commit_id": "abc"},
				{"id": 2, "user": map[string]any{"login": "u"}, "state": "APPROVED", "body": "ok", "commit_id": "abc"},
			}
		},
		"GET pulls/7/reviews/1/comments": func(*http.Request) any { return []map[string]any{} },
		"GET pulls/7/reviews/2/comments": func(*http.Request) any { return []map[string]any{} },
	})
	out, err := a.reviews(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	got, ok := out.(*forgev1alpha1.Reviews)
	if !ok {
		t.Fatalf("the output is a %T, want Reviews", out)
	}
	if len(got.GetReviews()) != 1 || got.GetReviews()[0].GetId() != "2" {
		t.Errorf("the reviews are %v, want only the approval 2", got.GetReviews())
	}
}

// TestACommentOnAWholeFileGoesIntoTheReviewsBody: a review comment on a whole
// file has no line, so it is added to the body of its review with its path,
// and only the comments on lines are line comments.
func TestACommentOnAWholeFileGoesIntoTheReviewsBody(t *testing.T) {
	a := githubStub(t, map[string]func(*http.Request) any{
		"GET commits/abc/pulls": func(*http.Request) any {
			return []map[string]any{{"number": 7, "state": "open", "base": map[string]any{"ref": "main"}}}
		},
		"GET pulls/7/reviews": func(*http.Request) any {
			return []map[string]any{{"id": 1, "user": map[string]any{"login": "u"}, "state": "CHANGES_REQUESTED",
				"body": "Please fix", "commit_id": "abc", "html_url": "https://x/1"}}
		},
		"GET pulls/7/reviews/1/comments": func(*http.Request) any {
			return []map[string]any{
				{"id": 2, "user": map[string]any{"login": "u"}, "path": "doc.md", "subject_type": "file",
					"line": nil, "original_line": nil, "body": "Split this file"},
				{"id": 3, "user": map[string]any{"login": "u"}, "path": "a.go", "side": "RIGHT", "line": 1,
					"body": "Rename", "diff_hunk": "@@ -0,0 +1 @@\n+x"},
			}
		},
	})
	out, err := a.reviews(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	reviews, ok := out.(*forgev1alpha1.Reviews)
	if !ok {
		t.Fatalf("the output is a %T, want Reviews", out)
	}
	got := reviews.GetReviews()
	if len(got) != 1 {
		t.Fatalf("the reviews are %v, want one", got)
	}
	if want := "Please fix\n\nOn `doc.md`: Split this file"; got[0].GetBody() != want {
		t.Errorf("the review's body is %q, want %q", got[0].GetBody(), want)
	}
	if c := got[0].GetComments(); len(c) != 1 || c[0].GetId() != "3" || c[0].GetLine() != 1 {
		t.Errorf("the line comments are %v, want only 3 on line 1", c)
	}
}
