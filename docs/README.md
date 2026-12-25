# Teldrive documentation

Static documentation site built with Astro and Fumadocs UI.

## Development

From the repository root:

```bash
direnv exec . just docs-dev
```

Or directly inside `docs/`:

```bash
cd docs
bun install --frozen-lockfile
bun run dev
```

## Production build

```bash
direnv exec . just docs-build
```

`just docs-build` regenerates `openapi/teldrive.openapi.yaml` and `docs/content/docs/configuration/reference.mdx`, then writes the static site to `docs/dist/`.

## Content structure

Documentation lives under `content/docs/`:

- `getting-started/` — quick start, containers, binary, Nix/NixOS, and building from source
- `guides/` — files & sharing, video player, uploads & tasks, channels & bots, and rclone
- `configuration/` — overview, database, security & encryption, Telegram, caching & transfers, and the generated reference
- `deployment/` — architecture, production & reverse proxy, backups, upgrading & v1 migration, operations, and troubleshooting

Do not hand-edit `content/docs/configuration/reference.mdx`; regenerate it with `just docs-generate`.
