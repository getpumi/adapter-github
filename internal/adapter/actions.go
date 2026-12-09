// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: The Pumi Authors

package adapter

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	eventsv1alpha1 "getpumi.dev/pumi/api/gen/pumi/events/v1alpha1"
	factsv1alpha1 "getpumi.dev/pumi/api/gen/pumi/facts/v1alpha1"
	forgev1alpha1 "getpumi.dev/pumi/api/gen/pumi/forge/v1alpha1"
	harnessv1alpha1 "getpumi.dev/pumi/api/gen/pumi/harness/v1alpha1"
	"google.golang.org/protobuf/proto"
)

// action is one forge action of an invocation.
type action struct {
	forge *harnessv1alpha1.Forge
	do    *harnessv1alpha1.ForgeAction
	owner string
	api   *client
	git   *gitRepo
	log   io.Writer
}

// run does the action and returns its output message.
// objectName is the name of a git object, SHA-1 or SHA-256, which goes into
// the API's paths as it is.
var objectName = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)

// escapeRef escapes each part of the branch name ref for a path of the API,
// keeping its slashes, as GitHub's compare takes a branch such as release/1.
func escapeRef(ref string) string {
	parts := strings.Split(ref, "/")
	for i, part := range parts {
		parts[i] = url.PathEscape(part)
	}
	return strings.Join(parts, "/")
}

func (a *action) run(ctx context.Context) (proto.Message, error) {
	if a.do.GetHeadCommit().GetName() == "" {
		return nil, errors.New("the action names no head commit")
	}
	if !objectName.MatchString(a.head()) {
		return nil, fmt.Errorf("the head commit %q is not the name of a commit", a.head())
	}
	if a.do.GetTrunk() == "" {
		return nil, errors.New("the action names no trunk")
	}
	switch a.do.GetKind() {
	case harnessv1alpha1.ForgeAction_KIND_PUSH:
		return a.push(ctx)
	case harnessv1alpha1.ForgeAction_KIND_CHECK_RESULTS:
		return a.checkResults(ctx)
	case harnessv1alpha1.ForgeAction_KIND_HEAD_STATE:
		return a.headState(ctx)
	case harnessv1alpha1.ForgeAction_KIND_MERGE:
		return a.merge(ctx)
	case harnessv1alpha1.ForgeAction_KIND_MERGE_STATUS:
		return a.mergeStatus(ctx)
	case harnessv1alpha1.ForgeAction_KIND_UPDATE:
		return a.update(ctx)
	case harnessv1alpha1.ForgeAction_KIND_REVIEWS:
		return a.reviews(ctx)
	case harnessv1alpha1.ForgeAction_KIND_COMMENT:
		return a.comment(ctx)
	case harnessv1alpha1.ForgeAction_KIND_UNSPECIFIED:
	}
	return nil, fmt.Errorf("the forge action %v is not one the adapter knows", a.do.GetKind())
}

func (a *action) head() string { return a.do.GetHeadCommit().GetName() }

func (a *action) logf(format string, args ...any) {
	_, _ = fmt.Fprintf(a.log, Name+": "+format+"\n", args...)
}

// push writes the head commit into the workspace's repository, makes the
// branch point at it on the forge and opens the one pull request of the
// branch into the trunk, or updates its title and body.
func (a *action) push(ctx context.Context) (proto.Message, error) {
	branch := a.do.GetBranch()
	if branch == "" {
		return nil, errors.New("the push names no branch")
	}
	if err := a.git.fetchTrunk(ctx, a.do.GetTrunk()); err != nil {
		return nil, err
	}
	name, err := a.git.writeCommit(ctx, a.do.GetHeadCommit().GetText())
	if err != nil {
		return nil, err
	}
	if name != a.head() {
		return nil, fmt.Errorf("the head commit's text names the commit %s, not %s", name, a.head())
	}
	if err := a.git.push(ctx, a.head(), branch); err != nil {
		return nil, err
	}
	a.logf("pushed %s to %s", a.head(), branch)
	p, err := a.openPull(ctx, branch)
	if err != nil {
		return nil, err
	}
	if err := a.keepStart(ctx); err != nil {
		return nil, err
	}
	return &forgev1alpha1.PullRequest{Id: strconv.Itoa(p.Number), Url: p.HTMLURL, Branch: branch, HeadCommit: a.head()}, nil
}

