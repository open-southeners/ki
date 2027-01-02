# CLAUDE.md

Guidance for agents working in this repository. It is public: keep anything
about a particular control plane's customers or infrastructure out of it.

## What this is

ki is an agent that manages one Linux server: it deploys Docker Compose projects
from Git or stored files, publishes them over HTTPS, monitors the host and its
containers, and reports system updates. It is one static Go binary, `ki`, with
an embedded web panel. It works alone or connected to a control plane such as
Kiarga.

The product is `ki`, but the service, system user, paths and config keep the
older `ki-agent` name, and `ki-agent` is a symlink that behaves like `ki agent`.

## How it works

Everything the agent does is a JSON-RPC method on one router
(`internal/cli/run.go` wires it all). The same methods are reached through:

- the Unix socket `/run/ki-agent/ki.sock`, used by the CLI (full access for the
  `ki-agent` group);
- a loopback HTTP/WebSocket listener, used by the panel (session) and API tokens;
- an outbound WebSocket to a control plane, where the other side is the client.

| Area | Packages in `internal/` |
|---|---|
| JSON-RPC, transports, listeners | `rpc`, `transport`, `server`, `client`, `controlplane` |
| Who may call what | `auth` (role table in `methods.go`), `accounts` (users, sessions, tokens, audit) |
| Projects and deploys | `projects`, `deploys`, `compose`, `git`, `webhooks`, `policy` |
| Publishing | `edge` (reverse proxy), `tunnel` (Cloudflare) |
| Containers and host | `containers`, `runtime`, `monitor`, `hostupdates`, `aws` |
| State | `store` (SQLite), `secret` (encryption at rest), `config` |
| Connecting to a control plane | `enroll`, `enrollment` |
| The agent's own updates | `update` |
| CLI and panel server | `cli`, `panel`; the panel's source is `web/` |

Also: `api/openrpc.json` (the contract), `docs/protocol.md` (its explanation),
`install.sh`, `packaging/` (systemd units, example config, installer test),
`examples/control-plane` (a runnable one).

## Rules

- **The agent is unprivileged.** It runs as `ki-agent` in a systemd sandbox that
  can only write `/var/lib/ki-agent`. What needs root is a command the operator
  runs with `sudo`, or the small root helper that installs ki releases
  (`ki-agent-update.service`). Don't widen the sandbox to make a feature work.
- **Only touch what ki manages.** Containers without the `ki.managed=true` label
  are invisible, and must look the same as missing ones.
- **Compose files are untrusted.** `policy` accepts only settings it knows. A new
  Compose setting is refused until it is allowed there on purpose, with a fixture.
- **Secrets are never returned or logged**: environment variable values, tokens,
  keys. The API gives names only.
- **The protocol only grows** during 1.x. Adding methods, fields or capabilities is
  fine; changing or removing them is not. Clients check capabilities, not versions.
- **Say "unknown", not "fine".** When something can't be measured, report `null`
  or an unsupported state with a reason.
- **Store migrations are append-only** (`internal/store/store.go`).
- **Prefer the tool the server already has** (Docker Compose, git, apt,
  unattended-upgrades) over a reimplementation.
- It must keep building for macOS and Windows, where the same binary is the CLI.

## Adding an RPC method

`internal/agent/spec_router_test.go` fails until the first three agree:

1. The handler, registered on the router in `internal/cli/run.go` and in that test.
2. Its minimum role in `internal/auth/methods.go`.
3. `api/openrpc.json`, including `x-role`.
4. A capability in `internal/agent/agent.go`, if it is a new area.
5. `docs/protocol.md`, including the role table and the capability list.
6. The CLI command with `--json`, the panel (`web/src/lib/types.ts`, `api.ts`),
   the README, and `CHANGELOG.md`.

`internal/aws` and `internal/hostupdates` are small complete examples of
read-only host information: injected command runner and files, no real host needed
in tests.

## Commands

```sh
go build ./cmd/ki
go test ./... -race -count=1
go vet ./... && GOOS=darwin go vet ./... && GOOS=windows go vet ./...
gofmt -l .                       # must print nothing
shellcheck install.sh

cd web && bun install --frozen-lockfile
bun run typecheck && bun run test
bun run build                    # writes internal/panel/dist, which go build embeds

docker compose run --rm test                         # all tests, with Docker-in-Docker
docker compose --profile test run --rm install-test  # install.sh in plain Debian
scripts/local-release.sh                             # release-shaped archives to install from
```

- **Tests on macOS:** the default temp folder makes socket paths too long
  (`bind: invalid argument`). Use `TMPDIR=$(mktemp -d /tmp/ki.XXXX) go test ./...`.
  `TestKeyFileLifecycle`, `TestKeyFileRemovedOnFailure` (`internal/git`) and
  `TestUpdate` (`internal/projects`) still fail there and pass on Linux.
- Docker integration tests are skipped unless `KI_TEST_DOCKER_HOST` is set. Never
  point it at a real host's Docker.
- Installer changes need `packaging/test/install-test.sh` extended. Anything that
  depends on systemd or apt needs a try on a real Debian or Ubuntu system too.

## Conventions

- Go: standard library first, `slog`, table-driven tests with plain `testing`,
  errors wrapped with what was being done. Comments explain why.
- Panel: React, Tailwind, React Query. Pure logic lives in `logic.ts` with tests.
  It is served from the agent, so it loads nothing from the internet.
- Commits follow Conventional Commits (`feat(cli): ...`, `fix(policy): ...`).
- `CHANGELOG.md` gets an entry under `[Unreleased]` for what users or integrators
  notice, written for them. Its section becomes the GitHub release notes.
- Known gaps go to `CURRENT_ISSUES.md` (where, what, fix). Read it before working
  on an area.
- **Releasing:** a `Release X.Y.Z` commit moves the changelog section, and pushing
  the tag `vX.Y.Z` builds, signs and publishes everything. Only on request.
