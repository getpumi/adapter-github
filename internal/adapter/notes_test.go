// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: The Pumi Authors

package adapter

import (
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"

	forgev1alpha1 "getpumi.dev/pumi/api/gen/pumi/forge/v1alpha1"
)

// forgeWith returns a merge action, asked again of a merged pull request whose
// merge commit is merge, or the head of the forge's main when merge is empty,
// against a bare repository as the forge, and the forge's directory.
func forgeWith(t *testing.T, merge string) (*action, string) {
	t.Helper()
	ctx := t.Context()
	remote, work, workspace := t.TempDir(), t.TempDir(), t.TempDir()
	gitIn(t, exec.CommandContext(ctx, "git", "init", "--quiet", "--bare", "--initial-branch=main"), remote)
	gitIn(t, exec.CommandContext(ctx, "git", "init", "--quiet"), work)
	gitIn(t, exec.CommandContext(ctx, "git", "commit", "--quiet", "--allow-empty", "-m", "one"), work)
	gitIn(t, exec.CommandContext(ctx, "git", "commit", "--quiet", "--allow-empty", "-m", "two"), work)
	gitIn(t, exec.CommandContext(ctx, "git", "push", "--quiet", "forge", "HEAD:refs/heads/main"), work,
		"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=remote.forge.url", "GIT_CONFIG_VALUE_0="+remote)
	gitIn(t, exec.CommandContext(ctx, "git", "init", "--quiet"), workspace)
	if merge == "" {
		merge = strings.TrimSpace(gitIn(t, exec.CommandContext(ctx, "git", "rev-parse", "HEAD"), work))
	}
	a := githubStub(t, map[string]func(*http.Request) any{
		"GET commits/abc/pulls": func(*http.Request) any {
			return []map[string]any{{"number": 7, "state": "closed", "merged_at": "2026-01-01T00:00:00Z", "base": map[string]any{"ref": "main"}}}
		},
		"GET pulls/7": func(*http.Request) any { return map[string]any{"number": 7, "merged": true, "merge_commit_sha": merge} },
	})
	a.do.Decision = `{"id":"d1"}`
	a.git = newGit(workspace, remote, "token", os.Environ())
	return a, remote
}

// TestAMergeKeepsTheNotesOfOtherCommits: the note of the merge is added on top
// of the forge's notes, so the note of an earlier merge stays.
func TestAMergeKeepsTheNotesOfOtherCommits(t *testing.T) {
	ctx := t.Context()
	a, remote := forgeWith(t, "")
	gitIn(t, exec.CommandContext(ctx, "git", "notes", "--ref=refs/notes/pumi", "add", "-m", "earlier", "main~1"), remote)
	if _, err := a.merge(ctx); err != nil {
		t.Fatalf("merge: %v", err)
	}
	if got := gitIn(t, exec.CommandContext(ctx, "git", "notes", "--ref=refs/notes/pumi", "show", "main~1"), remote); got != "earlier\n" {
		t.Errorf("the earlier merge's note is %q, want it kept", got)
	}
	if got := gitIn(t, exec.CommandContext(ctx, "git", "notes", "--ref=refs/notes/pumi", "show", "main"), remote); got != a.do.GetDecision() {
		t.Errorf("the note of the merge commit is %q, want %q", got, a.do.GetDecision())
	}
}

// TestAMergeDoesNotReplaceAnotherNoteOfItsCommit: a published decision is not
// replaced; a different note of the merge commit fails the merge with an error
// that names the commit, and the forge's note stays.
func TestAMergeDoesNotReplaceAnotherNoteOfItsCommit(t *testing.T) {
	ctx := t.Context()
	a, remote := forgeWith(t, "")
	gitIn(t, exec.CommandContext(ctx, "git", "notes", "--ref=refs/notes/pumi", "add", "-m", "other", "main"), remote)
	merge := strings.TrimSpace(gitIn(t, exec.CommandContext(ctx, "git", "rev-parse", "main"), remote))
	if _, err := a.merge(ctx); err == nil || !strings.Contains(err.Error(), "another note of "+merge) {
		t.Errorf("merge = %v, want an error that the forge has another note of %s", err, merge)
	}
	if got := gitIn(t, exec.CommandContext(ctx, "git", "notes", "--ref=refs/notes/pumi", "show", "main"), remote); got != "other\n" {
		t.Errorf("the forge's note is %q after the merge, want it kept", got)
	}
}