// openPull opens the pull request of the branch into the trunk, or updates
// the one that is open.
func (a *action) openPull(ctx context.Context, branch string) (*pull, error) {
	q := url.Values{"head": {a.owner + ":" + branch}, "base": {a.do.GetTrunk()}, "state": {"open"}}
	var open []pull
	if err := a.api.call(ctx, http.MethodGet, "pulls?"+q.Encode(), nil, &open); err != nil {
		return nil, err
	}
	text := map[string]string{"title": a.do.GetTitle(), "body": a.do.GetBody()}
	var p pull
	if len(open) > 0 {
		if err := a.api.call(ctx, http.MethodPatch, "pulls/"+strconv.Itoa(open[0].Number), text, &p); err != nil {
			return nil, err
		}
		a.logf("updated the pull request #%d", p.Number)
		return &p, nil
	}
	text["head"], text["base"] = branch, a.do.GetTrunk()
	if err := a.api.call(ctx, http.MethodPost, "pulls", text, &p); err != nil {
		return nil, err
	}
	a.logf("opened the pull request #%d", p.Number)
	return &p, nil
}

// pullOfHead returns the pull request into the trunk that holds the head
// commit: an open one, else a merged one, else one that is closed. A closed
// pull request of an earlier attempt must not hide the merged one.
func (a *action) pullOfHead(ctx context.Context) (*pull, error) {
	var pulls []pull
	if err := a.api.call(ctx, http.MethodGet, "commits/"+a.head()+"/pulls?per_page=100", nil, &pulls); err != nil {
		return nil, err
	}
	var found *pull
	for i := range pulls {
		p := &pulls[i]
		if p.Base.Ref != a.do.GetTrunk() {
			continue
		}
		if p.State == "open" {
			return p, nil
		}
		if found == nil || (found.MergedAt == nil && p.MergedAt != nil) {
			found = p
		}
	}
	if found == nil {
		return nil, fmt.Errorf("no pull request into %s holds the head commit %s", a.do.GetTrunk(), a.head())
	}
	return found, nil
}

// headState reports the head commit, its tree and whether it is up to date
// with the trunk, for the pull request that holds it.
func (a *action) headState(ctx context.Context) (proto.Message, error) {
	p, err := a.pullOfHead(ctx)
	if err != nil {
		return nil, err
	}
	tree, err := treeOf(a.do.GetHeadCommit().GetText())
	if err != nil {
		return nil, err
	}
	var cmp struct {
		BehindBy int `json:"behind_by"`
	}
	if err := a.api.call(ctx, http.MethodGet, "compare/"+escapeRef(a.do.GetTrunk())+"..."+a.head(), nil, &cmp); err != nil {
		return nil, err
	}
	return &factsv1alpha1.HeadState{Change: strconv.Itoa(p.Number), Value: &factsv1alpha1.HeadState_State{
		Commit: a.head(), Tree: tree, UpToDate: cmp.BehindBy == 0,
	}}, nil
}

// treeOf returns the tree that a commit's text names.
func treeOf(text string) (string, error) {
	first, _, _ := strings.Cut(text, "\n")
	tree, ok := strings.CutPrefix(first, "tree ")
	if !ok || tree == "" {
		return "", errors.New("the head commit's text does not start with its tree")
	}
	return tree, nil
}

// merge squashes the pull request of the head commit into the trunk with the
// merge message, passing the head commit, so that GitHub refuses the merge
// when the head moved (decision 0009).
func (a *action) merge(ctx context.Context) (proto.Message, error) {
	message := strings.TrimSpace(a.do.GetMergeMessage())
	if message == "" {
		return nil, errors.New("the merge names no merge message")
	}
	p, err := a.pullOfHead(ctx)
	if err != nil {
		return nil, err
	}
	if p.State != "open" {
		return a.mergedAlready(ctx, p, message)
	}
	title, rest, _ := strings.Cut(message, "\n")
	body := map[string]string{
		"sha": a.head(), "merge_method": "squash",
		"commit_title": title, "commit_message": strings.TrimLeft(rest, "\n"),
	}
	var merged struct {
		SHA    string `json:"sha"`
		Merged bool   `json:"merged"`
	}
	if err := a.api.call(ctx, http.MethodPut, "pulls/"+strconv.Itoa(p.Number)+"/merge", body, &merged); err != nil {
		return nil, err
	}
	if !merged.Merged || merged.SHA == "" {
		return nil, fmt.Errorf("GitHub did not report the merge of the pull request #%d", p.Number)
	}
	a.logf("merged the pull request #%d as %s", p.Number, merged.SHA)
	if err := a.publishDecision(ctx, merged.SHA); err != nil {
		return nil, err
	}
	if err := a.keepStart(ctx); err != nil {
		return nil, err
	}
	return &eventsv1alpha1.MergePerformed{Commit: merged.SHA, Trailers: trailers(message)}, nil
}

