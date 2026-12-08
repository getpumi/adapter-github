// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: The Pumi Authors

// Command adapter-github is Pumi's GitHub forge adapter, the program that runs
// every external action (decisions 0499 and 0512 to 0516). The runner starts
// it in the invocation's workspace and writes one
// pumi.harness.v1alpha1.Invocation, whose forge names the repository, the
// forge's URL, the variable that holds the token and the action, as a line of
// protojson to its standard input. It does the action on GitHub and writes a
// pumi.harness.v1alpha1.Line with the result to standard output, and its log
// to standard error. An interrupt or SIGTERM stops it.
//
// It exits with status 0 when it wrote a result, completed or failed, and
// with status 1 when it cannot read the invocation.
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"getpumi.dev/adapter-github/internal/adapter"
)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	status := run(ctx, os.Stdin, os.Stdout, os.Stderr)
	cancel()
	os.Exit(status)
}

func run(ctx context.Context, stdin io.Reader, stdout, stderr io.Writer) int {
	if err := adapter.Run(ctx, adapter.Config{Getenv: os.Getenv, Environ: os.Environ}, stdin, stdout, stderr); err != nil {
		_, _ = fmt.Fprintf(stderr, "adapter-github: %v\n", err)
		return 1
	}
	return 0
}
