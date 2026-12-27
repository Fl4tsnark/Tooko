# Tooko

English | [简体中文](README.md)

A self-hosted cross-device transfer app for text, images, and files, with the ability to turn any item into a Todo. Ships as a single static Go binary with SQLite and an embedded vanilla HTML/CSS/JS PWA, using roughly 10 MB of RAM in typical use.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/preview-dark.png">
  <source media="(prefers-color-scheme: light)" srcset="docs/preview-light.png">
  <img alt="Tooko interface preview" src="docs/preview-light.png">
</picture>

## Features

- **Real-time multi-device sync**: live updates over WebSocket, automatic catch-up sync when returning to the foreground, fallback polling while disconnected, and in-place item updates without list flicker.
- **Quick capture**: global `Ctrl+V` paste, drag and drop, staged attachment queue with retry on failure, mixed multi-attachment cards with optional remarks, and PWA Web Share Target support.
- **Todo & organization**: convert any text, image, or file item into a Todo (attachment Todos with remarks show the remark first); inline text editing, collapsible pinned group, long-press drag-to-reorder, and image zoom lightbox.
- **Temporary shares**: SQLite-backed read-only links that survive restarts, with 10-minute / 1-hour / 24-hour TTL presets, offline SVG QR codes, and one-click revocation.
- **Spaces & storage control**: multi-space isolation, one-time invite links, storage breakdown, and per-space retention policies (see "Spaces & Storage Policy" below).
- **Privacy & UI**: single-password session, optional Bearer API token, login rate limiting, same-origin checks on state-changing routes, sandboxed downloads for SVG and non-raster files, light / dark / system themes, and `zh-CN` / `en` switching.

## Quick Start

### Docker Compose

Requires Docker Engine with the Compose plugin:

```bash
git clone https://github.com/Fl4tsnark/Tooko.git && cd Tooko
cp .env.example .env
# Edit .env and set TOOKO_PASSWORD
docker compose up -d --build
```

Open `http://localhost:8080` (or the port configured via `TOOKO_PORT`).

### Local Go Binary

Requires Go 1.24 or newer:

```bash
CGO_ENABLED=0 go build -o tooko ./cmd/tooko
TOOKO_PASSWORD='change-me-to-a-strong-password' ./tooko
```

Listens on `http://localhost:8080` by default and stores data in `./data`.

<details>
<summary>Reverse proxy examples (Caddy / Nginx)</summary>

Caddy (handles TLS and WebSocket upgrades automatically; use `tooko:8080` if sharing a Docker network):

```caddyfile
tooko.example.com {
    encode gzip
    reverse_proxy 127.0.0.1:8080
}
```

Nginx (size `client_max_body_size` for the full batch limit: default `4 × 256 MB = 1024 MB`, so `1100m` leaves multipart headroom; with `TOOKO_MAX_BATCH_MB=0`, allow `32 × TOOKO_MAX_UPLOAD_MB` plus overhead):

```nginx
map $http_upgrade $connection_upgrade {
    default upgrade;
    ''      close;
}

server {
    listen 443 ssl;
    server_name tooko.example.com;

    ssl_certificate     /path/to/fullchain.pem;
    ssl_certificate_key /path/to/privkey.pem;

    client_max_body_size 1100m;

    location / {
        proxy_pass http://127.0.0.1:8080;
        proxy_http_version 1.1;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection $connection_upgrade;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
    }
}
```

</details>

<details>
<summary>HTTP API & Apple Shortcuts examples</summary>

```bash
export TOOKO_URL="https://tooko.example.com"
export TOOKO_TOKEN="replace-with-your-api-token"

# Send text / Todo
curl -sS -X POST "$TOOKO_URL/api/messages/text" \
  -H "Authorization: Bearer $TOOKO_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"content":"Ship the release","isTodo":true}'

# Upload attachment (optional content remark, isTodo=1)
curl -sS -X POST "$TOOKO_URL/api/messages/upload" \
  -H "Authorization: Bearer $TOOKO_TOKEN" \
  -F "file=@./report.pdf" \
  -F "content=Quarterly report"

# Update an item (content / pinned / isTodo / completed)
curl -sS -X PATCH "$TOOKO_URL/api/messages/42" \
  -H "Authorization: Bearer $TOOKO_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"pinned":true}'

# Create / revoke temporary shares (ttlMinutes max 1440)
curl -sS -X POST "$TOOKO_URL/api/messages/42/share" \
  -H "Authorization: Bearer $TOOKO_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"ttlMinutes":60}'
curl -sS -X DELETE "$TOOKO_URL/api/shares/<token>" \
  -H "Authorization: Bearer $TOOKO_TOKEN"
curl -sS -X DELETE "$TOOKO_URL/api/messages/42/shares" \
  -H "Authorization: Bearer $TOOKO_TOKEN"
```