// publishDecision publishes the decision that allowed the merge as the note
// of the merge commit in refs/notes/pumi on the forge, byte for byte
// (decision 0526, approved-merge AMG-006). A merge that names no decision
// publishes none. A merge done again publishes it again, so that a merge
// whose note was not pushed gets it.
func (a *action) publishDecision(ctx context.Context, commit string) error {
	if a.do.GetDecision() == "" {
		return nil
	}
	if !objectName.MatchString(commit) {
		return fmt.Errorf("the merge commit %q is not the name of a commit", commit)
	}
	if err := a.git.fetchTrunk(ctx, a.do.GetTrunk()); err != nil {
		return err
	}
	if err := a.git.publishNote(ctx, commit, a.do.GetDecision()); err != nil {
		return fmt.Errorf("cannot publish the decision as the note of the merge commit %s: %w", commit, err)
	}
	a.logf("published the decision as the note of %s in refs/notes/pumi", commit)
	return nil
}

// keepStart creates refs/pumi/start on the forge at the action's start when
// the forge has none, and never moves it (decisions 0540 and 0553). An action
// that gives no start changes nothing. The start is a commit of the trunk, so
// when the forge has no start the trunk is fetched before the push, for the
// push to have its objects; a start that the forge has needs no fetch.
func (a *action) keepStart(ctx context.Context) error {
	start := a.do.GetStart()
	if start == "" {
		return nil
	}
	fetch := func(ctx context.Context) error { return a.git.fetchTrunk(ctx, a.do.GetTrunk()) }
	if err := a.git.keepStart(ctx, start, fetch); err != nil {
		return fmt.Errorf("cannot create %s on the forge at %s: %w", startRef, start, err)
	}
	a.logf("the forge has %s", startRef)
	return nil
}

// mergedAlready answers a merge that is asked again: the pull request is
// closed, and when it is merged the merge is reported once more, with the
// trailers of the message, so that doing the action again does it once.
func (a *action) mergedAlready(ctx context.Context, listed *pull, message string) (proto.Message, error) {
	var p pull
	if err := a.api.call(ctx, http.MethodGet, "pulls/"+strconv.Itoa(listed.Number), nil, &p); err != nil {
		return nil, err
	}
	if !p.Merged || p.Merge == "" {
		return nil, fmt.Errorf("the pull request #%d of the head commit %s is closed and not merged", p.Number, a.head())
	}
	a.logf("the pull request #%d was merged already as %s", p.Number, p.Merge)
	if err := a.publishDecision(ctx, p.Merge); err != nil {
		return nil, err
	}
	if err := a.keepStart(ctx); err != nil {
		return nil, err
	}
	return &eventsv1alpha1.MergePerformed{Commit: p.Merge, Trailers: trailers(message)}, nil
}

// trailers returns the trailers of the message's last paragraph, in order,
// when every line of it is one.
func trailers(message string) []*eventsv1alpha1.MergePerformed_Trailer {
	paragraphs := strings.Split(strings.TrimSpace(message), "\n\n")
	if len(paragraphs) < 2 {
		return nil
	}
	var out []*eventsv1alpha1.MergePerformed_Trailer
	for _, line := range strings.Split(paragraphs[len(paragraphs)-1], "\n") {
		key, value, ok := strings.Cut(line, ": ")
		if !ok || key == "" || strings.ContainsAny(key, " \t") {
			return nil
		}
		out = append(out, &eventsv1alpha1.MergePerformed_Trailer{Key: key, Value: strings.TrimSpace(value)})
	}
	return out
}

// mergeStatus reports whether the pull request of the head commit is merged,
// for a merge in doubt (decision 0202), and publishes the decision of a merge
// that happened (decision 0533).
func (a *action) mergeStatus(ctx context.Context) (proto.Message, error) {
	found, err := a.pullOfHead(ctx)
	if err != nil {
		return nil, err
	}
	var p pull
	if err := a.api.call(ctx, http.MethodGet, "pulls/"+strconv.Itoa(found.Number), nil, &p); err != nil {
		return nil, err
	}
	if !p.Merged {
		return &forgev1alpha1.MergeStatus{}, nil
	}
	// A merge in doubt may have stopped after GitHub merged and before its
	// note was pushed, and the kernel does not merge it again, so the status
	// publishes the decision of the merge's document (decision 0533).
	if err := a.publishDecision(ctx, p.Merge); err != nil {
		return nil, err
	}
	return &forgev1alpha1.MergeStatus{Merged: true, Commit: p.Merge}, nil
}

// update fetches the trunk of the forge into the workspace's repository, with
// its history and every object of its trees, not as a shallow fetch, so that
// the runner finds the plan's base commit among its ancestors, and reports the
// trunk's head commit and its tree. It changes nothing on the forge
// (trunk-update UPD-002, decisions 0535 and 0538).
func (a *action) update(ctx context.Context) (proto.Message, error) {
	if err := a.git.fetchTrunk(ctx, a.do.GetTrunk()); err != nil {
		return nil, err
	}
	commit, tree, err := a.git.fetchedTrunk(ctx)
	if err != nil {
		return nil, err
	}
	a.logf("fetched the trunk %s at %s", a.do.GetTrunk(), commit)
	return &forgev1alpha1.Update{TrunkCommit: commit, TrunkTree: tree}, nil
}
