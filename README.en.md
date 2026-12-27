# Tooko

English | [简体中文](README.md)

Tooko is a self-hosted cross-device transfer app for text, images, and files with a lightweight, orthogonal Todo mode. It ships as a single static Go binary with SQLite and an embedded vanilla HTML/CSS/JS PWA, using roughly 10 MB of RAM in typical use.

## Features

- **Real-time multi-device sync**: WebSocket incremental updates, application-level `ping`/`pong` heartbeat, wake-up diff on `visibilitychange`/`pageshow`/`focus`/`online`, 5-second fallback polling while disconnected, and keyed DOM reconciliation for zero-flicker updates.
- **Frictionless capture**: global `Ctrl+V` paste, drag and drop, a staged attachment queue with failed-upload recovery, multi-attachment cards (mixed images and files with optional remarks), quick-send Todo (`Alt+Enter` or the Todo button), and PWA Web Share Target support.
- **Orthogonal Todo & organization**: convert text, images, or files into Todos without changing their underlying type; remark-first attachment Todo cards; active Todos and pinned attachments exempt from automatic cleanup; collapsible pinned group and long-press drag-to-reorder within pinned or unpinned items; inline text editing; image gallery with swipe and double-tap/click zoom lightbox.
- **Storage & per-space policies**: click the topbar storage counter to open a storage popover with attachment count/byte breakdown, the six largest attachment cards with inline delete, one-click purge of expirable attachments, per-space retention controls (`7d` / `30d` / `90d` / Permanent, with an option to sync existing temporary attachments), per-item expiry actions with 2-click confirmation (`Extend`, `Permanent`, reversible `Reset`), optional per-space storage quotas, one-time host invite links, and reversible suspension/enabling of dynamic spaces.
- **Persistent temporary shares**: SQLite-backed read-only links that survive restarts, 10-minute / 1-hour / 24-hour TTL presets, offline SVG QR codes, and one-click revocation.
- **Privacy, themes & bilingual UI**: single-password session with rolling renewal or fixed expiry, optional Bearer API token, rate-limited login, same-origin checks on state-changing routes, SVG and other non-raster files forced to sandboxed downloads, light / dark / system theme toggle, and `zh-CN` / `en` auto-detection with a manual switch.

## Quick Start

### Docker Compose

Requires Docker Engine with the Compose plugin.

```bash
git clone https://github.com/Fl4tsnark/Tooko.git && cd Tooko
cp .env.example .env
# Edit .env and set TOOKO_PASSWORD.
docker compose up -d --build
```

Open `http://localhost:8080` or the port configured by `TOOKO_PORT`.

### Local Go Binary

Requires Go 1.24 or newer.

```bash
CGO_ENABLED=0 go build -o tooko ./cmd/tooko
TOOKO_PASSWORD='change-me-to-a-strong-password' ./tooko
```

Open `http://localhost:8080`. Local data defaults to `./data`.

## Environment Variables

| Variable | Default | Description |
| :--- | :--- | :--- |
| `TOOKO_PASSWORD` | empty | Web login password. Required by `docker-compose.yml`; an empty value disables web authentication. Changing it invalidates existing browser sessions. |
| `TOOKO_API_TOKEN` | empty | Optional token for `Authorization: Bearer <token>` access from CLI tools and automation. |
| `TOOKO_SPACES` | empty | Optional JSON array of extra isolated spaces (for example `[{"id":"work","password":"work-password","fileRetentionDays":30,"maxStorageMB":2048}]`). Requires `TOOKO_PASSWORD` for the `default` space; each space needs a distinct `id` and `password`, plus optional `apiToken`, `fileRetentionDays`, and `maxStorageMB` overrides. |
| `TOOKO_PORT` | `8080` | HTTP listen port and the host port published by Compose. |
| `TOOKO_DATA_DIR` | `./data` | Directory for SQLite, uploads, and `.secret`. The container image sets this to `/data`. |
| `TOOKO_FILE_RETENTION_DAYS` | `7` | Automatic cleanup age for images and files. `0` disables cleanup. Text is always retained; pinned items and incomplete Todos are skipped. |
| `TOOKO_MAX_UPLOAD_MB` | `256` | Per-file upload limit in MB. |
| `TOOKO_MAX_BATCH_MB` | `TOOKO_MAX_UPLOAD_MB × 4` | Per-request total upload limit in MB. Must be at least `TOOKO_MAX_UPLOAD_MB` when both are non-zero; `0` disables the batch limit. |
| `TOOKO_MAX_STORAGE_MB` | `0` | Default per-space storage quota in MB. `0` means unlimited; override per space with `maxStorageMB` in `TOOKO_SPACES`. |
| `TOOKO_SESSION_DAYS` | `0` | `0` makes the server-side session non-expiring and uses a rolling 400-day browser cookie; a positive integer sets a fixed session lifetime in days. |
| `TOOKO_TRUST_PROXY` | `false` | Trust `X-Forwarded-For`, `X-Forwarded-Proto`, and `X-Real-IP` for client IP and HTTPS detection. Set `true` only behind a trusted Caddy/Nginx/Traefik reverse proxy. |

