// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: The Pumi Authors

// Package adapter is Pumi's GitHub forge adapter (decisions 0499 and 0512 to
// 0516). It reads a pumi.harness.v1alpha1.Invocation of an external action as
// one line of protojson from standard input, does the forge action that the
// invocation's forge names on GitHub, and writes a pumi.harness.v1alpha1.Line
// with the result: completed, with the action's output message, or failed.
//
// It reads the token only from the environment variable that the invocation's
// forge.token_env names, never from GITHUB_TOKEN, GH_TOKEN or gh's stored
// sign-in, and writes it nowhere. With the variable unset or empty it fails
// before it calls GitHub.
package adapter

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	harnessv1alpha1 "getpumi.dev/pumi/api/gen/pumi/harness/v1alpha1"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

// Name is the adapter's name in its log and in the requests it sends.
const Name = "adapter-github"

// Config is what the adapter reads from its process.
type Config struct {
	// Getenv returns the value of an environment variable; the adapter reads
	// only the token's variable with it.
	Getenv func(string) string
	// Environ returns the environment, which git gets without the token's
	// variable.
	Environ func() []string
}

// Run does the action of the invocation on stdin and writes the result to
// stdout and the log to stderr. It returns an error, and writes no result,
// only when it cannot start, read the invocation or write the result; every
// failure of the action is a failed result.
func Run(ctx context.Context, cfg Config, stdin io.Reader, stdout, stderr io.Writer) error {
	if err := hideEnvironment(); err != nil {
		return fmt.Errorf("the adapter's environment, which holds the token, could not be hidden: %w", err)
	}
	inv, err := readInvocation(stdin)
	if err != nil {
		return err
	}
	out, err := act(ctx, cfg, inv, stderr)
	result := &harnessv1alpha1.Result{Status: harnessv1alpha1.Result_STATUS_COMPLETED}
	if err == nil {
		var text []byte
		if text, err = protojson.Marshal(out); err == nil {
			result.Output = string(text)
		}
	}
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "%s: the action failed: %v\n", Name, err)
		result = &harnessv1alpha1.Result{Status: harnessv1alpha1.Result_STATUS_FAILED}
	}
	line, err := protojson.Marshal(&harnessv1alpha1.Line{Kind: &harnessv1alpha1.Line_Result{Result: result}})
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "%s\n", line)
	return err
}

// readInvocation reads the first line of stdin as an invocation.
func readInvocation(stdin io.Reader) (*harnessv1alpha1.Invocation, error) {
	line, err := bufio.NewReader(stdin).ReadBytes('\n')
	if err != nil && (len(line) == 0 || !errors.Is(err, io.EOF)) {
		return nil, fmt.Errorf("cannot read the invocation from standard input: %w", err)
	}
	inv := &harnessv1alpha1.Invocation{}
	if err := protojson.Unmarshal(line, inv); err != nil {
		return nil, fmt.Errorf("the invocation does not parse: %w", err)
	}
	return inv, nil
}

// act checks the invocation's forge and token and does its action.
func act(ctx context.Context, cfg Config, inv *harnessv1alpha1.Invocation, log io.Writer) (proto.Message, error) {
	f := inv.GetForge()
	if f == nil {
		return nil, fmt.Errorf("the invocation %q names no forge; the forge adapter runs only external actions", inv.GetInvocation())
	}
	owner, _, ok := strings.Cut(f.GetRepository(), "/")
	if !ok || owner == "" {
		return nil, fmt.Errorf("the repository %q is not owner/name", f.GetRepository())
	}
	if f.GetTokenEnv() == "" {
		return nil, errors.New("the invocation names no variable for the token")
	}
	token := cfg.Getenv(f.GetTokenEnv())
	if token == "" {
		return nil, fmt.Errorf("the variable %s, which holds the token, is unset or empty", f.GetTokenEnv())
	}
	if inv.GetWorkspace() == "" {
		return nil, fmt.Errorf("the invocation %q names no workspace", inv.GetInvocation())
	}
	a := &action{
		forge: f, do: f.GetAction(), owner: owner, log: log,
		api: newClient(apiURL(f.GetUrl()), f.GetRepository(), token),
		git: newGit(inv.GetWorkspace(), remoteURL(f.GetUrl(), f.GetRepository()), token, environWithout(cfg.Environ(), f.GetTokenEnv())),
	}
	return a.run(ctx)
}

// apiURL returns the base of the REST API: GitHub's public one, or the one of
// GitHub Enterprise Server at the forge's URL.
func apiURL(forge string) string {
	if forge == "" {
		return "https://api.github.com"
	}
	return strings.TrimSuffix(forge, "/") + "/api/v3"
}

// remoteURL returns the git remote of the repository.
func remoteURL(forge, repository string) string {
	if forge == "" {
		forge = "https://github.com"
	}
	return strings.TrimSuffix(forge, "/") + "/" + repository + ".git"
}

// environWithout returns env without the variable name.
func environWithout(env []string, name string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		if !strings.HasPrefix(kv, name+"=") {
			out = append(out, kv)
		}
	}
	return out
}
