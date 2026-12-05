# `pig-codewhale`

Unofficial Go port of [CodeWhale](https://github.com/codewhale-hq/Codewhale) (MIT) as a single fused [PiG](https://github.com/MichaelKinsy/PiG) v0.9.0 Piglet binary with a native D91 CodeWhale TUI frontend.

## Features
- **5-Mode Permission Posture (`Shift+Tab` & `/mode`)**: `Ask` → `Accept Edits` → `Plan` → `Auto-Review` → `Full Access`, enforced in `EventToolCall`.
- **Multi-Model Fleets (`/fleet`)**: Read-only `~/.codewhale/config.toml` drop-in + workspace `.codewhale/fleets.json` overlay for `planner`, `coder`, `reviewer`, and `fast` role routing.
- **Verifiable Turn Receipts (`/receipts`)**: SHA-256 hash-chained tamper-evident turn receipts persisted to `.codewhale/receipts.jsonl` with `/receipts [verify|last|clear]`.
- **Workspace Snapshots & Rollback (`/snapshot`, `/undo`, `/restore <id>`)**: Automatic pre-turn workspace snapshots before mutating turns so `/undo` cleanly restores workspace files.
- **Bidirectional Session Takeover (`/sessions`, `/takeover <id|unlink>`)**: Discovers both CodeWhale (`~/.codewhale/sessions/*.jsonl`) and PiG sessions with append-only write-back.
- **Native D91 CodeWhale TUI**: `>_ PiG-CodeWhale` header, live 5-mode posture badge (`Shift+Tab`), Fleet role pill, Receipt count badge, `NO_COLOR=1` compliance, and resize-safe layout.

## Verification
Verified with `pig-porter` v4.0 (`0 P0, 0 P1, 0 P2` static audit, 100% portmap parity, drop-in + E2E + live PTY frame invariants). See [`piglets/pig-codewhale/PARITY.md`](piglets/pig-codewhale/PARITY.md).
