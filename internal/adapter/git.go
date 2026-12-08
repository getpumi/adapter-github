// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: The Pumi Authors

package adapter

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
)

// remoteName is the remote that the adapter's git commands name. Its URL and
// refspecs come from the environment, so that every git argument is a
// constant (gosec G204).
const remoteName = "pumi-forge"

// trunkRef is where a fetch of the trunk puts it in the workspace.
const trunkRef = "refs/pumi/forge/trunk"

// gitRepo runs git in the workspace's repository against the forge's remote.
type gitRepo struct {
	dir    string
	remote string
	header string
	env    []string
}

func newGit(dir, remote, token string, env []string) *gitRepo {
	basic := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + token))
	kept := make([]string, 0, len(env))
	for _, kv := range env {
		if !strings.HasPrefix(kv, "GIT_CONFIG_COUNT=") && !strings.HasPrefix(kv, "GIT_CONFIG_KEY_") && !strings.HasPrefix(kv, "GIT_CONFIG_VALUE_") {
			kept = append(kept, kv)
		}
	}
	return &gitRepo{dir: dir, remote: remote, header: "Authorization: Basic " + basic, env: kept}
}

// run runs cmd, a git command with constant arguments, in the repository,
// with the configuration config on top of the repository's and stdin, and
// returns its standard output.
func (g *gitRepo) run(cmd *exec.Cmd, config [][2]string, stdin []byte) (string, error) {
	cmd.Dir = g.dir
	env := append(g.env[:len(g.env):len(g.env)], "GIT_TERMINAL_PROMPT=0", "GIT_CONFIG_COUNT="+strconv.Itoa(len(config)))
	for i, kv := range config {
		n := strconv.Itoa(i)
		env = append(env, "GIT_CONFIG_KEY_"+n+"="+kv[0], "GIT_CONFIG_VALUE_"+n+"="+kv[1])
	}
	cmd.Env = env
	cmd.Stdin = bytes.NewReader(stdin)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("%s: %w: %s", strings.Join(cmd.Args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(stdout.String()), nil
}

// remoteConfig is the configuration of the forge's remote with the refspec
// of key, push or fetch. It sends the token in a header of its own, and turns
// off every credential helper, so that git never asks gh or another store for
// a token.
func (g *gitRepo) remoteConfig(key, refspec string) [][2]string {
	return [][2]string{
		{"credential.helper", ""},
		{"http.extraHeader", g.header},
		{"remote." + remoteName + ".url", g.remote},
		{"remote." + remoteName + "." + key, refspec},
	}
}

// writeCommit writes the commit whose text is given into the workspace's
// repository and returns its name.
func (g *gitRepo) writeCommit(ctx context.Context, text string) (string, error) {
	return g.run(exec.CommandContext(ctx, "git", "hash-object", "-t", "commit", "-w", "--stdin"), nil, []byte(text))
}

// fetchTrunk fetches the trunk of the forge, so that the workspace has the
// objects that a commit on it needs.
func (g *gitRepo) fetchTrunk(ctx context.Context, trunk string) error {
	cmd := exec.CommandContext(ctx, "git", "fetch", "--no-tags", "--quiet", remoteName)
	_, err := g.run(cmd, g.remoteConfig("fetch", "+refs/heads/"+trunk+":"+trunkRef), nil)
	return err
}

// push makes the branch of the forge point at commit, whether or not it
// descends from the branch's head.
func (g *gitRepo) push(ctx context.Context, commit, branch string) error {
	cmd := exec.CommandContext(ctx, "git", "push", "--no-verify", "--quiet", remoteName)
	_, err := g.run(cmd, g.remoteConfig("push", "+"+commit+":refs/heads/"+branch), nil)
	return err
}
