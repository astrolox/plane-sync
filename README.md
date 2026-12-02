# plane-sync

Sync [Plane](https://plane.so) work items with plain markdown files on disk, so a coding agent (or a human) can work on them without API calls or MCP.

## Install

```sh
go install github.com/astrolox/plane-sync/cmd/plane-sync@latest
```

## Use

```sh
plane-sync init --workspace SLUG --project IDENTIFIER
plane-sync pull
```

Then edit the `.md` files and run `plane-sync push` (or `plane-sync sync` to do both ways).

Set `PLANE_SO_API_KEY` in the environment or a `.env`.

For details, see [SPEC.md](SPEC.md). For AI agents, `plane-sync --skill` prints a skill file.
