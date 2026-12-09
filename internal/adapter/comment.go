// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: The Pumi Authors

package adapter

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"

	forgev1alpha1 "getpumi.dev/pumi/api/gen/pumi/forge/v1alpha1"
	"google.golang.org/protobuf/proto"
)

// issueComment is a comment on a pull request's conversation as the REST API
// gives it.
type issueComment struct {
	ID   int64  `json:"id"`
	User user   `json:"user"`
	Body string `json:"body"`
	URL  string `json:"html_url"`
}

// comment posts the action's body once as a comment on the conversation of
// the pull request of the head commit. An earlier comment counts as posted
// only when the token's own user wrote it and its first line is the body's,
// which is unique to the plan; the action then reports that comment and posts
// nothing, so that doing the action again posts once (decision 0573).
func (a *action) comment(ctx context.Context) (proto.Message, error) {
	body := a.do.GetBody()
	if strings.TrimSpace(body) == "" {
		return nil, errors.New("the comment names no body")
	}
	p, err := a.pullOfHead(ctx)
	if err != nil {
		return nil, err
	}
	path := "issues/" + strconv.Itoa(p.Number) + "/comments"
	listed, err := allPages[issueComment, arrayPage[issueComment]](ctx, a.api, path+"?")
	if err != nil {
		return nil, err
	}
	var me user
	if err := a.api.callRoot(ctx, http.MethodGet, "/user", nil, &me); err != nil {
		return nil, err
	}
	if me.Login == "" {
		return nil, errors.New("GET /user gave no login for the token's user")
	}
	first := firstLine(body)
	for _, c := range listed {
		if c.User.Login == me.Login && firstLine(c.Body) == first {
			a.logf("the pull request #%d has the comment %d already", p.Number, c.ID)
			return &forgev1alpha1.CommentPosted{Id: strconv.FormatInt(c.ID, 10), Url: c.URL}, nil
		}
	}
	var posted issueComment
	if err := a.api.call(ctx, http.MethodPost, path, map[string]string{"body": body}, &posted); err != nil {
		return nil, err
	}
	a.logf("posted the comment %d on the pull request #%d", posted.ID, p.Number)
	return &forgev1alpha1.CommentPosted{Id: strconv.FormatInt(posted.ID, 10), Url: posted.URL}, nil
}

// firstLine returns the first line of text, without a carriage return at its
// end.
func firstLine(text string) string {
	line, _, _ := strings.Cut(text, "\n")
	return strings.TrimSuffix(line, "\r")
}
