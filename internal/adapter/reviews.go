// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: The Pumi Authors

package adapter

import (
	"context"
	"strconv"
	"strings"

	eventsv1alpha1 "getpumi.dev/pumi/api/gen/pumi/events/v1alpha1"
	forgev1alpha1 "getpumi.dev/pumi/api/gen/pumi/forge/v1alpha1"
	"google.golang.org/protobuf/proto"
)

// review is a review of a pull request as the REST API gives it.
type review struct {
	ID       int64  `json:"id"`
	User     user   `json:"user"`
	State    string `json:"state"`
	Body     string `json:"body"`
	CommitID string `json:"commit_id"`
	URL      string `json:"html_url"`
}

// lineComment is a comment of a review on lines of a pull request's diff as
// the REST API gives it. Line and StartLine are null for a comment that is
// outdated, whose lines a later commit changed; it keeps the original ones.
type lineComment struct {
	ID                int64  `json:"id"`
	User              user   `json:"user"`
	Path              string `json:"path"`
	Line              *int32 `json:"line"`
	StartLine         *int32 `json:"start_line"`
	OriginalLine      *int32 `json:"original_line"`
	OriginalStartLine *int32 `json:"original_start_line"`
	// Side is LEFT for a comment on the old file's lines and RIGHT for one
	// on the new file's lines.
	Side     string `json:"side"`
	Body     string `json:"body"`
	DiffHunk string `json:"diff_hunk"`
}

// onFile reports whether c is a comment on a whole file, which has no line,
// current or original. Pumi's line comments name a line, so the comment goes
// into its review's body with its path instead.
func (c lineComment) onFile() bool {
	return c.Line == nil && c.OriginalLine == nil
}

// reviewStates are the states of the REST API's reviews. A review that is
// pending, which only its author sees, has none.
var reviewStates = map[string]forgev1alpha1.Reviews_Review_State{
	"CHANGES_REQUESTED": forgev1alpha1.Reviews_Review_STATE_CHANGES_REQUESTED,
	"COMMENTED":         forgev1alpha1.Reviews_Review_STATE_COMMENTED,
	"APPROVED":          forgev1alpha1.Reviews_Review_STATE_APPROVED,
	"DISMISSED":         forgev1alpha1.Reviews_Review_STATE_DISMISSED,
}

// reviews reports every review of the pull request of the head commit, with
// its state, body, author, commit and web URL, and its line comments with the
// text of the lines that each names (review-comments RVW-003). The runner
// decides which of them count, so a review of an earlier commit is reported
// too, with that commit.
func (a *action) reviews(ctx context.Context) (proto.Message, error) {
	p, err := a.pullOfHead(ctx)
	if err != nil {
		return nil, err
	}
	number := strconv.Itoa(p.Number)
	listed, err := allPages[review, arrayPage[review]](ctx, a.api, "pulls/"+number+"/reviews?")
	if err != nil {
		return nil, err
	}
	out := &forgev1alpha1.Reviews{HeadCommit: a.head(), PullRequest: number}
	for _, r := range listed {
		state, ok := reviewStates[r.State]
		if !ok {
			continue
		}
		id := strconv.FormatInt(r.ID, 10)
		comments, err := allPages[lineComment, arrayPage[lineComment]](ctx, a.api, "pulls/"+number+"/reviews/"+id+"/comments?")
		if err != nil {
			return nil, err
		}
		item := &forgev1alpha1.Reviews_Review{
			Id: id, Login: r.User.Login, State: state, Body: r.Body, Commit: r.CommitID, Url: r.URL,
		}
		for _, c := range comments {
			if c.onFile() {
				item.Body = strings.TrimLeft(item.GetBody()+"\n\nOn `"+c.Path+"`: "+c.Body, "\n")
				continue
			}
			item.Comments = append(item.Comments, c.output())
		}
		out.Reviews = append(out.Reviews, item)
	}
	a.logf("read %d reviews of the pull request #%d", len(out.GetReviews()), p.Number)
	return out, nil
}

// output is the line comment as Pumi records it. An outdated comment gives
// its original lines.
func (c lineComment) output() *eventsv1alpha1.ApprovalRecorded_LineComment {
	line, start := c.Line, c.StartLine
	if line == nil {
		line, start = c.OriginalLine, c.OriginalStartLine
	}
	var l, s int32
	if line != nil {
		l = *line
	}
	if start != nil {
		s = *start
	}
	return &eventsv1alpha1.ApprovalRecorded_LineComment{
		Id: strconv.FormatInt(c.ID, 10), Path: c.Path, Line: l, StartLine: s,
		Lines: commentedLines(c.DiffHunk, c.Side, s, l), Body: c.Body, Author: c.User.Login,
	}
}

// commentedLines returns the text of the lines that a comment names, from
// start to line, or line alone when start is 0. GitHub's diff hunk of a
// comment ends at its last line, so they are the hunk's last lines of the
// comment's side: for side LEFT the old file's, without the added lines, and
// otherwise the new file's, without the removed lines. They come without the
// prefix of each diff line and never with the hunk's header or a line that
// says a file has no newline at its end.
func commentedLines(hunk, side string, start, line int32) string {
	n := 1
	if start > 0 && line >= start {
		n = int(line-start) + 1
	}
	other := "-"
	if side == "LEFT" {
		other = "+"
	}
	var body []string
	for _, l := range strings.Split(hunk, "\n") {
		if strings.HasPrefix(l, "@@") || strings.HasPrefix(l, `\`) || strings.HasPrefix(l, other) {
			continue
		}
		body = append(body, l)
	}
	if len(body) == 1 && body[0] == "" {
		return ""
	}
	lines := body[max(len(body)-n, 0):]
	for i, l := range lines {
		lines[i] = l[min(1, len(l)):]
	}
	return strings.Join(lines, "\n")
}
