// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: The Pumi Authors

package adapter

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	eventsv1alpha1 "getpumi.dev/pumi/api/gen/pumi/events/v1alpha1"
	forgev1alpha1 "getpumi.dev/pumi/api/gen/pumi/forge/v1alpha1"
	"google.golang.org/protobuf/proto"
)

// pageSize is the most items that GitHub gives in one page.
const pageSize = 100

const (
	passed  = eventsv1alpha1.CheckIngested_RESULT_PASSED
	failed  = eventsv1alpha1.CheckIngested_RESULT_FAILED
	pending = eventsv1alpha1.CheckIngested_RESULT_PENDING
)

// checkResults reports every check run and every commit status of the head
// commit, each once, by its name: a check run by its name and a commit status
// by its context. Two checks of one name, such as the same job name in two
// workflows, are one result, and the worst of them counts: failed before
// pending before passed.
func (a *action) checkResults(ctx context.Context) (proto.Message, error) {
	out := &forgev1alpha1.CheckResults{HeadCommit: a.head()}
	at := map[string]*eventsv1alpha1.CheckIngested{}
	add := func(check string, result eventsv1alpha1.CheckIngested_Result) {
		if have, ok := at[check]; ok {
			if worse(result, have.GetResult()) {
				have.Result = result
			}
			return
		}
		at[check] = &eventsv1alpha1.CheckIngested{Check: check, Commit: a.head(), Result: result}
		out.Results = append(out.Results, at[check])
	}
	runs, err := a.checkRuns(ctx)
	if err != nil {
		return nil, err
	}
	for _, r := range runs {
		add(r.Name, runResult(r.Status, r.Conclusion))
	}
	statuses, err := a.statuses(ctx)
	if err != nil {
		return nil, err
	}
	for _, s := range statuses {
		add(s.Context, statusResult(s.State))
	}
	a.logf("read %d check results of %s", len(out.GetResults()), a.head())
	return out, nil
}

// worse reports whether result a is worse than b: failed, then pending, then
// passed.
func worse(a, b eventsv1alpha1.CheckIngested_Result) bool {
	rank := map[eventsv1alpha1.CheckIngested_Result]int{passed: 0, pending: 1, failed: 2}
	return rank[a] > rank[b]
}

// checkRun is a check run as the REST API gives it.
type checkRun struct {
	Name       string `json:"name"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
}

// runsPage is a page of check runs as the REST API gives it.
type runsPage struct {
	Total int        `json:"total_count"`
	Runs  []checkRun `json:"check_runs"`
}

func (p runsPage) list() ([]checkRun, int) { return p.Runs, p.Total }

// checkRuns returns the latest check run of each name for the head commit.
func (a *action) checkRuns(ctx context.Context) ([]checkRun, error) {
	return allPages[checkRun, runsPage](ctx, a.api, "commits/"+a.head()+"/check-runs?filter=latest")
}

// commitStatus is a commit status as the REST API gives it.
type commitStatus struct {
	Context string `json:"context"`
	State   string `json:"state"`
}

// statusPage is a page of the combined status as the REST API gives it.
type statusPage struct {
	Total    int            `json:"total_count"`
	Statuses []commitStatus `json:"statuses"`
}

func (p statusPage) list() ([]commitStatus, int) { return p.Statuses, p.Total }

// statuses returns the latest commit status of each context for the head
// commit.
func (a *action) statuses(ctx context.Context) ([]commitStatus, error) {
	return allPages[commitStatus, statusPage](ctx, a.api, "commits/"+a.head()+"/status?")
}

// allPages reads every page of the list at path, whose query it adds to,
// until a page is short or the total is reached.
func allPages[T any, P interface{ list() ([]T, int) }](ctx context.Context, c *client, path string) ([]T, error) {
	sep := "&"
	if strings.HasSuffix(path, "?") {
		sep = ""
	}
	var all []T
	for page := 1; ; page++ {
		var p P
		if err := c.call(ctx, http.MethodGet, path+sep+"per_page="+strconv.Itoa(pageSize)+"&page="+strconv.Itoa(page), nil, &p); err != nil {
			return nil, err
		}
		items, total := p.list()
		all = append(all, items...)
		if len(items) < pageSize || len(all) >= total {
			return all, nil
		}
	}
}

// runResult is the result of a check run: pending until it is completed,
// then passed when its conclusion is success, neutral or skipped, and failed
// for any other conclusion, such as failure, cancelled or timed_out.
func runResult(status, conclusion string) eventsv1alpha1.CheckIngested_Result {
	if status != "completed" {
		return pending
	}
	switch conclusion {
	case "success", "neutral", "skipped":
		return passed
	}
	return failed
}

// statusResult is the result of a commit status: passed for success, pending
// for pending, and failed for failure and error.
func statusResult(state string) eventsv1alpha1.CheckIngested_Result {
	switch state {
	case "success":
		return passed
	case "pending":
		return pending
	}
	return failed
}
