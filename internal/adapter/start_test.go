// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: The Pumi Authors

package adapter

import (
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"

	harnessv1alpha1 "getpumi.dev/pumi/api/gen/pumi/harness/v1alpha1"
)

// startForge returns a bare repository as the forge, whose main has two
// commits, a workspace that fetched its trunk, and the two commits, oldest
// first.
func startForge(t *testing.T) (g *gitRepo, remote string, commits []string) {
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
	commits = strings.Fields(gitIn(t, exec.CommandContext(ctx, "git", "rev-list", "--reverse", "HEAD"), work))
	g = newGit(workspace, remote, "token", os.Environ())
	if err := g.fetchTrunk(ctx, "main"); err != nil {
		t.Fatal(err)
	}
	return g, remote, commits
}

// startOn returns the commit that refs/pumi/start names on the forge, or
// nothing when it has none.
func startOn(t *testing.T, remote string) string {
	t.Helper()
	out := gitIn(t, exec.CommandContext(t.Context(), "git", "for-each-ref", "--format=%(objectname)", "refs/pumi/start"), remote)
	return strings.TrimSpace(out)
}

// TestTheStartIsCreatedWhenTheForgeHasNone: with no refs/pumi/start on the
// forge, the adapter creates it at the start given (decision 0553).
func TestTheStartIsCreatedWhenTheForgeHasNone(t *testing.T) {
	g, remote, commits := startForge(t)
	if err := g.keepStart(t.Context(), commits[0], nil); err != nil {
		t.Fatalf("keepStart: %v", err)
	}
	if got := startOn(t, remote); got != commits[0] {
		t.Errorf("refs/pumi/start on the forge names %q, want %s", got, commits[0])
	}
}

// TestAStartOnTheForgeIsNeverMoved: refs/pumi/start that the forge has stays
// where it is, also when the start given descends from it.
func TestAStartOnTheForgeIsNeverMoved(t *testing.T) {
	g, remote, commits := startForge(t)
	set := exec.CommandContext(t.Context(), "git", "update-ref", "--stdin")
	set.Stdin = strings.NewReader("create refs/pumi/start " + commits[0] + "\n")
	gitIn(t, set, remote)
	if err := g.keepStart(t.Context(), commits[1], nil); err != nil {
		t.Fatalf("keepStart: %v", err)
	}
	if got := startOn(t, remote); got != commits[0] {
		t.Errorf("refs/pumi/start on the forge names %q, want it kept at %s", got, commits[0])
	}
}

// TestAStartThatIsNoObjectNameIsRefused: the start goes into a refspec, so
// anything but the name of an object is refused before git runs.
func TestAStartThatIsNoObjectNameIsRefused(t *testing.T) {
	g, remote, _ := startForge(t)
	if err := g.keepStart(t.Context(), "main:refs/heads/other", nil); err == nil {
		t.Error("keepStart of a refspec succeeded, want an error")
	}
	if got := startOn(t, remote); got != "" {
		t.Errorf("refs/pumi/start on the forge names %q, want none", got)
	}
}

// TestAStartOnTheForgeNeedsNoFetch: an action whose start the forge has
// already does not fetch the trunk, which it needs only to create the ref.
func TestAStartOnTheForgeNeedsNoFetch(t *testing.T) {
	_, remote, commits := startForge(t)
	set := exec.CommandContext(t.Context(), "git", "update-ref", "--stdin")
	set.Stdin = strings.NewReader("create refs/pumi/start " + commits[0] + "\n")
	gitIn(t, set, remote)
	workspace := t.TempDir()
	gitIn(t, exec.CommandContext(t.Context(), "git", "init", "--quiet"), workspace)
	a := &action{
		do:  &harnessv1alpha1.ForgeAction{Trunk: "main", Start: commits[1]},
		git: newGit(workspace, remote, "token", os.Environ()), log: io.Discard,
	}
	if err := a.keepStart(t.Context()); err != nil {
		t.Fatalf("keepStart: %v", err)
	}
	if got := gitIn(t, exec.CommandContext(t.Context(), "git", "for-each-ref", "refs/pumi/forge/"), workspace); got != "" {
		t.Errorf("the workspace has %q after the action, want no fetched trunk", got)
	}
	if got := startOn(t, remote); got != commits[0] {
		t.Errorf("refs/pumi/start on the forge names %q, want it kept at %s", got, commits[0])
	}
}
