# Pudim — rules for agents and contributors

Pudim is a native desktop IDE for Go only, written in Go with GTK4.
Read [docs/architecture.md](docs/architecture.md) before changing structure.

## Non-negotiables

- Application code is Go. GUI is GTK4 + GtkSourceView 5 through gotk4.
- No Electron, no WebView, no HTML/JS UI, no JVM.
- Go is the only first-class language. Other file types get highlighting, not tooling.
- MIT licensed, every feature free, no telemetry, no account, works offline.
- Prefer the official Go tools (`go`, `gopls`, `dlv`, `govulncheck`) over reimplementing them.

## Architecture rules

- **One core, three front ends.** `internal/ui` (GTK), `cmd/pudim` (CLI) and
  `internal/mcp` (MCP server) are thin adapters. Logic lives in the other
  `internal/` packages and must not import GTK. If a feature only works from
  the GUI, it is not done.
- **External commands go through `internal/process`.** It guarantees output
  capture, cancellation and that the whole child process tree is stopped. Do
  not call `os/exec` directly elsewhere, except for long-lived protocol
  servers such as gopls, which own their process explicitly.
- **GTK is single-threaded.** Touch widgets only on the main thread. Do slow
  work in a goroutine and come back with `glib.IdleAdd`.
- **Ask the go command, don't parse.** Use `go list -json`, `go env -json`,
  `go mod edit -json` rather than reading `go.mod` by hand.
- **MCP permissions are enforced in the backend.** Every client-supplied path
  goes through `Server.resolve`. Never expose credentials, proxy URLs or
  arbitrary command execution to MCP clients.
- **No speculative structure.** Add a package when there is code for it, an
  interface when there is a second implementation.

## Before calling something done

```bash
gofmt -l cmd internal        # must print nothing
go vet ./...
go test -race ./...
go build -o bin/pudim ./cmd/pudim
```

GUI changes also need a real run: `bin/pudim open <file.go>`. A widget
without working behaviour behind it is not a feature. Tests that need
`gopls` skip when it is not installed; do not replace them with mocks.

## Safety

- Never commit, push, run migrations or deploy silently from IDE code.
  Destructive Git operations need explicit confirmation in the UI.
- Never log secrets. Never write credentials to files meant to be shared.

## Conventions

- Code, comments, commit messages and docs are in English.
- Comments explain why, and state known limitations plainly.
- The module path is `github.com/gtcesar/pudim`.
- The product's names (display name, executable, MCP server, application
  id, per-project folder, environment prefix) come from `internal/product`.
  Do not type them into strings elsewhere.
