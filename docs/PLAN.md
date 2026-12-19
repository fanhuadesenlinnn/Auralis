# OpenMusic 分阶段演进路线图 (`docs/PLAN.md`)

> 全阶段（Phase 1 – Phase 4）均已落地完成，版本升级至 **v1.0.0**。

---

## Phase 1：Docker / Go / Web MVP（已完成）

目标：跑通本地目录 + 标准 WebDAV（Alist/OpenList）+ 基础 OpenSubsonic + Apple Music 风格 Web UI。

### 验收清单
- [x] 纯 Go 后端框架（`server/`）
- [x] `Store` 接口与线程安全原子 JSON 持久化实现（`JSONStore`）
- [x] 本地目录扫描器（支持 7 种常见音频格式、基础 ID3v2 / 文件名解析、同目录封面与 `.lrc` 歌词）
- [x] WebDAV `PROPFIND` 扫描与 `HTTP Range` 透传代理
- [x] REST API：健康检查、扫描、曲目/专辑/艺术家、歌单 CRUD、音源管理（密码脱敏）、流媒体、歌词、封面
- [x] 基础 OpenSubsonic `/rest/` 兼容（`json|xml` 双格式 + Token/Salt 鉴权）
- [x] 无构建依赖的 Apple Music 风格 Web UI（深浅主题、毛玻璃侧边栏、队列、同步 `.lrc` 歌词、PWA、`Media Session API`）
- [x] `Dockerfile`（含 `ffmpeg`）、`docker-compose.yml`、`.env.example`

---

## Phase 2：SQLite 持久化与 Flutter 跨平台客户端（已完成）

目标：将曲库索引升级为 SQLite（支撑万级曲目），并构建 macOS / Windows / iOS / Android 原生客户端。

### 后端任务
- [x] 在 `server/internal/store/` 新增 `sqlite_store.go`，实现既有 `Store` 接口（纯 Go `modernc.org/sqlite`，保持 `CGO_ENABLED=0` Docker 构建，开启 WAL 模式）
- [x] 添加 `STORE_DRIVER=json|sqlite` 配置项与首次启动一次性自动迁移（`autoMigrateFromJSON`）
- [x] 增强纯 Go 内嵌音频标签与内嵌封面提取（`server/internal/scanner/tags.go`：ID3v2.3/2.4 `APIC`/`TXXX` ReplayGain、FLAC `STREAMINFO`/`VORBIS_COMMENT`/`PICTURE`、MP4/M4A `mvhd`/`ilst`/`covr`）
- [x] 完善 OpenSubsonic 扩展接口：`getStarred2`, `star`, `unstar`, `getPlaylists`, `getPlaylist`, `createPlaylist`, `updatePlaylist`, `deletePlaylist`, `getLyrics`, `getLyricsBySongId`, `scrobble`

### Flutter 客户端任务 (`client_flutter/`)
- [x] 初始化 Flutter 工程（`pubspec.yaml`、`lib/main.dart`，兼容 iOS / Android / macOS / Windows / Linux）
- [x] 实现 OpenSubsonic HTTP 客户端（`lib/core/network/subsonic_client.dart`，Token + Salt MD5 鉴权、JSON 模式、转码流 URL）
- [x] 集成 `just_audio` + `audio_service` 实现后台播放、锁屏控制、自动 Scrobble 与本地离线优先播放
- [x] 复刻 Apple Music 风格深浅双主题导航、Mini 播放器与全屏同步歌词滚动视图
- [x] 补充单元测试 `client_flutter/test/subsonic_client_test.dart`

---

## Phase 3：FFmpeg 实时转码、无缝播放与 Connect 多端协同（已完成）

目标：面向弱网/移动场景的音频转码，以及类似 Spotify Connect 的跨端播放控制。

### 后端与播放器任务
- [x] 利用镜像中预装的 `ffmpeg` 实现 `server/internal/transcode/transcode.go`，支持 `/api/stream/{id}?maxBitRate=192&format=opus|mp3` 实时转码流水线（支持本地文件与 WebDAV stdin 管道，带 Context 取消与 `cmd.Wait()` 防止僵尸进程）
- [x] 为 `/rest/stream.view` 接入 `maxBitRate` 与 `format` 参数
- [x] 实现纯 Go RFC 6455 WebSocket 服务端 `server/internal/connect/hub.go`（`/api/ws/connect`）与前端 `web/js/connect.js`，支持多端设备发现、播放状态同步、远程控播与设备接管
- [x] 在 Web UI `web/js/player.js` 实现双 `<audio>` 缓冲预加载（Gapless 无缝切歌与 `0–8s` Crossfade 淡入淡出）
- [x] 支持 ReplayGain 标签解析与 Web Audio API `GainNode` 响度归一化（`off | track | album`）

---

## Phase 4：离线缓存、智能歌单与自动歌词刮削（已完成）

目标：完善日常听歌体验与弱网可用性。

### 任务清单
- [x] Web UI (`web/js/offline.js` + `web/sw.js`) 与 Flutter (`lib/core/storage/offline_cache_service.dart`) 离线音频与封面缓存管理（配额限制、单曲缓存/移除、一键清空）
- [x] 可插拔歌词刮削器接口 `server/internal/lyrics/scraper.go`（内置 `LrcLibScraper` + `<DATA_DIR>/lyrics_cache` 持久化与本地目录 `.lrc` 回写 + Web UI 手动刮削按钮）
- [x] 播放历史统计（`scrobble` / `PlayEvent`）与智能歌单 `/api/smart-playlists`（今日推荐、最近常听、最近播放、我的收藏）
- [x] 细粒度多用户权限隔离 RBAC（`admin` / `listener`，支持 `/api/users` 增删查与 Web 设置页管理）
- [x] FTS5 全文检索索引（`tracks_fts` 自动降级回退）与 50,000 首曲库检索基准测试（`BenchmarkSQLiteStoreSearch50k`）