`TZ` in `.env.example` only sets the container time zone and is not read by the Go configuration loader.

## Multi-Space Isolation

Set `TOOKO_SPACES` to a JSON array to run multiple logically isolated spaces on one instance. `TOOKO_PASSWORD` (and optional `TOOKO_API_TOKEN`) always configures the `default` space. Each additional entry needs a unique `id`, its own distinct `password`, and may include an `apiToken`:

```bash
TOOKO_PASSWORD='default-password'
TOOKO_SPACES='[{"id":"work","password":"work-password","apiToken":"optional-work-token","fileRetentionDays":30,"maxStorageMB":2048}]'
```

`TOOKO_SPACES` continues to work alongside dynamic spaces created at runtime from admin invite links.

- **Login and UI**: Sign in with the space's password; there is no space picker. In multi-space mode, the topbar shows a subtle `· <space>` indicator, and each space keeps its own composer draft.
- **Dynamic spaces & invite links**: In addition to static `TOOKO_SPACES` entries, the host (`default` space) can open the storage popover and click `+ Invite` to create one-time invite links (`/join/<token>`). Each invite optionally suggests a space ID and carries a file-retention default plus a 1-hour / 24-hour / 7-day TTL. Recipients open the link, choose a space ID and password, and enter their new space. Dynamic credentials are stored as PBKDF2-SHA256 hashes with per-space salts; zero plaintext passwords are stored. Active invites can be listed and revoked in the same popover.
- **Reversible suspension**: The host (`default` space) can suspend or re-enable dynamic spaces from the storage popover with 2-click confirmation. Suspending disconnects active sessions and blocks new logins for that space while keeping its data intact.
- **Per-space policy overrides**: `fileRetentionDays` and `maxStorageMB` can be set on any entry in `TOOKO_SPACES`; omitted or `null` values inherit the global defaults. Every space can also change its own retention period at runtime (`PATCH /api/storage/policy`, `7d` / `30d` / `90d` / permanent, optionally applying it to existing temporary attachments); changes are stored in SQLite `space_policies` and survive restarts. The host can adjust any space's retention or optional storage quota.
- **Storage popover & per-item expiry**: click the topbar storage counter to inspect bytes, the largest attachments, and expirable items. Every space independently manages its own retention period (`7d` / `30d` / `90d` / permanent) and can optionally sync the new default to existing temporary attachments. Per-item expiry actions require a second inline confirmation (`Confirm`, auto-resetting after 3 seconds): temporary attachments can be extended by 7 or 30 days, kept permanently, or reset to the space default when extended beyond it; permanent attachments can be reset to the space default. The host (`default` space) additionally sees the collapsible spaces section for one-time invites, quotas, and suspension.
- **Sessions and removal**: Rotating a space's password invalidates sessions for that space only. Suspending a dynamic space blocks access until it is re-enabled. Removing a space from `TOOKO_SPACES` blocks access to it; its existing data is not deleted automatically.
- **Security boundary**: Multi-space provides logical isolation on a shared instance. On-disk storage (`tooko.db` and `files/`) is unencrypted and readable by the server administrator, and shared browser profiles or devices are not separate security boundaries.
- **Downgrades**: Do not downgrade a database containing active multi-space data to an older unscoped binary.

