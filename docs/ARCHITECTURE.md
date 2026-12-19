# OpenMusic 架构设计文档 (`docs/ARCHITECTURE.md`)

## 1. 总体架构：Hub-and-Spoke

OpenMusic 采用 **Hub-and-Spoke（中心辐射）** 架构，以 Go + Docker 服务端作为唯一的曲库元数据中心、音频流代理网关和 OpenSubsonic 协议适配器，向多种客户端提供一致的播放体验。

```text
                      ┌─────────────────────────────────────────┐
                      │         存储与上游音源层 (Sources)         │
                      │  [本地磁盘 /music]   [WebDAV: Alist/OpenList] │
                      └────────────────────┬────────────────────┘
                                           │ 扫描 / HTTP Range 读取
                      ┌────────────────────▼────────────────────┐
                      │       OpenMusic Hub (Go 1.22 Server)    │
                      │  - Scanner (本地 + WebDAV PROPFIND)      │
                      │  - Store 接口 (MVP: JSONStore, 可换 SQLite)│
                      │  - Range Streaming Proxy                │
                      │  - REST API (/api/*)                    │
                      │  - OpenSubsonic (/rest/* json|xml)      │
                      │  - [Phase 3] FFmpeg 转码 / WS Connect    │
                      └──────┬───────────────────┬──────────────┘
                             │                   │
            ┌────────────────▼──────┐   ┌────────▼────────────────┐
            │   Spoke 1: Web UI     │   │ Spoke 2: 原生/第三方端    │
            │ Apple Music 风格 PWA   │   │ Flutter (macOS/Win/iOS/ │
            │ 同端口静态托管 + LRC    │   │ Android) / Feishin /    │
            │ + Media Session API   │   │ Symfonium / Amperfy     │
            └───────────────────────┘   └─────────────────────────┘
```

### 设计原则

1. **单容器零构建痛点**：MVP 阶段前端采用模块化原生 HTML/CSS/ES6 JS，后端采用纯 Go 标准库（zero third-party Go modules），任何离线/受限环境均可稳定编译与部署。
2. **存储接口解耦**：通过 `store.Store` 接口隔离上层业务与持久化实现。MVP 默认使用线程安全的原子写入 `JSONStore`（`library.json`、`playlists.json`、`sources.json`），后续可无痛替换为纯 Go SQLite（`modernc.org/sqlite`）或 PostgreSQL。
3. **统一流媒体出口**：无论来源是本地文件还是 WebDAV，Web UI 与 OpenSubsonic 客户端均通过统一的流式处理函数输出，确保 `HTTP Range`（`206 Partial Content`）行为一致。
4. **安全默认**：所有管理与配置接口均对敏感字段（WebDAV 密码、OpenSubsonic 密码）进行掩码脱敏，绝不通过 API 明文回显。

---

## 2. 后端模块职责 (`server/internal/`)

| 模块 | 职责 |
| --- | --- |
| `config` | 从环境变量加载端口、数据目录、音乐目录、Web 目录、管理员凭据、CORS 来源等。 |
| `model` | 定义 `Track`、`Album`、`Artist`、`Playlist`、`Source`、`Lyrics`、`ScanResult` 等共享结构体。 |
| `store` | 定义 `Store` 接口并实现 `SQLiteStore`（默认，FTS5 检索 + 自动 JSON 迁移）与 `JSONStore`（原子写入防损坏）、智能歌单统计、歌单 / 收藏 / 播放历史 / 用户管理与凭据脱敏视图。 |
| `scanner` | 递归扫描本地目录支持 `.mp3`/`.flac`/`.m4a`/`.wav`/`.ogg`/`.aac`/`.opus`；提取基础 ID3v2 文本帧或按文件名/目录层级回退解析；自动匹配同目录封面和 `.lrc` 歌词。 |
| `webdav` | 标准 WebDAV 客户端：支持 `PROPFIND`（`Depth: 1`）递归发现音频与 `.lrc`/封面文件；支持 `GET` 流式代理并透传客户端 `Range` 头与上游响应头。 |
| `auth` | 实现 Subsonic / OpenSubsonic 认证（明文 `p`、`enc:` 十六进制编码、`t` + `s` 加盐 MD5 Token，支持 Query / formPost）以及 REST API 的 Basic Auth 多用户鉴权。 |
| `api` | 面向 Web UI 的 REST API 与静态资源托管（含 SPA fallback）。 |
| `opensubsonic` | 面向第三方客户端的 `/rest/` 兼容层，支持 `f=json|xml` 双格式响应与标准 Subsonic 错误码。 |

---

## 3. REST API 契约（Web UI 使用）

基础路径：`/api`

