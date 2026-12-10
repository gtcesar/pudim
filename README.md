# GoForge IDE

**Built in Go. Built for Go.**
Fast. Native. Lightweight. AI-ready.

A TIBRAS Open Source Project. Free forever, MIT licensed.

GoForge is a native desktop IDE dedicated exclusively to the Go language,
built with Go and GTK4. The GUI, the CLI and the built-in MCP server all sit
on the same internal services, so AI agents can configure and operate the IDE
the same way a person does.

## Status

Phase 0 — technology validation. Nothing here is usable yet.

Being validated on macOS ARM64:

- GTK4 and GtkSourceView 5 through Go bindings
- `gopls` integration over LSP
- process lifecycle management
- MCP communication over stdio

## Building (macOS, development)

```bash
brew install pkgconf gtk4 gtksourceview5 libadwaita
```

Build instructions will be added with the first runnable code.

## License

[MIT](LICENSE)