Apple Shortcuts: use **Get Contents of URL** with method `POST` and header `Authorization: Bearer <token>`; send JSON (`content`, `isTodo`) for text or a Form body (`file`, `content`) for attachments.

</details>

## Environment Variables

| Variable | Default | Description |
| :--- | :--- | :--- |
| `TOOKO_PASSWORD` | empty | Web login password (`default` space); empty disables web auth, changing it invalidates existing sessions |
| `TOOKO_API_TOKEN` | empty | Optional `Authorization: Bearer <token>` credential for CLI and automation |
| `TOOKO_SPACES` | empty | Optional JSON array of extra isolated spaces (example below) |
| `TOOKO_PORT` | `8080` | HTTP listen port and Compose published port |
| `TOOKO_DATA_DIR` | `./data` | Directory for SQLite, uploaded files, and `.secret` (set to `/data` in container) |
| `TOOKO_FILE_RETENTION_DAYS` | `7` | Attachment cleanup age in days; `0` keeps forever; text, pinned items, and incomplete Todos are skipped |
| `TOOKO_MAX_UPLOAD_MB` | `256` | Per-file upload limit in MB |
| `TOOKO_MAX_BATCH_MB` | `upload × 4` | Per-request total upload limit in MB; `0` disables the batch total limit |
| `TOOKO_MAX_STORAGE_MB` | `0` | Default per-space storage quota in MB; `0` means unlimited |
| `TOOKO_SESSION_DAYS` | `0` | `0` keeps server tokens non-expiring with a rolling 400-day cookie; positive integers set fixed days |
| `TOOKO_TRUST_PROXY` | `false` | Trust proxy headers for client IP and HTTPS detection; enable only behind a trusted reverse proxy |

`TZ` in `.env.example` only sets the container time zone.

## Spaces & Storage Policy

Static spaces defined via `TOOKO_SPACES` and runtime dynamic spaces can be used together on one instance. `TOOKO_PASSWORD` always belongs to the host `default` space:

```bash
TOOKO_PASSWORD='default-password'
TOOKO_SPACES='[{"id":"work","password":"work-password","apiToken":"optional-token","fileRetentionDays":30,"maxStorageMB":2048}]'
```

- **Direct password login & isolation**: sign in with a space's password directly with no public space list. In multi-space mode, the topbar shows a `· <space>` indicator, and drafts, items, shares, and stats stay isolated per space. Rotating a space password invalidates sessions for that space only.
- **One-time invites & dynamic spaces**: the host (`default` space) can click `+ Invite` in the storage popover to create a one-time link (`/join/<token>`) with an optional suggested space ID, default retention days, and a 1-hour / 24-hour / 7-day TTL, and revoke active invites at any time. Invitees pick their own space name and password; dynamic passwords are stored as salted PBKDF2-SHA256 hashes with zero plaintext saved.
- **Reversible suspension**: the host can suspend or re-enable dynamic spaces from the storage popover with 2-click confirmation. Suspending disconnects active sessions and blocks logins and public shares while keeping existing data intact. Removing a space from `TOOKO_SPACES` likewise blocks access without deleting stored data.
- **Storage popover & retention controls**: click the topbar storage counter to inspect image/file and kept/expirable totals, delete any of the six largest attachments inline, or purge expirable attachments. Every space can set its own retention period (`7d` / `30d` / `90d` / Permanent, optionally updating existing temporary attachments) persisted in SQLite, and adjust individual attachment expiry with 2-click confirmation (`Extend 7d` / `30d`, `Permanent`, or `Reset`). The host can adjust any space's retention period and storage quota.

## Notes & Limitations

- **HTTP only**: Tooko does not terminate TLS. Run it behind Caddy, Nginx, or Traefik for HTTPS, and set `TOOKO_TRUST_PROXY=true` only when traffic enters exclusively through a trusted proxy.
- **Unencrypted on-disk storage**: `data/tooko.db` and `data/files/` are stored in plaintext and remain readable by the server administrator.
- **Logical isolation boundary**: multi-space separates workspaces logically on a shared instance rather than providing encrypted multi-tenant isolation; shared browser profiles or devices are not separate security boundaries.
- **Single-instance design**: relies on local SQLite and filesystem storage and does not support multi-node clustering. Do not downgrade a database containing multi-space data to an older unscoped binary.

## Backup, Upgrades & Development

The `./data` volume holds `tooko.db`, `files/`, and the session signing key `.secret`. Stop the container before backing up so SQLite WAL state is consistent:

```bash
docker compose stop && tar -czf tooko-backup.tar.gz ./data && docker compose start
```

Upgrade (idempotent database migrations run automatically at startup; back up `./data` first):

```bash
git pull && docker compose up -d --build
```

Local checks and tests:

```bash
node --check web/static/*.js
go vet ./...
go test -count=1 ./...
```

## License

MIT. See [LICENSE](LICENSE).
