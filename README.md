# Tooko

简体中文 | [English](README.en.md)

Tooko 是一个自托管的跨设备文本、图片与文件速传工具，支持正交待办模式。它以单一静态 Go 二进制交付，使用 SQLite 与内嵌原生 HTML/CSS/JS PWA，常见场景下内存占用约 10 MB。

## 功能特性

- **多端实时同步**：WebSocket 增量更新、应用层 `ping`/`pong` 心跳、在 `visibilitychange`/`pageshow`/`focus`/`online` 时执行唤醒增量 Diff、断线后 5 秒回退轮询，以及基于键的 DOM 增量协调，避免列表闪烁。
- **顺手收件**：全局 `Ctrl+V` 粘贴、拖拽上传、带失败重试恢复的附件暂存队列、多附件卡片（图片与文件可混排并带可选备注）、快捷发送待办（`Alt+Enter` 或待办按钮），以及 PWA Web Share Target 支持。
- **正交待办与整理**：文本、图片、文件均可转为待办且保留原类型；带备注的附件待办以备注为主内容；未完成待办与置顶附件免自动清理；支持置顶区折叠、置顶/非置顶分区内长按拖拽排序与文本行内编辑；图片画廊支持滑动切换与双击/双点缩放灯箱。
- **存储与空间策略**：点击顶栏存储用量可打开存储弹层，查看附件数量/字节构成、最大 6 个附件卡片（支持行内删除）、一键清理可过期附件；每个空间均可自行切换保留周期（`7 天` / `30 天` / `90 天` / 永久，可选同步更新现有临时附件），并调整单项保留时间（延长 / 永久保留 / 可逆恢复默认，均带二次确认）；同时支持可选按空间容量上限、一次性宿主邀请链接与动态空间停用/启用。
- **持久临时分享**：SQLite 持久化的只读分享链接，重启后仍有效；10 分钟 / 1 小时 / 24 小时 TTL 预设；离线生成 SVG 二维码；一键撤销。
- **隐私、主题与双语界面**：单密码会话，支持滚动续期或固定有效期；可选 Bearer API Token；登录限流与写接口同源校验；SVG 等非位图文件强制以沙箱方式下载；支持浅色 / 深色 / 跟随系统三态主题，自动检测 `zh-CN` / `en` 并支持手动切换。

## 快速开始

### Docker Compose

需要 Docker Engine 与 Compose 插件。

```bash
git clone https://github.com/Fl4tsnark/Tooko.git && cd Tooko
cp .env.example .env
# 编辑 .env，设置 TOOKO_PASSWORD。
docker compose up -d --build
```

访问 `http://localhost:8080`，或 `.env` 中 `TOOKO_PORT` 指定的端口。

### 本地 Go 二进制

需要 Go 1.24 或更高版本。

```bash
CGO_ENABLED=0 go build -o tooko ./cmd/tooko
TOOKO_PASSWORD='change-me-to-a-strong-password' ./tooko
```

访问 `http://localhost:8080`。本地数据默认存放在 `./data`。

## 环境变量

| 变量 | 默认值 | 说明 |
| :--- | :--- | :--- |
| `TOOKO_PASSWORD` | 空 | 网页登录密码；`docker-compose.yml` 会强制要求设置。留空会关闭网页鉴权。修改后现有浏览器会话立即失效。 |
| `TOOKO_API_TOKEN` | 空 | 可选。用于 CLI 与自动化访问的 `Authorization: Bearer <token>` 令牌。 |
| `TOOKO_SPACES` | 空 | 可选。额外隔离空间的 JSON 数组（例如 `[{"id":"work","password":"work-password","fileRetentionDays":30,"maxStorageMB":2048}]`）。需同时设置 `default` 空间的 `TOOKO_PASSWORD`；每个空间必须有唯一的 `id` 与互不相同的 `password`，并可选设置 `apiToken`、`fileRetentionDays` 与 `maxStorageMB`。 |
| `TOOKO_PORT` | `8080` | HTTP 监听端口，也是 Compose 映射到宿主机的端口。 |
| `TOOKO_DATA_DIR` | `./data` | SQLite、上传文件与 `.secret` 的存放目录。容器镜像将其设为 `/data`。 |
| `TOOKO_FILE_RETENTION_DAYS` | `7` | 图片与文件的自动清理天数。`0` 为不清理。文本永久保留；置顶项与未完成待办跳过清理。 |
| `TOOKO_MAX_UPLOAD_MB` | `256` | 单文件上传上限（MB）。 |
| `TOOKO_MAX_BATCH_MB` | `TOOKO_MAX_UPLOAD_MB × 4` | 单次请求总上传上限（MB）。两项均非零时必须不小于 `TOOKO_MAX_UPLOAD_MB`；`0` 表示不限制单次总大小。 |
| `TOOKO_MAX_STORAGE_MB` | `0` | 每个空间的默认存储容量上限（MB）。`0` 表示不限制；可在 `TOOKO_SPACES` 中用 `maxStorageMB` 按空间覆盖。 |
| `TOOKO_SESSION_DAYS` | `0` | `0` 表示服务端会话永不过期，并使用 400 天滚动浏览器 Cookie；正整数表示固定会话有效期天数。 |
| `TOOKO_TRUST_PROXY` | `false` | 是否信任 `X-Forwarded-For`、`X-Forwarded-Proto` 与 `X-Real-IP`，用于识别客户端 IP 与 HTTPS。仅在位于可信的 Caddy/Nginx/Traefik 反向代理之后时设为 `true`。 |

