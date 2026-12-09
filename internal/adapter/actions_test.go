// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: The Pumi Authors

package adapter

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"

	eventsv1alpha1 "getpumi.dev/pumi/api/gen/pumi/events/v1alpha1"
	forgev1alpha1 "getpumi.dev/pumi/api/gen/pumi/forge/v1alpha1"
	harnessv1alpha1 "getpumi.dev/pumi/api/gen/pumi/harness/v1alpha1"
)

// githubStub serves each "METHOD path" with the handler's JSON.
func githubStub(t *testing.T, routes map[string]func(r *http.Request) any) *action {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h, ok := routes[r.Method+" "+strings.TrimPrefix(r.URL.Path, "/repos/o/r/")]
		if !ok {
			http.Error(w, `{"message":"no route"}`, http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(h(r))
	}))
	t.Cleanup(srv.Close)
	return &action{
		do:  &harnessv1alpha1.ForgeAction{Trunk: "main", HeadCommit: &harnessv1alpha1.Commit{Name: "abc"}, MergeMessage: "T\n\nBody\n\nSigned-off-by: A <a@example.com>"},
		api: newClient(srv.URL, "o/r", "token"), log: io.Discard,
	}
}

// resultsOf returns the check results that the action reports, by name.
func resultsOf(t *testing.T, a *action) map[string]eventsv1alpha1.CheckIngested_Result {
	t.Helper()
	out, err := a.checkResults(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	results, ok := out.(*forgev1alpha1.CheckResults)
	if !ok {
		t.Fatalf("the output is a %T, want CheckResults", out)
	}
	got := map[string]eventsv1alpha1.CheckIngested_Result{}
	for _, r := range results.GetResults() {
		if _, twice := got[r.GetCheck()]; twice {
			t.Errorf("%s is reported twice", r.GetCheck())
		}
		got[r.GetCheck()] = r.GetResult()
	}
	return got
}

// TestTheWorstOfTwoChecksOfOneNameCounts: two check runs, or a check run and
// a commit status, of one name give one result, the worst of them.
func TestTheWorstOfTwoChecksOfOneNameCounts(t *testing.T) {
	a := githubStub(t, map[string]func(*http.Request) any{
		"GET commits/abc/check-runs": func(*http.Request) any {
			return map[string]any{"total_count": 3, "check_runs": []map[string]any{
				{"name": "build", "status": "completed", "conclusion": "success"},
				{"name": "build", "status": "completed", "conclusion": "failure"},
				{"name": "ci/x", "status": "completed", "conclusion": "success"},
			}}
		},
		"GET commits/abc/status": func(*http.Request) any {
			return map[string]any{"total_count": 1, "statuses": []map[string]any{{"context": "ci/x", "state": "failure"}}}
		},
	})
	got := resultsOf(t, a)
	if got["build"] != failed || got["ci/x"] != failed {
		t.Errorf("results = %v, want build and ci/x failed", got)
	}
}

// TestEveryPageOfCheckRunsIsRead: the check runs of every page count, not
// only those of the first.
func TestEveryPageOfCheckRunsIsRead(t *testing.T) {
	a := githubStub(t, map[string]func(*http.Request) any{
		"GET commits/abc/check-runs": func(r *http.Request) any {
			page, _ := strconv.Atoi(r.URL.Query().Get("page"))
			var runs []map[string]any
			for i := (page - 1) * pageSize; i < min(page*pageSize, 150); i++ {
				c := "success"
				if i == 120 {
					c = "failure"
				}
				runs = append(runs, map[string]any{"name": fmt.Sprint("job", i), "status": "completed", "conclusion": c})
			}
			return map[string]any{"total_count": 150, "check_runs": runs}
		},
		"GET commits/abc/status": func(*http.Request) any { return map[string]any{"total_count": 0, "statuses": []any{}} },
	})
	got := resultsOf(t, a)
	if len(got) != 150 || got["job120"] != failed {
		t.Errorf("got %d results with job120 %v, want 150 with job120 failed", len(got), got["job120"])
	}
}

// TestAMergedPullRequestOutranksAClosedOneOfTheSameHead: with no open pull
// request, the merged one of the head commit is its pull request, not a closed
// one of an earlier attempt.
func TestAMergedPullRequestOutranksAClosedOneOfTheSameHead(t *testing.T) {
	a := githubStub(t, map[string]func(*http.Request) any{
		"GET commits/abc/pulls": func(*http.Request) any {
			at := "2026-01-01T00:00:00Z"
			return []map[string]any{
				{"number": 1, "state": "closed", "base": map[string]any{"ref": "main"}},
				{"number": 2, "state": "closed", "merged_at": at, "base": map[string]any{"ref": "main"}},
			}
		},
	})
	p, err := a.pullOfHead(t.Context())
	if err != nil || p.Number != 2 {
		t.Errorf("pullOfHead = %v, %v; want the merged #2", p, err)
	}
}

// TestAMergeAskedAgainReportsTheEarlierMerge: a merge of a head commit whose
// pull request is merged already reports that merge and does not merge again.
func TestAMergeAskedAgainReportsTheEarlierMerge(t *testing.T) {
	merges := 0
	a := githubStub(t, map[string]func(*http.Request) any{
		"GET commits/abc/pulls": func(*http.Request) any {
			return []map[string]any{{"number": 7, "state": "closed", "merged_at": "2026-01-01T00:00:00Z", "base": map[string]any{"ref": "main"}}}
		},
		"GET pulls/7": func(*http.Request) any { return map[string]any{"number": 7, "merged": true, "merge_commit_sha": "def"} },
		"PUT pulls/7/merge": func(*http.Request) any {
			merges++
			return map[string]any{}
		},
	})
	out, err := a.merge(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	m, ok := out.(*eventsv1alpha1.MergePerformed)
	if !ok {
		t.Fatalf("the output is a %T, want MergePerformed", out)
	}
	if m.GetCommit() != "def" || len(m.GetTrailers()) != 1 || merges != 0 {
		t.Errorf("merge = %v after %d merge calls, want the commit def with the trailer and no call", m, merges)
	}
}

// TestGitGetsNoTraceVariables: git gets none of the variables that make it
// write its requests, whose header carries the token, to its standard error,
// and reads no configuration of the user's or of the system's.
func TestGitGetsNoTraceVariables(t *testing.T) {
	g := newGit(t.TempDir(), "u", "secret", []string{"A=1", "GIT_TRACE=1", "GIT_TRACE_CURL=1", "GIT_CURL_VERBOSE=1", "GIT_TRACE_REDACT=0"})
	if want := []string{"A=1", "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1"}; !slices.Equal(g.env, want) {
		t.Errorf("git's environment = %q, want %q", g.env, want)
	}
}

// TestAnErrorKeepsGitHubsDetails: a refused request reports each entry of
// GitHub's errors list, not only its top-level message, so that a person sees
// why it was refused, such as a pull request body that is too long.
func TestAnErrorKeepsGitHubsDetails(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = io.WriteString(w, `{"message":"Validation Failed","errors":[`+
			`{"resource":"PullRequest","code":"custom","field":"body","message":"body is too long (maximum is 65536 characters)"},`+
			`{"resource":"PullRequest","code":"missing_field","field":"title"},`+
			`"a plain string"],"documentation_url":"https://docs.github.com/rest"}`)
	}))
	t.Cleanup(srv.Close)
	err := newClient(srv.URL, "o/r", "token").call(t.Context(), http.MethodPost, "pulls", map[string]string{}, nil)
	if err == nil {
		t.Fatal("the call succeeded, want an error")
	}
	for _, want := range []string{
		"answered 422: Validation Failed",
		"body is too long (maximum is 65536 characters)",
		"PullRequest title missing_field",
		"a plain string",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error %q does not hold %q", err, want)
		}
	}
}

