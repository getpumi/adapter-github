// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: The Pumi Authors

package adapter

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// TestAWorkspaceWithNoTrunkCommitHasNoFetchedTrunk: fetchedTrunk fails when the
// trunk's ref is missing or names an object that is not a commit, so the update
// never reports a commit or tree it did not fetch.
func TestAWorkspaceWithNoTrunkCommitHasNoFetchedTrunk(t *testing.T) {
	ctx := t.Context()
	for name, setup := range map[string]func(t *testing.T, dir string){
		"no ref": func(*testing.T, string) {},
		"a ref to a tree": func(t *testing.T, dir string) {
			tree := strings.TrimSpace(gitIn(t, exec.CommandContext(ctx, "git", "mktree"), dir))
			// git update-ref reads the update on standard input, so that its
			// arguments stay constant.
			update := exec.CommandContext(ctx, "git", "update-ref", "--stdin")
			update.Stdin = strings.NewReader("update " + trunkRef + " " + tree + "\n")
			gitIn(t, update, dir)
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			gitIn(t, exec.CommandContext(ctx, "git", "init", "--quiet"), dir)
			setup(t, dir)
			commit, tree, err := newGit(dir, "unused", "token", os.Environ()).fetchedTrunk(ctx)
			if err == nil || !strings.Contains(err.Error(), "no fetched trunk") {
				t.Errorf("fetchedTrunk = %q, %q, %v, want the error that the workspace has no fetched trunk", commit, tree, err)
			}
		})
	}
}