`.env.example` 中的 `TZ` 仅用于设置容器时区，不由 Go 配置加载器读取。

## 多空间隔离

将 `TOOKO_SPACES` 设为 JSON 数组，即可在同一实例上运行多个逻辑隔离的空间。`TOOKO_PASSWORD`（及可选的 `TOOKO_API_TOKEN`）始终对应 `default` 空间；每个额外空间需要唯一的 `id`、独立的 `password`，并可按需提供 `apiToken`：

```bash
TOOKO_PASSWORD='default-password'
TOOKO_SPACES='[{"id":"work","password":"work-password","apiToken":"optional-work-token","fileRetentionDays":30,"maxStorageMB":2048}]'
```

`TOOKO_SPACES` 环境变量配置与运行时创建的动态空间可同时使用。

- **登录与界面**：直接输入空间密码登录，登录页不提供空间选择器。多空间模式下，顶栏仅显示如 `· work` 的轻量空间指示，且每个空间独立保存发送框草稿。
- **动态空间与邀请链接**：除环境变量 `TOOKO_SPACES` 预先配置的空间外，宿主（`default` 空间）还可在存储弹层点击 `+ 邀请` 生成一次性邀请链接（`/join/<token>`），可选填建议空间 ID、默认文件保留天数与有效期（1 小时 / 24 小时 / 7 天）。受邀者打开链接后设置空间名与密码即可创建并进入新空间。动态空间密码仅以带独立盐值的 PBKDF2-SHA256 哈希保存，不存储任何明文；有效邀请可在弹层内查看并撤销。
- **可逆停用**：宿主（`default` 空间）可在存储弹层中通过二次确认停用或重新启用动态空间。停用会断开该空间的活跃会话并阻止新登录，但保留其全部消息与文件。
- **按空间覆盖策略**：可在 `TOOKO_SPACES` 的任意条目上设置 `fileRetentionDays` 与 `maxStorageMB`，省略或 `null` 时继承全局默认值。每个空间也可在运行时独立修改自己的保留周期（`PATCH /api/storage/policy`，`7 天` / `30 天` / `90 天` / 永久，可选同步更新现有临时附件），修改持久化在 SQLite `space_policies` 中，重启后仍保留；宿主可调整任意空间的保留周期或可选容量上限。
- **存储弹层与单项保留**：点击顶栏存储用量可查看字节构成、最大附件与可清理项。每个空间均可独立管理自己的保留周期（`7 天` / `30 天` / `90 天` / 永久），并可选择是否同步更新现有临时附件。单项保留操作均需二次点击确认（3 秒后自动恢复）：临时附件可延长 7 天 / 30 天、设为永久保留，或在超出空间默认周期时恢复默认；永久附件可恢复为空间默认周期。宿主（`default` 空间）还会看到可折叠的空间管理区，用于一次性邀请、容量上限与空间停用。
- **会话与移除**：修改某个空间的密码只会令该空间的会话失效；停用动态空间会阻止访问直至重新启用；从 `TOOKO_SPACES` 移除空间会阻止访问，但不会自动删除其已有数据。
- **安全边界**：多空间只是共享实例上的逻辑隔离。磁盘上的 `tooko.db` 与 `files/` 未加密，服务器管理员仍可直接读取；共用浏览器配置或设备也不构成独立的安全边界。
- **降级注意**：请勿将包含多空间数据的数据库降级到不支持空间隔离的旧版二进制程序。