| 方法与路径 | 说明 | 关键参数 / 响应 |
| --- | --- | --- |
| `GET /api/health` | 健康检查 | `{ status, version, trackCount, albumCount, artistCount, sourceCount }` |
| `POST /api/library/scan` | 触发全量扫描（本地 + 已启用 WebDAV） | 返回 `ScanResult`（新增/总数/耗时/错误列表） |
| `GET /api/tracks` | 查询曲目列表 | `?q=`, `?albumId=`, `?artistId=`, `?sourceId=`, `?limit=`, `?offset=` |
| `GET /api/tracks/{id}` | 获取单曲详情 | 返回 `Track` |
| `GET /api/albums` | 专辑列表 | `?q=`, `?artistId=`, `?sort=newest|name|year` |
| `GET /api/albums/{id}` | 专辑详情与曲目 | `{ album, tracks }` |
| `GET /api/artists` | 艺术家列表 | `?q=` |
| `GET /api/artists/{id}` | 艺术家详情与专辑 | `{ artist, albums, tracks }` |
| `GET /api/playlists` | 歌单列表 | 返回 `Playlist[]` |
| `POST /api/playlists` | 创建歌单 | Body: `{ name, description }` |
| `GET /api/playlists/{id}` | 歌单详情与曲目 | `{ playlist, tracks }` |
| `PUT /api/playlists/{id}` | 更新歌单元数据 | Body: `{ name, description }` |
| `DELETE /api/playlists/{id}` | 删除歌单 | `204 No Content` |
| `POST /api/playlists/{id}/tracks` | 添加曲目到歌单 | Body: `{ trackId }` |
| `DELETE /api/playlists/{id}/tracks/{trackId}` | 从歌单移除曲目 | 返回更新后的 `Playlist` |
| `GET /api/sources` | 列出所有音源（密码脱敏） | 返回 `Source[]`（`hasPassword: true`, `password: ""`） |
| `POST /api/sources` | 新增 WebDAV / 本地音源 | Body: `{ name, type, url/path, username, password, enabled }` |
| `PUT /api/sources/{id}` | 修改音源（空密码保留原值） | 同上 |
| `DELETE /api/sources/{id}` | 删除音源及其关联曲目 | `204 No Content` |
| `POST /api/sources/{id}/test` | 测试音源连通性 | `{ ok, message, discoveredFiles }` |
| `GET /api/stream/{id}` | 音频流（支持 `Range`） | `200 OK` 或 `206 Partial Content` |
| `GET /api/lyrics/{id}` | 歌词（原文 + 解析时间轴） | `{ trackId, synced, raw, lines: [{ timeMs, text }] }` |
| `GET /api/cover/{id}` | 封面图片（支持曲目/专辑 ID） | 返回本地/WebDAV 封面或 SVG 占位封面 |
| `GET /api/subsonic/info` | OpenSubsonic 连接信息（脱敏） | `{ serverUrl, username, apiVersion, endpoints }` |
| `POST /api/tracks/{id}/star` / `DELETE` | 收藏 / 取消收藏曲目 | `{ trackId, starred }` |
| `POST /api/tracks/{id}/scrobble` | 上报播放记录 | `{ trackId, recorded }` |
| `GET /api/starred` | 当前用户收藏列表 | `{ tracks, total }` |
| `GET /api/smart-playlists` | 四大智能歌单（今日推荐/最近常听/最近播放/我的收藏） | `{ playlists }` |
| `GET /api/users` / `POST /api/users` / `DELETE /api/users/{username}` | 多用户 RBAC 管理（仅 admin） | `admin` / `listener` |
| `GET /api/connect/devices` | 当前在线的 Connect 设备列表 | `{ devices }` |
| `GET /api/ws/connect` | WebSocket 多端播放协同 Hub | 设备发现 / 状态同步 / 远程控播 |
| `POST /api/library/scan` | 触发扫描（需 admin） | 同 `ScanResult` |

> 当 `API_AUTH_ENABLED=true` 时，除 `/api/health` 外的所有 `/api/*` 端点均需 HTTP Basic Auth（`admin` 角色可执行管理与扫描操作）；`/rest/*` 始终使用 OpenSubsonic 鉴权。

---

## 4. OpenSubsonic 兼容映射

所有端点挂载在 `/rest/` 下，同时支持带 `.view` 与不带 `.view` 后缀（例如 `/rest/ping.view` 与 `/rest/ping`），默认返回 XML（符合 Subsonic 规范），传入 `f=json` 返回 JSON。