// TestAnErrorKeepsItsMessageWhateverItsDetails: an errors value that is not
// a list, a null entry or a body that is not JSON never loses or blurs the
// message that the error already had.
func TestAnErrorKeepsItsMessageWhateverItsDetails(t *testing.T) {
	for name, tc := range map[string]struct{ body, want string }{
		"errors is a string":  {`{"message":"Validation Failed","errors":"too long"}`, "answered 422: Validation Failed"},
		"errors is an object": {`{"message":"Validation Failed","errors":{"a":1}}`, "answered 422: Validation Failed"},
		"a null entry":        {`{"message":"Validation Failed","errors":[null]}`, "answered 422: Validation Failed"},
		"not JSON":            {`<html>proxy</html>`, "answered 422: Unprocessable Entity"},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusUnprocessableEntity)
				_, _ = io.WriteString(w, tc.body)
			}))
			t.Cleanup(srv.Close)
			err := newClient(srv.URL, "o/r", "token").call(t.Context(), http.MethodPost, "pulls", map[string]string{}, nil)
			if err == nil || !strings.HasSuffix(err.Error(), tc.want) {
				t.Errorf("the error is %v, want one that ends with %q", err, tc.want)
			}
		})
	}
}

// gitIn runs the git command cmd, whose arguments are constant (gosec G204),
// in dir with env added, for a test, and returns its output.
func gitIn(t *testing.T, cmd *exec.Cmd, dir string, env ...string) string {
	t.Helper()
	cmd.Dir = dir
	cmd.Env = append(append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=A", "GIT_AUTHOR_EMAIL=a@example.com", "GIT_COMMITTER_NAME=A", "GIT_COMMITTER_EMAIL=a@example.com"), env...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %v: %s", cmd.Args, err, out)
	}
	return string(out)
}

