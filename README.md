# Auralis (`v1.0.0`)

一个受 **Apple Music** 风格启发的自托管、跨平台个人音乐服务器与全端播放器。支持 **本地音乐目录 + 标准 WebDAV（适配 Alist / OpenList）+ 纯 Go SQLite FTS5 + FFmpeg 实时转码 + OpenSubsonic 完整扩展 + 多端 WebSocket Connect + Flutter 跨平台客户端**，单容器即可部署运行。

---

## 核心特性

- **可选 LX 音乐源**：在「音源与设置」导入 LX Music 自定义源 JS 脚本，可在搜索页出现「在线音源 · LX」区并按源声明选音质播放/下载（`docs/LX_SOURCE.md`）。
- **多音源统一管理**：扫描本地音乐目录（`.mp3` / `.flac` / `.m4a` / `.wav` / `.ogg` / `.aac` / `.opus`）及标准 WebDAV 音源（Alist、OpenList、Nextcloud 等）。
- **双引擎存储（SQLite FTS5 / JSON）**：默认采用纯 Go `modernc.org/sqlite`（WAL 模式 + `CGO_ENABLED=0` 零 C 依赖 + FTS5 全文检索），首次启动自动迁移旧 JSON 数据，也可通过 `STORE_DRIVER=json` 切换。
- **内嵌标签、内嵌封面与歌词刮削**：纯 Go 解析 MP3（ID3v2.3/2.4 `APIC`/`TXXX` ReplayGain）、FLAC（`STREAMINFO`/`VORBIS_COMMENT`/`PICTURE`）与 MP4/M4A（`mvhd`/`ilst`/`covr`）；本地无 `.lrc` 时支持通过可插拔刮削器（默认 LrcLib）自动获取并缓存歌词。
- **HTTP Range 直通与 FFmpeg 实时转码**：原音质直出支持 `206 Partial Content` 分片拖拽；弱网下支持 `/api/stream/{id}?format=opus|mp3&maxBitRate=128|192|320` 与 `/rest/stream.view` 实时转码。
- **桌面级 Now Playing 视图**：桌面端默认常驻右侧「正在播放 / 歌词 / 队列」三标签栏，含艺人卡片、下一首预览与空态引导；首次打开提供 4 步欢迎导览（`docs/EXPERIENCE_UPGRADE.md`）。
- **高阶播放体验与 Connect 多端协同**：Web 端内置双 `<audio>` 无缝切歌（Gapless）、`0–8s` 淡入淡出（Crossfade）、Web Audio API ReplayGain 响度均衡、离线缓存配额管理（Cache Storage + Service Worker）以及基于 `/api/ws/connect` 的多设备发现与播放接管。
- **智能歌单与多用户 RBAC**：自动记录播放历史（兼容 `scrobble.view`），生成「今日推荐」「最近常听」「最近播放」「我的收藏」四大智能歌单；支持 `admin` / `listener` 角色权限隔离。
- **OpenSubsonic 全功能兼容与 Flutter 客户端**：提供完整 `/rest/` 扩展端点，既可接入 Feishin、Symfonium、Substreamer、Amperfy，也内置跨平台 Flutter 客户端源码（`client_flutter/`）。

---

## 安全提示（部署前请阅读）

- 默认管理员账号为 `admin / openmusic`，**公网部署前务必**在 `.env` 中修改 `ADMIN_USER` 与 `ADMIN_PASSWORD`（启动日志会给出提醒）。
- `API_AUTH_ENABLED` 默认 `false`，即 REST API 对本地网络开放；多人使用或公网访问请设为 `true`（启用 HTTP Basic Auth，且 `admin` 角色权限用于管理操作），并收紧 `ALLOWED_ORIGINS`（默认 `*`）。
- 建议将服务置于 Caddy / Nginx 等反向代理并启用 HTTPS；`/media` 等挂载目录建议只读挂载。
- 详细威胁模型与建议见 `docs/ARCHITECTURE.md` 第 7 节。

---

## 快速开始

### 1. 使用 Docker Compose 部署（推荐）

```bash
cp .env.example .env
# 视情况修改 .env 中的端口、存储驱动或管理员密码
mkdir -p music data

# 把本地音乐放入 ./music 目录后启动
docker compose up -d --build
```

