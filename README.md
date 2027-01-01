<p align="center">
  <img src="https://raw.githubusercontent.com/Pi-in-Go/pig-codewhale/main/assets/card.webp" alt="pig-codewhale — PiG Piglet" width="100%">
</p>

<h1 align="center">pig-codewhale</h1>

<p align="center">
  Unofficial Go port of CodeWhale as a fused PiG Piglet.
</p>

<p align="center">
  <a href="https://github.com/Pi-in-Go/pig-codewhale/actions/workflows/ci.yml"><img src="https://github.com/Pi-in-Go/pig-codewhale/actions/workflows/ci.yml/badge.svg?branch=main" alt="CI"></a>
  <img src="https://img.shields.io/badge/Go-1.26+-00ADD8" alt="Go: 1.26+">
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-MIT-blue" alt="License: MIT"></a>
  <br>
  <a href="https://github.com/codewhale-hq/Codewhale"><img src="https://img.shields.io/badge/Upstream-Codewhale-8A2BE2" alt="Upstream: Codewhale"></a>
  <a href="https://pi-in-go.dev"><img src="https://img.shields.io/badge/PiG-pi--in--go.dev-25c99b" alt="PiG: pi-in-go.dev"></a>
</p>

---

`pig-codewhale` ports [CodeWhale](https://github.com/codewhale-hq/Codewhale) (synced to v0.10.6 / `145663f1`, MIT) to [PiG](https://github.com/Pi-in-Go/PiG) 1.0.0 (Go SDK v0.9.6) as a single Go binary with a terminal frontend and read-only `~/.codewhale/config.toml` drop-in support.

## Build and run

Requires Go 1.26+ and a matching `pig` binary.

```sh
mkdir -p dist/staged/piglets/pig-codewhale/packages
cp -R piglets/pig-codewhale/. dist/staged/piglets/pig-codewhale/
cp -R components/pig-codewhale dist/staged/piglets/pig-codewhale/packages/pig-codewhale
sed 's|local:\.\./\.\./components/pig-codewhale|local:./packages/pig-codewhale|g' \
  piglets/pig-codewhale/piglet.yaml > dist/staged/piglets/pig-codewhale/piglet.yaml

pig piglet validate dist/staged/piglets/pig-codewhale/piglet.yaml
pig piglet build dist/staged/piglets/pig-codewhale/piglet.yaml --format binary --out ./pig-codewhale
./pig-codewhale
```

## Commands

| Command | Purpose |
| --- | --- |
| `/mode` (or `Shift+Tab`) | Switch permission posture (`Ask`, `Accept Edits`, `Plan`, `Auto-Review`, `Full Access`) |
| `/fleet` | Inspect or select multi-model fleet roles (`~/.codewhale/config.toml` + `.codewhale/fleets.json`) |
| `/receipts` | View SHA-256 hash-chained turn receipts |
| `/snapshot`, `/undo`, `/restore <id>` | Manage pre-turn workspace snapshots and rollbacks |
| `/sessions`, `/takeover <id\|unlink>` | Discover and take over CodeWhale or PiG sessions |
| `/role [<id>]` | Show or set the conversation-scoped role before the first message |

## Layout

```text
components/pig-codewhale/   Go extension (posture, fleets, receipts, snapshots, sessions)
piglets/pig-codewhale/      Piglet manifest, terminal frontend, PARITY.md, proof/
```

## Test

```sh
go -C components/pig-codewhale/extensions/pig-codewhale test -count=1 ./...
go -C piglets/pig-codewhale/frontend test -count=1 ./...
```

## Upstream and license

Unofficial Go port of [codewhale-hq/Codewhale](https://github.com/codewhale-hq/Codewhale); not affiliated with or endorsed by CodeWhale. Licensed under [MIT](LICENSE); see [`components/pig-codewhale/provenance.json`](components/pig-codewhale/provenance.json) and [`piglets/pig-codewhale/PARITY.md`](piglets/pig-codewhale/PARITY.md).
