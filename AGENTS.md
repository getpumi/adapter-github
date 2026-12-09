<!--
SPDX-License-Identifier: Apache-2.0
SPDX-FileCopyrightText: The Pumi Authors
-->

# Instructions for agents

Read this file before you change anything in this repository. It is harness-neutral: CLAUDE.md only imports it, so every agent reads the same rules ([0091](https://github.com/getpumi/design/blob/main/decisions/0091-agents-md.md)). People who work here follow the same rules.

This repository is Pumi's GitHub forge adapter, the program that runs every external action ([0499](https://github.com/getpumi/design/blob/main/decisions/0499-forge-adapter-repository-and-token.md)). The design lives in [getpumi/design](https://github.com/getpumi/design). Read its [decisions index](https://github.com/getpumi/design/blob/main/decisions/README.md), its [attestation component](https://github.com/getpumi/design/blob/main/components/attestation.md) and the [runner protocol](https://github.com/getpumi/design/blob/main/components/runner-protocol.md) before you change the adapter; the contract is decided in [0512](https://github.com/getpumi/design/blob/main/decisions/0512-forge-action-contract-defined-whole.md) to [0516](https://github.com/getpumi/design/blob/main/decisions/0516-forge-conformance-suite-fakes-github.md). A change to the code that changes the design needs a decision there first. Do not rely on anything you seem to remember.

The rules of the core repository's [AGENTS.md](https://github.com/getpumi/pumi/blob/main/AGENTS.md) hold here too: starting only Ready work, test first, follow-up work, dependency updates alone, the merge rule, the SPDX lines, no TODO or FIXME comments, no `//nolint` comments and the commit trailers. This file lists only what differs.

## Layout

- One Go module, `getpumi.dev/adapter-github`. It requires the core's `api` module, `getpumi.dev/pumi/api`, and its conformance module, `getpumi.dev/pumi/conformance`, at a pseudo-version of the same commit on getpumi/pumi's main until those modules have a release.
- `cmd/adapter-github` is the `main` package of the adapter. Its `main_test.go` runs the forge suite of `getpumi.dev/pumi/conformance`, `RunForge`, against the adapter, which is the test binary started again, and the suite's fake GitHub.
- `internal/adapter` reads the invocation, reads the token from the variable that the invocation's `forge.token_env` names, does the action with GitHub's REST API and git, and writes the result. Its git commands have constant arguments: the remote's URL, its refspec and the header that carries the token reach git as `GIT_CONFIG_COUNT`, `GIT_CONFIG_KEY_<n>` and `GIT_CONFIG_VALUE_<n>`, with `credential.helper` set to empty.
- `internal/checks` holds copies of the core's DCO, SPDX and nolint checks and the tests of the lint configuration, from getpumi/adapter-lizard, with the import paths changed and without the SPDX styles of `.py` and `.txt` files.

## Commands

- `make build` compiles the module and writes the adapter to `bin/`.
- `make test` runs `go test -race -shuffle=on -count=1 ./...` and writes a coverage profile to `coverage/`. The conformance tests run the fake GitHub of the suite, which serves a git remote with the `git http-backend` of the git on the PATH.
- `make lint`, `make dco RANGE=<base>..<head>`, `make spdx` and `make image` work as in the core repository. `make image` pushes to `ghcr.io/getpumi/adapter-github-devcontainer`.

The supported development environment is the repository's devcontainer, on Linux ([0087](https://github.com/getpumi/design/blob/main/decisions/0087-devcontainer-is-the-environment.md)).

## Facts

- A process can read `/proc/<pid>/environ` of any process of the same user, so a command of an agent run could read the token from the adapter's environment, although the runner keeps the variable out of the agent's own (checked on 2026-12-08 in Linux as the user `nobody`). `prctl(PR_SET_DUMPABLE, 0)` stops that for the process that calls it, and a process is dumpable again after `execve`. `adapter.Run` makes the adapter not dumpable before it reads anything for that reason; the git it starts holds the token in `GIT_CONFIG_VALUE_<n>` while it runs.
- git 2.43 (checked on 2026-12-09): `git notes add -m <text>` stores the note with a newline added at its end, while `git notes add -C <blob>` stores the blob as it is. The adapter writes the decision with `git hash-object -w --stdin` and adds it with `-C`, naming the blob and the merge commit through refs that `git update-ref --stdin` sets, so that the note is the decision byte for byte and every git argument stays constant.
