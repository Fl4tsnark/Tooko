# Tooko

简体中文 | [English](README.en.md)

自托管的跨设备文本、图片与文件速传工具，支持将任意条目转为待办。以单一静态 Go 二进制交付，内置 SQLite 与原生 HTML/CSS/JS PWA，常见运行内存约 10 MB。

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/preview-dark.png">
  <source media="(prefers-color-scheme: light)" srcset="docs/preview-light.png">
  <img alt="Tooko 界面预览" src="docs/preview-light.png">
</picture>

## 功能

- **多端实时同步**：基于 WebSocket 实时推送，切回前台自动补同步，断线时轮询兜底，更新局部条目不闪烁。
- **快捷收件**：支持全局 `Ctrl+V` 粘贴、拖拽上传、附件暂存与失败重试、多附件混排卡片（带可选备注），以及 PWA 系统分享接入。
- **待办与整理**：文本、图片、文件均可直接转为待办（带备注的附件待办以备注为主显示）；支持行内编辑、置顶区折叠、长按拖拽排序与图片缩放灯箱。
- **临时分享**：只读短链持久化在 SQLite，重启不失效，内置 10 分钟 / 1 小时 / 24 小时预设、离线 SVG 二维码与一键撤销。
- **空间与存储管理**：支持多空间隔离、一次性邀请链接、存储用量统计与自定义保留周期（详见下方「多空间与存储策略」）。
- **隐私与界面**：单密码会话、可选 Bearer API Token、登录限流与写接口同源校验；SVG 等非位图文件强制沙箱下载；支持浅色 / 深色 / 跟随系统主题与中英文切换。

## 快速开始

### Docker Compose

需要 Docker Engine 与 Compose 插件：

```bash
git clone https://github.com/Fl4tsnark/Tooko.git && cd Tooko
cp .env.example .env
# 编辑 .env，设置 TOOKO_PASSWORD
docker compose up -d --build
```

访问 `http://localhost:8080`（或 `.env` 中 `TOOKO_PORT` 指定的端口）。

### 本地 Go 二进制

需要 Go 1.24 或更高版本：

```bash
CGO_ENABLED=0 go build -o tooko ./cmd/tooko
TOOKO_PASSWORD='change-me-to-a-strong-password' ./tooko
```

默认监听 `http://localhost:8080`，数据存放在 `./data`。

<details>
<summary>反向代理配置示例（Caddy / Nginx）</summary>

Caddy（自动签发证书并转发 WebSocket；同一 Docker 网络内可将目标改为 `tooko:8080`）：

```caddyfile
tooko.example.com {
    encode gzip
    reverse_proxy 127.0.0.1:8080
}
```

Nginx（`client_max_body_size` 按整批上传上限预留，默认 `4 × 256 MB = 1024 MB`，建议设 `1100m`；若将 `TOOKO_MAX_BATCH_MB` 设为 `0`，按 `32 × TOOKO_MAX_UPLOAD_MB` 加余量设置）：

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
<summary>HTTP API 与快捷指令示例</summary>

```bash
export TOOKO_URL="https://tooko.example.com"
export TOOKO_TOKEN="replace-with-your-api-token"

# 发送文本 / 待办
curl -sS -X POST "$TOOKO_URL/api/messages/text" \
  -H "Authorization: Bearer $TOOKO_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"content":"发布新版本","isTodo":true}'

# 上传附件（可选 content 备注、isTodo=1）
curl -sS -X POST "$TOOKO_URL/api/messages/upload" \
  -H "Authorization: Bearer $TOOKO_TOKEN" \
  -F "file=@./report.pdf" \
  -F "content=季度报告"

# 更新已有条目（content / pinned / isTodo / completed）
curl -sS -X PATCH "$TOOKO_URL/api/messages/42" \
  -H "Authorization: Bearer $TOOKO_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"pinned":true}'

# 创建 / 撤销临时分享（ttlMinutes 上限 1440）
curl -sS -X POST "$TOOKO_URL/api/messages/42/share" \
  -H "Authorization: Bearer $TOOKO_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"ttlMinutes":60}'
curl -sS -X DELETE "$TOOKO_URL/api/shares/<token>" \
  -H "Authorization: Bearer $TOOKO_TOKEN"
curl -sS -X DELETE "$TOOKO_URL/api/messages/42/shares" \
  -H "Authorization: Bearer $TOOKO_TOKEN"
```

Apple 快捷指令：使用「获取 URL 内容」，方法选 `POST`，请求头加 `Authorization: Bearer <token>`；发文本用 JSON 请求体（`content`、`isTodo`），传附件用表单请求体（`file`、`content`）。

</details>

## 常用环境变量

