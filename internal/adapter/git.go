// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: The Pumi Authors

package adapter

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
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
		if !dropped(kv) {
			kept = append(kept, kv)
		}
	}
	// git reads no configuration of the user's or of the system's, such as a
	// url.<base>.insteadOf that would send the token's header elsewhere.
	kept = append(kept, "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1")
	return &gitRepo{dir: dir, remote: remote, header: "Authorization: Basic " + basic, env: kept}
}

// dropped reports whether git must not get the environment entry kv: the
// configuration that the adapter sets itself, and the variables that make git
// write its requests, whose header carries the token, to its standard error,
// which the adapter puts in its log and its errors.
func dropped(kv string) bool {
	for _, prefix := range []string{"GIT_CONFIG_COUNT=", "GIT_CONFIG_KEY_", "GIT_CONFIG_VALUE_", "GIT_TRACE", "GIT_CURL_VERBOSE=", "GIT_CONFIG_GLOBAL=", "GIT_CONFIG_SYSTEM=", "GIT_CONFIG_NOSYSTEM="} {
		if strings.HasPrefix(kv, prefix) {
			return true
		}
	}
	return false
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
	// A process that git started, such as its remote helper, can hold the
	// output open after git ends; Wait stops waiting for it after this.
	cmd.WaitDelay = 10 * time.Second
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

// fetchedTrunk returns the commit that the last fetch of the trunk put at
// trunkRef, and its tree.
func (g *gitRepo) fetchedTrunk(ctx context.Context) (commit, tree string, err error) {
	out, err := g.run(exec.CommandContext(ctx, "git", "cat-file", "--batch-check=%(objectname) %(objecttype)"), nil, []byte(trunkRef+"\n"+trunkRef+"^{tree}\n"))
	if err != nil {
		return "", "", err
	}
	lines := strings.Split(out, "\n")
	if len(lines) != 2 || !strings.HasSuffix(lines[0], " commit") || !strings.HasSuffix(lines[1], " tree") {
		return "", "", fmt.Errorf("the workspace's repository has no fetched trunk: %q", out)
	}
	return strings.TrimSuffix(lines[0], " commit"), strings.TrimSuffix(lines[1], " tree"), nil
}

// push makes the branch of the forge point at commit, whether or not it
// descends from the branch's head.
func (g *gitRepo) push(ctx context.Context, commit, branch string) error {
	cmd := exec.CommandContext(ctx, "git", "push", "--no-verify", "--quiet", remoteName)
	_, err := g.run(cmd, g.remoteConfig("push", "+"+commit+":refs/heads/"+branch), nil)
	return err
}

// notesRef is the notes ref that holds Pumi's merge decisions (decision
// 0526), on the forge and in the workspace.
const notesRef = "refs/notes/pumi"

// fetchedNotes is where a fetch of the forge's notes puts them, and
// noteObject and noteBlob are the refs that name the object a note is of and
// the note's text, so that the notes commands' arguments stay constant.
const (
	fetchedNotes = "refs/pumi/forge/notes/"
	noteObject   = "refs/pumi/forge/note-object"
	noteBlob     = "refs/pumi/forge/note-blob"
)

// errAnotherNote is the error of a note that the forge has already for the
// commit, with other text: a published decision is not replaced.
var errAnotherNote = errors.New("the adapter does not replace a published decision")

// publishNote makes text, exactly, the note of the commit in refs/notes/pumi
// on the forge, on top of the notes the forge has, and pushes it. The commit
// must be in the workspace's repository. It writes nothing when the forge's
// note of the commit is text already, and fails when it is other text.
// Another merge's note can reach the forge between the fetch and the push,
// which the forge then refuses; a new attempt builds on that note.
func (g *gitRepo) publishNote(ctx context.Context, commit, text string) error {
	var err error
	for range 3 {
		if err = g.publishNoteOnce(ctx, commit, text); err == nil || errors.Is(err, errAnotherNote) {
			return err
		}
	}
	return err
}

// publishNoteOnce is one attempt of publishNote.
func (g *gitRepo) publishNoteOnce(ctx context.Context, commit, text string) error {
	// The fetch names every notes ref, because a fetch of refs/notes/pumi
	// alone fails on a forge that has no notes yet.
	fetch := exec.CommandContext(ctx, "git", "fetch", "--no-tags", "--quiet", remoteName)
	if _, err := g.run(fetch, g.remoteConfig("fetch", "+refs/notes/*:"+fetchedNotes+"*"), nil); err != nil {
		return err
	}
	blob, err := g.run(exec.CommandContext(ctx, "git", "hash-object", "-w", "--stdin"), nil, []byte(text))
	if err != nil {
		return err
	}
	// The workspace's notes start from the forge's, or from none.
	base, err := g.run(exec.CommandContext(ctx, "git", "for-each-ref", "--format=%(objectname)", fetchedNotes+"pumi"), nil, nil)
	if err != nil {
		return err
	}
	updates := "update " + noteObject + " " + commit + "\nupdate " + noteBlob + " " + blob + "\n"
	if base == "" {
		updates += "delete " + notesRef + "\n"
	} else {
		updates += "update " + notesRef + " " + base + "\n"
	}
	if _, err := g.run(exec.CommandContext(ctx, "git", "update-ref", "--stdin"), nil, []byte(updates)); err != nil {
		return err
	}
	// Each line of the list is a note's blob and the object it is of.
	list, err := g.run(exec.CommandContext(ctx, "git", "notes", "--ref="+notesRef, "list"), nil, nil)
	if err != nil {
		return err
	}
	for _, line := range strings.Split(list, "\n") {
		note, object, _ := strings.Cut(line, " ")
		switch {
		case object != commit:
		case note == blob:
			return nil
		default:
			return fmt.Errorf("the forge has another note of %s in %s: %w", commit, notesRef, errAnotherNote)
		}
	}
	// git notes add -C stores the blob as it is, with no newline added; the
	// notes commit needs an author, and the adapter reads no configuration.
	identity := [][2]string{{"user.name", "Pumi"}, {"user.email", "pumi@pumi.invalid"}}
	add := exec.CommandContext(ctx, "git", "notes", "--ref="+notesRef, "add", "-C", noteBlob, noteObject)
	if _, err := g.run(add, identity, nil); err != nil {
		return err
	}
	push := exec.CommandContext(ctx, "git", "push", "--no-verify", "--quiet", remoteName)
	_, err = g.run(push, g.remoteConfig("push", notesRef+":"+notesRef), nil)
	return err
}

// startRef is the ref of the forge that holds the start of the trunk check
// (decision 0540).
const startRef = "refs/pumi/start"

// keepStart makes refs/pumi/start on the forge name the commit start when the
// forge has no such ref, and never moves one that it has (decision 0553). The
// commit must be in the workspace's repository. The push names the ref with an
// empty lease, so that the forge's ref is created and never replaced, also
// when another push creates it between the list and the push. When prepare is
// not nil, it runs only when the ref must be created, before the push, such as
// to fetch the objects that the push needs.
func (g *gitRepo) keepStart(ctx context.Context, start string, prepare func(context.Context) error) error {
	if !objectName.MatchString(start) {
		return fmt.Errorf("the start %q is not the name of a commit", start)
	}
	held, err := g.startOnForge(ctx)
	if err != nil || held {
		return err
	}
	if prepare != nil {
		if err := prepare(ctx); err != nil {
			return err
		}
	}
	push := exec.CommandContext(ctx, "git", "push", "--no-verify", "--quiet", "--force-with-lease="+startRef+":", remoteName)
	_, pushErr := g.run(push, g.remoteConfig("push", start+":"+startRef), nil)
	if pushErr == nil {
		return nil
	}
	// A refused push is fine when the forge has the ref now.
	if held, err := g.startOnForge(ctx); err != nil || !held {
		return pushErr
	}
	return nil
}

// startOnForge reports whether the forge has refs/pumi/start.
func (g *gitRepo) startOnForge(ctx context.Context) (bool, error) {
	// git reads the remote's refspec also for ls-remote, so it gets the one of
	// a fetch of the ref.
	list := exec.CommandContext(ctx, "git", "ls-remote", remoteName, startRef)
	out, err := g.run(list, g.remoteConfig("fetch", startRef+":"+startRef), nil)
	if err != nil {
		return false, err
	}
	for _, line := range strings.Split(out, "\n") {
		if _, ref, _ := strings.Cut(line, "\t"); ref == startRef {
			return true, nil
		}
	}
	return false, nil
}
