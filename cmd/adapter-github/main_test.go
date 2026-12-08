// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: The Pumi Authors

package main

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"

	"getpumi.dev/pumi/conformance"
)

// adapterEnv makes the test binary act as the adapter, which the conformance
// suite starts as the runner starts the forge adapter.
const adapterEnv = "PUMI_ADAPTER_GITHUB_UNDER_TEST"

func TestMain(m *testing.M) {
	if os.Getenv(adapterEnv) != "" {
		os.Exit(run(context.Background(), os.Stdin, os.Stdout, os.Stderr))
	}
	os.Exit(m.Run())
}

func TestAnInvocationThatDoesNotParseExitsWithStatus1(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if got := run(t.Context(), strings.NewReader("not json\n"), &stdout, &stderr); got != 1 {
		t.Errorf("run = %d, want 1", got)
	}
	if stdout.Len() != 0 {
		t.Errorf("standard output = %q, want nothing", stdout.String())
	}
	if !strings.Contains(stderr.String(), "adapter-github: the invocation does not parse") {
		t.Errorf("standard error = %q, want the reason", stderr.String())
	}
}

// TestConformance runs the forge suite of getpumi.dev/pumi/conformance against
// the adapter and its fake GitHub (decision 0516).
func TestConformance(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	conformance.RunForge(t, conformance.ForgeAdapter{Path: self, Env: []string{adapterEnv + "=1"}})
}
