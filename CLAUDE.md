# Firebreak

Firebreak is a hot-key-aware caching proxy written in Go. It speaks RESP (the Redis protocol) and sits in front of a backend.

## Layout

- `cmd/firebreak/main.go` is the proxy entry point.
- `bench/` is the benchmark harness. Never edit anything in it unless I explicitly ask.
- `bench/CONTRACT.md` is the spec the proxy must follow: flags, commands, and the `/stats` JSON.

## Rules

- Standard library only. Don't add a dependency unless I approve it.
- Before writing code, explain the approach in short points and wait for my approval.
- No code comments.
- Do only what I ask. No extra features.
- Don't ask me things the code can answer. Read the code and find out.
- Run the relevant tests before saying you're done.
- After finishing, give a short recap of what changed and why. Not a diff dump.

## Extra notes

@claude-notes/notes.md