// TestAPushOfTheNoteRefusedOnceIsTriedAgain: when the forge refuses the push
// of the notes, as when another merge's note reached it first, the adapter
// fetches the notes again and pushes once more.
func TestAPushOfTheNoteRefusedOnceIsTriedAgain(t *testing.T) {
	ctx := t.Context()
	a, remote := forgeWith(t, "")
	root, err := os.OpenRoot(remote)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	// The hook refuses the first push it gets and lets the next ones in.
	hook, err := root.OpenFile("hooks/pre-receive", os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o700)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := hook.WriteString("#!/bin/sh\nif [ -e refused ]; then exit 0; fi\ntouch refused\nexit 1\n"); err != nil {
		t.Fatal(err)
	}
	if err := hook.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := a.merge(ctx); err != nil {
		t.Fatalf("merge: %v", err)
	}
	if got := gitIn(t, exec.CommandContext(ctx, "git", "notes", "--ref=refs/notes/pumi", "show", "main"), remote); got != a.do.GetDecision() {
		t.Errorf("the note of the merge commit is %q, want %q", got, a.do.GetDecision())
	}
}

// TestAMergeCommitNotOnTheForgeFailsWithItsName: a merge commit that the
// trunk's fetch does not bring fails the merge with an error that names it.
func TestAMergeCommitNotOnTheForgeFailsWithItsName(t *testing.T) {
	a, _ := forgeWith(t, strings.Repeat("a", 40))
	if _, err := a.merge(t.Context()); err == nil || !strings.Contains(err.Error(), "the merge commit "+strings.Repeat("a", 40)) {
		t.Errorf("merge = %v, want an error that names the merge commit", err)
	}
}

// TestAMergeCommitThatIsNoObjectNameIsRefused: a merge commit that GitHub
// reports is used in git's input only when it is an object name, so a newline
// in it cannot add another ref update.
func TestAMergeCommitThatIsNoObjectNameIsRefused(t *testing.T) {
	a, _ := forgeWith(t, strings.Repeat("a", 40)+"\ndelete refs/heads/x")
	if _, err := a.merge(t.Context()); err == nil || !strings.Contains(err.Error(), "not the name of a commit") {
		t.Errorf("merge = %v, want an error that it is not the name of a commit", err)
	}
}

// TestAMergeWhoseNoteCannotBePublishedFails: a merge that GitHub did, whose
// decision the adapter cannot publish, fails, so that the merge is asked again
// and its note is published then.
func TestAMergeWhoseNoteCannotBePublishedFails(t *testing.T) {
	a := githubStub(t, map[string]func(*http.Request) any{
		"GET commits/abc/pulls": func(*http.Request) any {
			return []map[string]any{{"number": 7, "state": "open", "base": map[string]any{"ref": "main"}}}
		},
		"PUT pulls/7/merge": func(*http.Request) any {
			return map[string]any{"merged": true, "sha": strings.Repeat("b", 40)}
		},
	})
	a.do.Decision = `{"id":"d1"}`
	a.git = newGit(t.TempDir(), t.TempDir()+"/no-forge", "token", os.Environ())
	if _, err := a.merge(t.Context()); err == nil {
		t.Error("merge succeeded with no forge to publish the note to, want an error")
	}
}

// TestTheMergeStatusOfAMergeThatHappenedPublishesItsDecision: the merge status
// of a merge in doubt that happened publishes the decision that the merge's
// document carries as the note of the merge commit, which the merge may have
// stopped before it pushed (decision 0533).
func TestTheMergeStatusOfAMergeThatHappenedPublishesItsDecision(t *testing.T) {
	ctx := t.Context()
	a, remote := forgeWith(t, "")
	out, err := a.mergeStatus(ctx)
	if err != nil {
		t.Fatalf("mergeStatus: %v", err)
	}
	if status, ok := out.(*forgev1alpha1.MergeStatus); !ok || !status.GetMerged() {
		t.Fatalf("mergeStatus = %v, want merged", out)
	}
	if got := gitIn(t, exec.CommandContext(ctx, "git", "notes", "--ref=refs/notes/pumi", "list"), remote); got == "" {
		t.Error("the forge has no note after the merge status of a merge that happened, want the decision")
	}
}