启动完成后访问：

- **Web 播放器**：`http://localhost:8080`
- **健康检查**：`http://localhost:8080/api/health`
- **OpenSubsonic 服务地址**：`http://localhost:8080`（客户端会自动请求 `/rest/*.view`）

### 2. 服务端本地开发与测试（需要 Go 1.22+）

```bash
cd server
go mod tidy
go test -race -v ./...
# 可选：运行 50,000 首曲库 FTS5 检索压测
go test -bench=BenchmarkSQLiteStoreSearch50k -benchmem ./internal/store
go run ./cmd/openmusic
```

### 3. Flutter 跨平台客户端开发与测试（需要 Flutter 3.22+）

```bash
cd client_flutter
flutter pub get
flutter test
flutter run
```

---

## OpenSubsonic 已实现端点

支持 Token + Salt（MD5）与 Plaintext 鉴权，`f=json|xml` 双格式响应：

- 基础与浏览：`ping`, `getLicense`, `getMusicFolders`, `getArtists`, `getArtist`, `getAlbumList2`, `getAlbum`, `getSong`, `search3`, `getOpenSubsonicExtensions`
- 流媒体与封面：`stream`（支持 `format` 与 `maxBitRate` 转码）, `getCoverArt`（同目录封面 -> 内嵌封面 -> SVG 兜底）
- 收藏与歌单：`star`, `unstar`, `getStarred2`, `getPlaylists`, `getPlaylist`, `createPlaylist`, `updatePlaylist`, `deletePlaylist`
- 歌词与统计：`getLyrics`, `getLyricsBySongId`, `scrobble`

---

## 目录结构

```text
openmusic/
├── Dockerfile                  # 多阶段构建（Go 编译 + Alpine + ffmpeg）
├── docker-compose.yml          # 一键部署编排（v1.0.0）
├── .env.example                # 全量环境变量示例
├── README.md                   # 项目文档
├── docs/
│   ├── ARCHITECTURE.md         # Hub-and-Spoke 架构与 API 契约设计
│   └── PLAN.md                 # Phase 1–4 演进路线图（全部完成）
├── server/                     # 纯 Go 后端服务
│   ├── go.mod
│   ├── cmd/openmusic/main.go
│   └── internal/
│       ├── api/                # REST API、Range 流媒体、智能歌单、多用户 RBAC
│       ├── auth/               # OpenSubsonic Token/Salt 与多用户 Basic Auth
│       ├── config/             # 环境变量配置加载
│       ├── connect/            # 纯 Go RFC 6455 WebSocket 多端协同 Hub
│       ├── lyrics/             # 可插拔在线歌词刮削器（LrcLib + 本地缓存）
│       ├── model/              # 核心领域模型
│       ├── opensubsonic/       # OpenSubsonic /rest/ 全量兼容层（json/xml）
│       ├── scanner/            # 本地目录扫描器、MP3/FLAC/MP4 标签与内嵌封面解析
│       ├── store/              # Store 接口、SQLiteStore (FTS5) 与 JSONStore
│       ├── transcode/          # FFmpeg 实时转码流水线
│       └── webdav/             # WebDAV PROPFIND 扫描与 Range/流式代理
├── web/                        # 无构建依赖的 Apple Music 风格 Web UI
│   ├── index.html
│   ├── styles.css
│   ├── manifest.json
│   ├── sw.js
│   └── js/
│       ├── api.js              # REST API 客户端
│       ├── connect.js          # WebSocket 多端连接客户端
│       ├── offline.js          # Cache Storage 离线缓存与配额管理
│       ├── lrc.js              # 同步歌词解析与高亮
│       ├── player.js           # 双缓冲 Gapless / Crossfade / ReplayGain 播放器
│       └── app.js              # 主应用视图与交互
└── client_flutter/             # Flutter 跨平台客户端（iOS/Android/macOS/Windows/Linux）
    ├── pubspec.yaml
    ├── lib/
    │   ├── main.dart
    │   ├── shared/theme/apple_music_theme.dart
    │   ├── core/               # 模型、配置、OpenSubsonic 客户端、离线缓存服务
    │   └── features/           # 登录、曲库/专辑/搜索/歌单、后台播放器、设置
    └── test/subsonic_client_test.dart
```
