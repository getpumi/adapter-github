<!--
SPDX-License-Identifier: Apache-2.0
SPDX-FileCopyrightText: The Pumi Authors
-->

# Pumi forge adapter for GitHub

The forge adapter of [Pumi](https://github.com/getpumi/pumi) for GitHub: the program that runs every external action, the repository work of pushing a change, opening its pull request, reading its CI results and merging it ([0499](https://github.com/getpumi/design/blob/main/decisions/0499-forge-adapter-repository-and-token.md), [0512](https://github.com/getpumi/design/blob/main/decisions/0512-forge-action-contract-defined-whole.md)). It writes to no issue tracker or project board.

Pumi's runner starts it in the invocation's workspace. It reads a `pumi.harness.v1alpha1.Invocation` as one line of protojson from standard input, whose `forge` names the repository, the forge's URL, the name of the variable that holds the token and the action, and writes a `pumi.harness.v1alpha1.Line` with the result to standard output and its log to standard error. Each action is keyed on the head commit:

- **push:** writes the head commit into the workspace's repository, makes the branch point at it on GitHub, whether or not it descends from the branch's head, and opens the one pull request of the branch into the trunk or updates its title and body. Output: `pumi.forge.v1alpha1.PullRequest`.
- **check results:** every check run and commit status of the head commit, each as passed, failed or pending. Output: `pumi.forge.v1alpha1.CheckResults`.
- **head state:** the pull request of the head commit, the head's tree and whether it is up to date with the trunk. Output: `pumi.facts.v1alpha1.HeadState`.
- **merge:** squashes the pull request into the trunk with the merge message, passing the head commit, so that GitHub refuses the merge when the head moved. Output: `pumi.events.v1alpha1.MergePerformed`, with the merge commit and the message's trailers.
- **merge status:** whether the pull request of the head commit is merged, for a merge in doubt. Output: `pumi.forge.v1alpha1.MergeStatus`.

A failed action, such as a merge that GitHub refuses, is a failed result. It exits with status 1 and writes no result only when it cannot read the invocation.

## The token

The adapter reads its token only from the environment variable that the invocation's `forge.token_env` names, never from `GITHUB_TOKEN`, `GH_TOKEN` or gh's stored sign-in ([0513](https://github.com/getpumi/design/blob/main/decisions/0513-forge-adapter-gets-the-named-token-variable.md)). With the variable unset or empty it fails before it calls GitHub. It sends the token to the REST API as a bearer token and to git in a header that it sets only for its own git commands, with every credential helper turned off, and it writes the token nowhere.

## Configuring Pumi

Name the adapter in the `forge` section of the project's configuration, with the SHA-256 of the build, the variable that holds the token and the repository. Set `url` only for GitHub Enterprise Server, whose REST API is at `<url>/api/v3`:

```
forge {
  executable: "/path/to/adapter-github"
  sha256: "<64 hexadecimal digits>"
  token_env: "PUMI_GITHUB_TOKEN"
  repository: "owner/name"
}
```

The runner gives that variable only to the forge adapter. A workflow that starts no external action needs no `forge` section ([0514](https://github.com/getpumi/design/blob/main/decisions/0514-forge-section-only-when-needed-check-adapter-unused.md)).

## Development

The supported environment is the repository's devcontainer, which has Go and git. `make build`, `make test`, `make lint`, `make dco` and `make spdx` work as in the core repository. `make test` runs the forge suite of `getpumi.dev/pumi/conformance`, `RunForge`, against the adapter and the suite's fake GitHub ([0516](https://github.com/getpumi/design/blob/main/decisions/0516-forge-conformance-suite-fakes-github.md)).

## License

Apache License 2.0. See [LICENSE](LICENSE) and [NOTICE](NOTICE).