| OpenSubsonic 端点 | 映射行为 |
| --- | --- |
| `ping` | 鉴权校验并返回 `status: "ok"` |
| `getLicense` | 返回有效开源许可状态（`valid: true`） |
| `getMusicFolders` | 映射本地默认库与所有已配置 `Source` |
| `getArtists` | 按首字母索引分组返回全部 `Artist` |
| `getArtist` | 返回指定 `Artist` 及其名下 `Album` 列表 |
| `getAlbumList2` | 支持 `type=alphabeticalByName|alphabeticalByArtist|newest|recent|random|byYear`、`size`、`offset` |
| `getAlbum` | 返回专辑详情及 `song[]` |
| `getSong` | 返回单曲元数据 |
| `stream` | 按 `id` 复用 `HTTP Range` 流媒体处理，支持 `format` / `maxBitRate` 实时转码 |
| `getCoverArt` | 按 `id`（兼容 `al-*`、`ar-*`、曲目 ID）输出封面图 |
| `search3` | 同时检索 `artist`、`album`、`song`，支持 `query`、`artistCount`、`albumCount`、`songCount` |
| `star` / `unstar` / `getStarred2` | 收藏 / 取消收藏 / 收藏列表 |
| `getPlaylists` / `getPlaylist` / `createPlaylist` / `updatePlaylist` / `deletePlaylist` | 歌单完整 CRUD |
| `getLyrics` / `getLyricsBySongId` | 歌词查询（本地 `.lrc` / 缓存 / 在线刮削） |
| `scrobble` | 播放上报与历史记录 |
| `getOpenSubsonicExtensions` | 声明 `formPost` 等扩展能力（JSON / XML 双格式） |

### 鉴权方式

支持以下三种 Subsonic 标准参数组合（Query 或表单 POST 均可；用户名匹配 `ADMIN_USER` 或 `/api/users` 创建的多用户账号）：

1. **Token + Salt（推荐）**：`u=<user>&s=<salt>&t=<md5(password + salt)>`
2. **Hex 编码密码**：`u=<user>&p=enc:<hex(password)>`
3. **明文密码**：`u=<user>&p=<password>`

失败返回 Subsonic 标准错误码 `40`（`Wrong username or password`），缺少必填参数返回 `10`，资源不存在返回 `70`。

---

## 5. WebDAV Range 代理设计

为避免浏览器跨域（CORS）问题、凭证暴露及 Alist/OpenList 重定向兼容问题，OpenMusic 服务端承担 WebDAV 代理角色：

1. **目录发现 (`PROPFIND`)**：
   - 发送 `Depth: 1` 请求，解析 `<D:response>` 中的 `<D:href>`、`<D:resourcetype>`、`<D:getcontentlength>`。
   - 对子目录递归遍历，内置最大深度（默认 8）与防循环 visited 集合，避免 Alist 软链/挂载环路导致死循环。
2. **流式传输与 `Range` 透传 (`GET`)**：
   - 收到客户端 `GET /api/stream/{id}` 或 `/rest/stream.view?id={id}` 后，服务端构造发往 WebDAV 的 `GET` 请求。
   - 注入 Basic Auth 请求头（仅在服务端内部使用，永不下发给客户端）。
   - 若客户端带 `Range: bytes=...` 请求头，原样透传给上游。
   - 将上游的 `200` / `206` 状态码、`Content-Type`、`Content-Length`、`Content-Range`、`Accept-Ranges` 透传给客户端，并使用 `io.Copy` 流式转发，避免内存缓冲整首 FLAC。
   - 绑定请求 `r.Context()`，客户端暂停/切歌/断开时立即取消上游连接，释放带宽。

---

## 6. WebSocket Connect 多端协同（已实现）

`/api/ws/connect` 由纯 Go RFC 6455 Hub 驱动（`server/internal/connect/hub.go`）：

- 客户端注册设备 ID、名称与能力（`deviceId`, `name`, `platform`）。
- 服务端维护当前活跃设备与播放状态（`trackId`, `positionMs`, `playing`, `queue`, `volume`）。
- 支持事件：`state_update`、`command_play`、`command_pause`、`command_seek`、`transfer_playback` 等。
- Web 端通过 `web/js/connect.js` 接入，可在多设备间发现与接管播放。

---

## 7. 安全与部署建议

- **反向代理与 TLS**：公网或远程访问务必置于 Nginx / Caddy / Cloudflare Tunnel 之后启用 HTTPS，避免 Subsonic 凭据在明文链路传输。
- **最小权限挂载**：Docker 中将本地音乐目录以只读模式（`./music:/music:ro`）挂载，仅 `./data` 保持可写。
- **密码与环境变量**：生产环境通过 `.env` 或密钥管理服务修改默认 `ADMIN_USER` / `ADMIN_PASSWORD`（默认 `admin/openmusic`），并将 `.env` 加入 `.gitignore`。
- **REST API 鉴权**：`API_AUTH_ENABLED` 默认 `false`（便于本地开箱即用）；暴露到公网或多人使用前请设为 `true`，并限制 `ALLOWED_ORIGINS`。
- **SSRF 防护**：MVP 允许连接内网 Alist/OpenList 地址（如 `192.168.x.x`、`host.docker.internal`），后续多用户部署可增加 URL 白名单开关。