## Reverse Proxy & HTTPS

Tooko serves HTTP. Terminate TLS at a reverse proxy and forward both HTTP and WebSocket traffic. Set `TOOKO_TRUST_PROXY=true` only when requests reach Tooko exclusively through a trusted proxy.

Caddy:

```caddyfile
tooko.example.com {
    encode gzip
    reverse_proxy 127.0.0.1:8080
}
```

Caddy handles certificates and WebSocket upgrades automatically. If the proxy runs in the same Docker network, proxy to `tooko:8080` instead.

Nginx:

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

Size `client_max_body_size` for the full batch limit, not just a single file: the default batch is `4 × 256 MB = 1024 MB`, so `1100m` leaves room for multipart overhead. If you change `TOOKO_MAX_BATCH_MB`, match it; with `TOOKO_MAX_BATCH_MB=0` (unlimited batches), allow up to `32 × TOOKO_MAX_UPLOAD_MB` plus overhead.

## API & Automation

Set the base URL and API token:

```bash
export TOOKO_URL="https://tooko.example.com"
export TOOKO_TOKEN="replace-with-your-api-token"
```

Send text:

```bash
curl -sS -X POST "$TOOKO_URL/api/messages/text" \
  -H "Authorization: Bearer $TOOKO_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"content":"hello from curl"}'
```

Create a Todo:

```bash
curl -sS -X POST "$TOOKO_URL/api/messages/text" \
  -H "Authorization: Bearer $TOOKO_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"content":"Ship the release","isTodo":true}'
```

Upload a file with a remark:

```bash
curl -sS -X POST "$TOOKO_URL/api/messages/upload" \
  -H "Authorization: Bearer $TOOKO_TOKEN" \
  -F "file=@./report.pdf" \
  -F "content=Quarterly report"
```

Add `-F "isTodo=1"` to upload the attachment as a Todo. For existing items, `PATCH /api/messages/{id}` accepts `content`, `pinned`, `isTodo`, and `completed`.

Create and revoke temporary shares for item `42`:

```bash
curl -sS -X POST "$TOOKO_URL/api/messages/42/share" \
  -H "Authorization: Bearer $TOOKO_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"ttlMinutes":60}'

# Revoke one share link.
curl -sS -X DELETE "$TOOKO_URL/api/shares/<token>" \
  -H "Authorization: Bearer $TOOKO_TOKEN"

# Revoke every active share for an item.
curl -sS -X DELETE "$TOOKO_URL/api/messages/42/shares" \
  -H "Authorization: Bearer $TOOKO_TOKEN"
```

Share TTLs are capped at 1440 minutes. The create response includes `token`, `url`, and `expiresAt`.

### Apple Shortcuts

Use **Get Contents of URL** with method `POST`, URL `https://tooko.example.com/api/messages/text`, header `Authorization: Bearer <token>`, and a JSON body containing `content` and optional `isTodo`. For attachments, use a Form request body with a `file` field and optional `content` remark. Keep the API token inside the shortcut and avoid sharing the shortcut with untrusted people.

## Data, Backup & Upgrades

Compose mounts `./data` to `/data`. It contains:

- `tooko.db`: SQLite database for messages, Todos, shares, per-space policy overrides, and metadata.
- `files/`: uploaded images and files.
- `.secret`: generated HMAC key for session cookies.

Stop the container before backing up `./data` so SQLite and its WAL files are consistent:

```bash
docker compose stop
tar -czf tooko-backup.tar.gz ./data
docker compose start
```

To upgrade, update the source and rebuild:

```bash
git pull
docker compose up -d --build
```

Automatic idempotent database migrations run at startup. Back up `./data` before upgrading. Changing `TOOKO_PASSWORD` invalidates existing browser sessions.

## Development & Testing

```bash
node --check web/static/*.js
go test -v ./...
go vet ./...
```

## License

MIT. See [LICENSE](LICENSE).
