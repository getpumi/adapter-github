// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: The Pumi Authors

package adapter

import (
	"bytes"
	"os"
	"slices"
	"strings"
	"testing"

	eventsv1alpha1 "getpumi.dev/pumi/api/gen/pumi/events/v1alpha1"
	harnessv1alpha1 "getpumi.dev/pumi/api/gen/pumi/harness/v1alpha1"
	"google.golang.org/protobuf/encoding/protojson"
)

func TestTheForgesURLs(t *testing.T) {
	for _, c := range []struct{ forge, api, remote string }{
		{"", "https://api.github.com", "https://github.com/o/r.git"},
		{"https://github.example.com", "https://github.example.com/api/v3", "https://github.example.com/o/r.git"},
		{"https://github.example.com/", "https://github.example.com/api/v3", "https://github.example.com/o/r.git"},
	} {
		if got := apiURL(c.forge); got != c.api {
			t.Errorf("apiURL(%q) = %q, want %q", c.forge, got, c.api)
		}
		if got := remoteURL(c.forge, "o/r"); got != c.remote {
			t.Errorf("remoteURL(%q) = %q, want %q", c.forge, got, c.remote)
		}
	}
}

func TestACheckRunsResult(t *testing.T) {
	for _, c := range []struct {
		status, conclusion string
		want               eventsv1alpha1.CheckIngested_Result
	}{
		{"queued", "", pending},
		{"in_progress", "", pending},
		{"waiting", "", pending},
		{"completed", "success", passed},
		{"completed", "neutral", passed},
		{"completed", "skipped", passed},
		{"completed", "failure", failed},
		{"completed", "cancelled", failed},
		{"completed", "timed_out", failed},
		{"completed", "action_required", failed},
		{"completed", "stale", failed},
	} {
		if got := runResult(c.status, c.conclusion); got != c.want {
			t.Errorf("runResult(%q, %q) = %v, want %v", c.status, c.conclusion, got, c.want)
		}
	}
}

func TestACommitStatusesResult(t *testing.T) {
	for state, want := range map[string]eventsv1alpha1.CheckIngested_Result{
		"success": passed, "pending": pending, "failure": failed, "error": failed,
	} {
		if got := statusResult(state); got != want {
			t.Errorf("statusResult(%q) = %v, want %v", state, got, want)
		}
	}
}

func TestTheTrailersOfAMergeMessage(t *testing.T) {
	type tr = [2]string
	for _, c := range []struct {
		message string
		want    []tr
	}{
		{"Title\n\nBody.\n\nSigned-off-by: A <a@example.com>\nPumi-Tree: abc", []tr{{"Signed-off-by", "A <a@example.com>"}, {"Pumi-Tree", "abc"}}},
		{"Title\n\nSigned-off-by: A <a@example.com>\n", []tr{{"Signed-off-by", "A <a@example.com>"}}},
		{"Title only", nil},
		{"Title\n\nA body: with a colon, and then words", nil},
		{"Title\n\nKey: value\nnot a trailer", nil},
	} {
		var got []tr
		for _, x := range trailers(c.message) {
			got = append(got, tr{x.GetKey(), x.GetValue()})
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("trailers(%q) = %v, want %v", c.message, got, c.want)
		}
	}
}

func TestTheTreeOfACommit(t *testing.T) {
	if got, err := treeOf("tree abc\nparent def\n\nMessage\n"); err != nil || got != "abc" {
		t.Errorf("treeOf = %q, %v; want abc", got, err)
	}
	if _, err := treeOf("parent def\n"); err == nil {
		t.Error("treeOf of a text with no tree line succeeded")
	}
}

func TestGitGetsNeitherTheTokensVariableNorOtherGitConfiguration(t *testing.T) {
	env := environWithout([]string{"A=1", "PUMI_T=secret", "PUMI_TX=2", "GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=k", "GIT_CONFIG_VALUE_0=v"}, "PUMI_T")
	g := newGit(t.TempDir(), "https://github.com/o/r.git", "secret", env)
	if want := []string{"A=1", "PUMI_TX=2", "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1"}; !slices.Equal(g.env, want) {
		t.Errorf("git's environment = %q, want %q", g.env, want)
	}
	if strings.Contains(g.header, "secret") {
		t.Errorf("the header %q holds the token in clear", g.header)
	}
}

// failedRun runs the adapter on the invocation and checks that it wrote a
// failed result, and returns its log.
func failedRun(t *testing.T, inv *harnessv1alpha1.Invocation, env map[string]string) string {
	t.Helper()
	line, err := protojson.Marshal(inv)
	if err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	cfg := Config{Getenv: func(k string) string { return env[k] }, Environ: func() []string { return nil }}
	if err := Run(t.Context(), cfg, bytes.NewReader(append(line, '\n')), &stdout, &stderr); err != nil {
		t.Fatalf("Run: %v", err)
	}
	var out harnessv1alpha1.Line
	if err := protojson.Unmarshal(bytes.TrimSpace(stdout.Bytes()), &out); err != nil {
		t.Fatalf("the result line %q does not parse: %v", stdout.String(), err)
	}
	if got := out.GetResult().GetStatus(); got != harnessv1alpha1.Result_STATUS_FAILED || out.GetResult().GetOutput() != "" {
		t.Errorf("the result is %v, want failed with no output", out.GetResult())
	}
	return stderr.String()
}

func TestAnInvocationTheAdapterCannotRunFails(t *testing.T) {
	forge := func(repo, tokenEnv string) *harnessv1alpha1.Forge {
		return &harnessv1alpha1.Forge{Repository: repo, TokenEnv: tokenEnv, Action: &harnessv1alpha1.ForgeAction{
			Kind: harnessv1alpha1.ForgeAction_KIND_MERGE_STATUS, Trunk: "main", HeadCommit: &harnessv1alpha1.Commit{Name: "abc"},
		}}
	}
	env := map[string]string{"T": "token"}
	for _, c := range []struct {
		name string
		inv  *harnessv1alpha1.Invocation
		want string
	}{
		{"no forge", &harnessv1alpha1.Invocation{Workspace: "/w"}, "names no forge"},
		{"no owner", &harnessv1alpha1.Invocation{Workspace: "/w", Forge: forge("repository", "T")}, "is not owner/name"},
		{"no variable", &harnessv1alpha1.Invocation{Workspace: "/w", Forge: forge("o/r", "")}, "names no variable"},
		{"empty token", &harnessv1alpha1.Invocation{Workspace: "/w", Forge: forge("o/r", "EMPTY")}, "EMPTY, which holds the token, is unset or empty"},
		{"no workspace", &harnessv1alpha1.Invocation{Forge: forge("o/r", "T")}, "names no workspace"},
		{"a head that is not an object name", &harnessv1alpha1.Invocation{Workspace: "/w", Forge: &harnessv1alpha1.Forge{
			Repository: "o/r", TokenEnv: "T", Action: &harnessv1alpha1.ForgeAction{
				Kind: harnessv1alpha1.ForgeAction_KIND_MERGE_STATUS, Trunk: "main", HeadCommit: &harnessv1alpha1.Commit{Name: "../pulls/1"},
			},
		}}, "is not the name of a commit"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if log := failedRun(t, c.inv, env); !strings.Contains(log, c.want) {
				t.Errorf("the log %q does not say %q", log, c.want)
			}
		})
	}
}