## 反向代理与 HTTPS

Tooko 本身只提供 HTTP。请在反向代理上终止 TLS，并同时转发普通 HTTP 与 WebSocket 流量。仅在请求只经由可信代理进入 Tooko 时，将 `TOOKO_TRUST_PROXY` 设为 `true`。

Caddy：

```caddyfile
tooko.example.com {
    encode gzip
    reverse_proxy 127.0.0.1:8080
}
```

Caddy 会自动处理证书与 WebSocket 升级。如果代理与 Tooko 位于同一 Docker 网络，可改为代理到 `tooko:8080`。

Nginx：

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

`client_max_body_size` 应按单次总上传上限设置，而不只是单个文件：默认批量为 `4 × 256 MB = 1024 MB`，因此可设为 `1100m` 以留出 multipart 开销。调整 `TOOKO_MAX_BATCH_MB` 时请同步修改；若设为 `0`（不限制单次总大小），需按最大批量 `32 × TOOKO_MAX_UPLOAD_MB` 加开销留足空间。

## API 与自动化

设置基础地址与 API Token：

```bash
export TOOKO_URL="https://tooko.example.com"
export TOOKO_TOKEN="replace-with-your-api-token"
```

发送文本：

```bash
curl -sS -X POST "$TOOKO_URL/api/messages/text" \
  -H "Authorization: Bearer $TOOKO_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"content":"hello from curl"}'
```

创建待办：

```bash
curl -sS -X POST "$TOOKO_URL/api/messages/text" \
  -H "Authorization: Bearer $TOOKO_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"content":"发布新版本","isTodo":true}'
```

上传带备注的文件：

```bash
curl -sS -X POST "$TOOKO_URL/api/messages/upload" \
  -H "Authorization: Bearer $TOOKO_TOKEN" \
  -F "file=@./report.pdf" \
  -F "content=季度报告"
```

增加 `-F "isTodo=1"` 可将附件上传为待办。对于已有条目，`PATCH /api/messages/{id}` 支持更新 `content`、`pinned`、`isTodo` 与 `completed`。

为条目 `42` 创建与撤销临时分享：

```bash
curl -sS -X POST "$TOOKO_URL/api/messages/42/share" \
  -H "Authorization: Bearer $TOOKO_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"ttlMinutes":60}'

# 撤销单个分享链接。
curl -sS -X DELETE "$TOOKO_URL/api/shares/<token>" \
  -H "Authorization: Bearer $TOOKO_TOKEN"

# 撤销某个条目的全部有效分享。
curl -sS -X DELETE "$TOOKO_URL/api/messages/42/shares" \
  -H "Authorization: Bearer $TOOKO_TOKEN"
```

分享 TTL 上限为 1440 分钟。创建响应包含 `token`、`url` 与 `expiresAt`。

### Apple 快捷指令

在“快捷指令”中使用“获取 URL 内容”：方法设为 `POST`，URL 填 `https://tooko.example.com/api/messages/text`，请求头添加 `Authorization: Bearer <token>`，请求体选择 JSON，包含 `content` 与可选的 `isTodo`。上传附件时改用 Form 请求体，字段为 `file` 和可选的 `content` 备注。API Token 仅保存在快捷指令中，避免将快捷指令分享给不可信的人。

## 数据、备份与升级

Compose 将 `./data` 挂载到容器内的 `/data`，其中包含：

- `tooko.db`：SQLite 数据库，保存消息、待办、分享、空间策略覆盖与元数据。
- `files/`：上传的图片与文件。
- `.secret`：自动生成的会话 Cookie HMAC 密钥。

备份前请停止容器，以确保 SQLite 与 WAL 文件处于一致状态：

```bash
docker compose stop
tar -czf tooko-backup.tar.gz ./data
docker compose start
```

升级时更新源码并重新构建：

```bash
git pull
docker compose up -d --build
```

启动时会自动执行幂等数据库迁移。升级前请先备份 `./data`。修改 `TOOKO_PASSWORD` 会使现有浏览器会话失效。

## 开发与测试

```bash
node --check web/static/*.js
go test -v ./...
go vet ./...
```

## 许可证

MIT，详见 [LICENSE](LICENSE)。
