// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: The Pumi Authors

package adapter

import (
	"context"
	"errors"
	"fmt"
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
	first := firstLine(body)
	if strings.TrimSpace(first) == "" {
		return nil, errors.New("the comment's body starts with an empty line, and its first line must identify the comment")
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
	me, err := a.tokenUser(ctx)
	if err != nil {
		return nil, err
	}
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

// tokenUser returns the login of the token's own user, which GET /user
// gives. A token that has no user of its own, such as a GitHub App
// installation token, gets 403 there.
func (a *action) tokenUser(ctx context.Context) (user, error) {
	const need = "the adapter needs the login of the token's own user from GET /user"
	var me user
	if err := a.api.callRoot(ctx, http.MethodGet, "/user", nil, &me); err != nil {
		if refused, ok := errors.AsType[*apiError](err); ok {
			return user{}, fmt.Errorf("%s, which answered %d: %s; a GitHub App installation token gets 403 there", need, refused.status, refused.message)
		}
		return user{}, fmt.Errorf("%s: %w", need, err)
	}
	if me.Login == "" {
		return user{}, errors.New(need + ", which gave no login")
	}
	return me, nil
}

// firstLine returns the first line of text, without a carriage return at its
// end.
func firstLine(text string) string {
	line, _, _ := strings.Cut(text, "\n")
	return strings.TrimSuffix(line, "\r")
}