| 变量 | 默认值 | 说明 |
| :--- | :--- | :--- |
| `TOOKO_PASSWORD` | 空 | 网页登录密码（`default` 空间）；留空会关闭网页鉴权，修改后旧会话立即失效 |
| `TOOKO_API_TOKEN` | 空 | 可选，用于 CLI 与自动化的 `Authorization: Bearer <token>` 令牌 |
| `TOOKO_SPACES` | 空 | 可选，额外隔离空间的 JSON 数组（见下方示例） |
| `TOOKO_PORT` | `8080` | HTTP 监听端口及 Compose 映射端口 |
| `TOOKO_DATA_DIR` | `./data` | SQLite、上传文件与 `.secret` 存储目录（容器内固定为 `/data`） |
| `TOOKO_FILE_RETENTION_DAYS` | `7` | 附件自动清理天数，`0` 为永久保留；文本、置顶项与未完成待办跳过清理 |
| `TOOKO_MAX_UPLOAD_MB` | `256` | 单文件上传上限（MB） |
| `TOOKO_MAX_BATCH_MB` | `单文件 × 4` | 单次请求总上传上限（MB）；`0` 表示不限制单次总大小 |
| `TOOKO_MAX_STORAGE_MB` | `0` | 单空间默认容量上限（MB），`0` 表示不限制 |
| `TOOKO_SESSION_DAYS` | `0` | `0` 为服务端永不过期 + 400 天滚动 Cookie；正整数为固定会话天数 |
| `TOOKO_TRUST_PROXY` | `false` | 信任代理转发头识别客户端 IP 与 HTTPS；仅在可信反代后设为 `true` |

`.env.example` 中的 `TZ` 仅用于设置容器时区。

## 多空间与存储策略

在同一实例上可同时使用环境变量配置的静态空间，以及运行时生成的动态空间。`TOOKO_PASSWORD` 始终对应宿主空间 `default`：

```bash
TOOKO_PASSWORD='default-password'
TOOKO_SPACES='[{"id":"work","password":"work-password","apiToken":"optional-token","fileRetentionDays":30,"maxStorageMB":2048}]'
```

- **无感登录与隔离**：登录页直接输入对应空间密码进入，不暴露空间列表；多空间模式下顶栏显示 `· <space>` 标识，各空间草稿、消息、分享与统计相互隔离。修改某空间密码仅令该空间会话失效。
- **一次性邀请与动态空间**：宿主（`default` 空间）可在存储弹层点击 `+ 邀请` 生成一次性链接（`/join/<token>`），支持建议空间 ID、默认保留天数与有效期（1 小时 / 24 小时 / 7 天），可随时撤销。受邀者自行设定空间名与密码；密码以独立盐值 PBKDF2-SHA256 哈希保存，不存明文。
- **可逆停用**：宿主可在存储弹层中二次确认停用或重新启用动态空间；停用会立即断开其会话并阻断登录与公开分享，同时保留已有数据。从 `TOOKO_SPACES` 移除空间同样仅阻断访问，不自动删数据。
- **存储弹层与保留策略**：点击顶栏存储用量可查看图片/文件与保留/临时构成、最大 6 个附件（支持行内删除）并一键清理可过期附件。每个空间均可独立调整保留周期（`7 天` / `30 天` / `90 天` / 永久，可选同步更新现有临时附件）持久化到 SQLite；单项附件可在详情栏通过二次确认延长 7 天 / 30 天、设为永久或恢复空间默认。宿主可调整任意空间的保留周期与容量上限。

## 说明与限制

- **仅提供 HTTP**：服务本身不处理 TLS，公网部署请放在 Caddy / Nginx / Traefik 等反向代理之后启用 HTTPS，并在确认仅经由可信代理访问时再开启 `TOOKO_TRUST_PROXY=true`。
- **磁盘明文存储**：`data/tooko.db` 与 `data/files/` 未做静态加密，服务器管理员可直接读取文件内容。
- **逻辑隔离边界**：多空间用于在共享实例上隔离不同场景或亲友数据，不等同于强多租户加密隔离；共用浏览器配置或设备不构成独立安全边界。
- **单实例架构**：依赖本地 SQLite 与本地文件目录，不支持多节点集群；不要将已含多空间数据的数据库降级到不支持多空间的旧版本。

## 备份、升级与开发

数据卷 `./data` 包含 `tooko.db`、`files/` 与会话密钥 `.secret`。备份前先停止容器以保证 SQLite WAL 一致性：

```bash
docker compose stop && tar -czf tooko-backup.tar.gz ./data && docker compose start
```

升级（启动时自动执行幂等数据库迁移，建议先备份 `./data`）：

```bash
git pull && docker compose up -d --build
```

本地检查与测试：

```bash
node --check web/static/*.js
go vet ./...
go test -count=1 ./...
```

## 许可证

MIT，详见 [LICENSE](LICENSE)。