// TestAMergeAskedAgainPublishesTheDecisionOnce: a merge asked again, of a pull
// request that an earlier attempt merged, publishes the decision as the note
// of the merge commit, byte for byte, when the forge lacks it, and leaves the
// forge's notes as they are when it has it.
func TestAMergeAskedAgainPublishesTheDecisionOnce(t *testing.T) {
	ctx := t.Context()
	remote, work, workspace := t.TempDir(), t.TempDir(), t.TempDir()
	gitIn(t, exec.CommandContext(ctx, "git", "init", "--quiet", "--bare", "--initial-branch=main"), remote)
	gitIn(t, exec.CommandContext(ctx, "git", "init", "--quiet"), work)
	gitIn(t, exec.CommandContext(ctx, "git", "commit", "--quiet", "--allow-empty", "-m", "merged"), work)
	merge := strings.TrimSpace(gitIn(t, exec.CommandContext(ctx, "git", "rev-parse", "HEAD"), work))
	gitIn(t, exec.CommandContext(ctx, "git", "push", "--quiet", "forge", "HEAD:refs/heads/main"), work,
		"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=remote.forge.url", "GIT_CONFIG_VALUE_0="+remote)
	gitIn(t, exec.CommandContext(ctx, "git", "init", "--quiet"), workspace)

	a := githubStub(t, map[string]func(*http.Request) any{
		"GET commits/abc/pulls": func(*http.Request) any {
			return []map[string]any{{"number": 7, "state": "closed", "merged_at": "2026-01-01T00:00:00Z", "base": map[string]any{"ref": "main"}}}
		},
		"GET pulls/7": func(*http.Request) any { return map[string]any{"number": 7, "merged": true, "merge_commit_sha": merge} },
	})
	a.do.Decision = `{"id":"d1"}`
	a.git = newGit(workspace, remote, "token", os.Environ())
	for round := 1; round <= 2; round++ {
		if _, err := a.merge(ctx); err != nil {
			t.Fatalf("merge, round %d: %v", round, err)
		}
	}
	if note := gitIn(t, exec.CommandContext(ctx, "git", "notes", "--ref=refs/notes/pumi", "show", "main"), remote); note != a.do.GetDecision() {
		t.Errorf("the note of the merge commit is %q, want %q", note, a.do.GetDecision())
	}
	if commits := strings.TrimSpace(gitIn(t, exec.CommandContext(ctx, "git", "rev-list", "--count", "refs/notes/pumi"), remote)); commits != "1" {
		t.Errorf("refs/notes/pumi has %s commits after the merge was asked twice, want 1", commits)
	}
}

// TestAMergeAskedAgainCreatesTheStart: a merge asked again, of a pull request
// that an earlier attempt merged, creates refs/pumi/start on the forge at the
// action's start when the forge has none.
func TestAMergeAskedAgainCreatesTheStart(t *testing.T) {
	ctx := t.Context()
	remote, work, workspace := t.TempDir(), t.TempDir(), t.TempDir()
	gitIn(t, exec.CommandContext(ctx, "git", "init", "--quiet", "--bare", "--initial-branch=main"), remote)
	gitIn(t, exec.CommandContext(ctx, "git", "init", "--quiet"), work)
	gitIn(t, exec.CommandContext(ctx, "git", "commit", "--quiet", "--allow-empty", "-m", "merged"), work)
	merge := strings.TrimSpace(gitIn(t, exec.CommandContext(ctx, "git", "rev-parse", "HEAD"), work))
	gitIn(t, exec.CommandContext(ctx, "git", "push", "--quiet", "forge", "HEAD:refs/heads/main"), work,
		"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=remote.forge.url", "GIT_CONFIG_VALUE_0="+remote)
	gitIn(t, exec.CommandContext(ctx, "git", "init", "--quiet"), workspace)

	a := githubStub(t, map[string]func(*http.Request) any{
		"GET commits/abc/pulls": func(*http.Request) any {
			return []map[string]any{{"number": 7, "state": "closed", "merged_at": "2026-01-01T00:00:00Z", "base": map[string]any{"ref": "main"}}}
		},
		"GET pulls/7": func(*http.Request) any { return map[string]any{"number": 7, "merged": true, "merge_commit_sha": merge} },
	})
	a.do.Start = merge
	a.git = newGit(workspace, remote, "token", os.Environ())
	if _, err := a.merge(ctx); err != nil {
		t.Fatalf("merge: %v", err)
	}
	if got := startOn(t, remote); got != merge {
		t.Errorf("refs/pumi/start on the forge names %q, want %s", got, merge)
	}
}
