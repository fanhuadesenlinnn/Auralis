# OpenMusic 全仓代码审计与整改回执（2026-12-19）

## 1. 审计范围与 100% 文件覆盖台账

- **目标目录**：`/Users/caohengyuan/Documents/openmusic`
- **Git 状态**：当前目录未初始化 Git 仓库（无 `.git`），已通过全目录遍历建立 100% 文件覆盖台账。
- **总计文件数**：31 / 31（覆盖率 **100%**）

| 分类 | 文件数 | 覆盖率 |
| --- | :---: | :---: |
| 后端入口与业务源码（Go） | 9 | 100% |
| 后端单元测试（Go） | 4 | 100% |
| 前端静态与模块源码（Web） | 9 | 100% |
| 部署、配置与依赖清单 | 5 | 100% |
| 文档与规划 | 4 | 100% |
| **合计** | **31** | **100%** |

---

## 2. 整改回执（P1 → P2 全量修复）

| 编号 | 级别 | 修改文件 | 整改内容摘要 |
| --- | :---: | --- | --- |
| P1-01 | P1 | `server/internal/config/config.go`, `server/internal/auth/auth.go`, `server/internal/api/handlers.go`, `server/internal/api/handlers_test.go`, `.env.example`, `Dockerfile`, `docker-compose.yml` | 新增可选环境变量 `API_AUTH_ENABLED`（默认 `false` 保持本地开箱即用）。开启后通过 `s.protect` 中间件与 `auth.VerifyBasicAuth` 保护除 `/api/health` 外的所有 `/api/*` 端点；`/api/health` 保持免鉴权以确保容器 `HEALTHCHECK` 正常工作。 |
| P1-02 | P1 | `server/internal/api/handlers.go`, `server/internal/api/handlers_test.go` | `PUT/DELETE /api/sources/{id}` 增加服务端 `ReadOnly` 校验（只读音源返回 `403 Forbidden`）；`PUT` 改为 `*string` 解析 `username`，避免局部更新静默清空原用户名。 |
| P1-03 | P1 | `server/internal/store/store.go`, `server/internal/store/store_test.go` | `JSONStore.load()` 区分 `os.ErrNotExist`（冷启动忽略）与真实读取/JSON 解析错误（启动即失败），防止损坏文件被下次保存静默覆盖清零。 |
| P1-04 | P1 | `server/internal/store/store.go`, `server/internal/store/store_test.go` | `ReplaceSourceTracks()` 检查并返回 `saveSourcesLocked()` 错误；`ListPlaylists()` 按现有有效曲目计算 `TrackCount` 与 `CoverID`，与 `GetPlaylist()` 保持一致。 |
| P1-05 | P1 | `server/internal/opensubsonic/handlers.go`, `server/internal/auth/auth.go`, `server/internal/opensubsonic/handlers_test.go` | `dispatch()` 调用 `r.ParseForm()` 并统一改用 `r.FormValue()` 真正落地 `formPost` 扩展；`handleExtensions()` 在 XML 模式下同步输出 `<openSubsonicExtensions name="formPost"><versions>1</versions></openSubsonicExtensions>`。 |
| P1-06 | P1 | `server/internal/store/store.go`, `server/internal/api/handlers.go`, `web/js/app.js` | `Store` 新增 `CountTracks(q)`，`/api/tracks` 返回过滤后的真实 `total`、`limit`、`offset`；前端「歌曲」视图改为 200 条分页加载并支持「加载更多」，消除 300 首静默截断。 |
| P1-07 | P1 | `server/internal/webdav/proxy.go` | `WebDAV.Stream()` 遇到上游 `>= 400` 状态码时直接返回错误而非向浏览器透传错误码（避免封面裂图及透传上游 `401` 触发浏览器认证弹窗），使 `ServeCover()` 能正常回退至占位 SVG。 |
| P1-08 | P1 | `web/js/app.js` | 新增统一自定义确认弹窗 `openConfirmModal()`，为「删除播放列表」与「删除音源」接入二次确认（零原生 `confirm`/`prompt`）。 |
| P1-09 | P1 | `web/sw.js` | Service Worker 缓存升级为 `openmusic-shell-v2` 并由 Cache-First 切换为 Network-First + 离线缓存回退，容器升级后前端资源即时生效。 |
| P1-10 | P1 | `web/styles.css` | 窄屏（`<= 720px`）下重构双行紧凑播放栏，恢复进度条拖拽与歌词/待播清单抽屉入口按钮。 |
| P2-01 | P2 | `server/internal/api/handlers.go` | `RegisterStatic()` 增加 `absWebDir` 目录边界校验，强化静态文件托管路径防穿越。 |
| P2-02 | P2 | `server/internal/scanner/scanner.go`, `server/internal/webdav/proxy.go` | 导出 `scanner.ParseFilename` 供 `webdav` 复用并移除重复的 `parseFilename`/`stableID`；WebDAV URL 扩展名解析统一改用 `path.Ext`。 |
| P2-03 | P2 | `server/internal/store/store.go` | `writeJSONAtomic()` 改为写入后 `f.Sync()` + `f.Close()` 再原子重命名，并在失败时清理临时文件。 |
| P2-04 | P2 | `server/internal/api/handlers.go` | `/api/subsonic/info` 端点清单补齐 `/rest/getOpenSubsonicExtensions.view`。 |
| P2-05 | P2 | `server/cmd/openmusic/main.go` | 启动日志对默认管理员密码（`admin/openmusic`）、`ALLOWED_ORIGINS=*` 以及 `API_AUTH_ENABLED=false` 输出明确提示。 |
| P2-06 | P2 | `web/js/player.js`, `web/js/app.js` | 进度条增加 `isSeeking` 拖拽防抖保护；第 0 首非循环状态下点击上一首仅归零 `currentTime` 而不重新拉流。 |
| P2-07 | P2 | `web/styles.css`, `web/js/app.js` | `.badge`、`.nav-label`、`.time-label`、`.track-table th` 字号统一提升至 `>= 12px`；`showToast()` 支持 `success`/`error` 样式区分；桌面与移动端搜索框输入值实时同步。 |
| P2-08 | P2 | `Dockerfile`, `server/internal/auth/auth.go` | 清理 `Dockerfile` 中冗余的 `COPY server/go.mod ./` 拷贝层；`auth.VerifySubsonic` / `VerifyBasicAuth` 对空 `expectedUser` 改为默认拒绝（fail-closed）。 |

---

## 3. 整改后增量回归复审与验证结果

| 验证项 | 命令 / 检查方式 | 结果 |
| --- | --- | :---: |
| Go 导入完整性与循环依赖检查 | Python 静态扫描 11 个修改的 Go 文件（含 3 个单测文件） | **通过**（0 未使用导入、0 缺失导入、0 循环依赖） |
| 路由与健康检查逆向校验 | 校验 `/api/health` 未被 `s.protect` 拦截且与 `Dockerfile` / `docker-compose.yml` 一致 | **通过** |
| OpenSubsonic `formPost` 零残留检查 | 确认 `opensubsonic/handlers.go` 与 `auth.go` 均无残留 `r.URL.Query()` | **通过**（0 残留） |
| 前端零残留检查（字号 / 原生弹窗） | 扫描 `web/styles.css` `<12px` 字号与 `web/**/*.js` 原生 `confirm/prompt/alert` | **通过**（均为 0） |
| JSON 与配置一致性校验 | `manifest.json` 解析 + `.env.example` / `Dockerfile` / `docker-compose.yml` 校验 | **通过** |
| Go 编译与竞态单元测试 | `cd server && go test -race -v ./... && go build ./cmd/openmusic` | **待构建机/CI 执行**（当前本机未安装 `go` / `docker`） |

---

## 4. 架构演进路线图（保持在 `docs/PLAN.md`，本次批次未越界修改）

- SQLite 持久化驱动（`modernc.org/sqlite`）与 FTS5 全文检索
- FFmpeg 实时转码流水线与 WebSocket `/api/ws/connect` 多端协同
- Flutter 跨平台客户端工程初始化（`client_flutter/`）
- 内嵌封面（`APIC`/`PICTURE`）与完整 FLAC/MP4 标签提取

---

## 5. 第二轮整改补记（性质：工程化与可靠性加固）

| 编号 | 级别 | 修改文件 | 整改内容摘要 |
| --- | :---: | --- | --- |
| R2-01 | P1 | `server/go.mod`, `server/go.sum`, `Dockerfile` | 补齐 `go.sum` 与全部间接依赖声明，改为 `go mod download && go build`，修复直接 `go build` 失败及构建期联网 `go mod tidy` 的不可复现问题。 |
| R2-02 | P1 | `server/internal/store/sqlite_store.go` | 修复 `ListPlaylists()` 在单连接池（`MaxOpenConns(1)`）下边遍历结果集边发起嵌套查询导致的死锁；改为先关闭游标再补全每个歌单的曲目/计数。 |
| R2-03 | P2 | `server/internal/store/sqlite_store.go` | 修复 `SaveUser()` 在同一用户名不同大小写时插入重复行的问题，改为按 `LOWER(username)` 原地更新，与 JSONStore 及各查询接口保持一致。 |
| R2-04 | P2 | `server/internal/store/store.go` | `JSONStore.ListTracks()` 支持 `sort=title`，与 `SQLiteStore` 的排序语义对齐。 |
| R2-05 | P1 | `client_flutter/`（新增 platform runner） | 使用 `flutter create` 补齐 `android/ios/macos/windows/linux` 平台工程、`pubspec.lock`、`.metadata`，客户端可直接 `flutter run` / 构建安装包。 |
| R2-06 | P2 | `server/internal/{auth,config,webdav}/*_test.go`、`api/handlers_more_test.go`、`opensubsonic/handlers_more_test.go`、`scanner/tags_test.go`、`store/store_contract_test.go`、`connect/hub_more_test.go` | 新增后端单元测试：鉴权（Token/Salt、enc:、Basic、fail-closed）、配置加载、WebDAV 扫描/Stream/FetchText、REST 接口全流程、OpenSubsonic 全端点、ID3v2/FLAC 标签与封面解析、JSON/SQLite 双存储契约、Connect WebSocket Hub 事件流。 |
| R2-07 | P2 | `README.md`, `docs/ARCHITECTURE.md` | 补充安全默认配置提示；同步文档中 SQLite 默认存储、REST/OpenSubsonic 完整端点清单、已实现的 WebSocket Connect 协议与鉴权说明。 |

### 第二轮验证结果

| 验证项 | 命令 | 结果 |
| --- | --- | --- |
| Go 编译 / Vet / 竞态测试 | `cd server && go build ./... && go vet ./... && go test -race ./...` | **通过** |
| Go 覆盖率 | `go test -cover ./...`（汇总） | **73.5%**（auth 93.6% / config 100% / webdav 84.7% / store 84.5% / opensubsonic 82.2% / api 69.1% / connect 69.0% / lyrics 63.5% / scanner 59.8% / transcode 43.4%） |
| Flutter 静态分析 | `flutter analyze` | **0 error**（仅 deprecation/style info） |
| Flutter 单元测试 | `flutter test` | **通过** |
| Web JS 语法 | `node --check web/js/*.js web/sw.js` | **通过** |

---

## 6. 第三轮全仓审计与整改回执（Spotify 融合与跨层缺陷清零）

- **审计基线**：Git `126c16c`（`feat: OpenMusic v1.0.0 initial commit`）+ Apple Music / Spotify 视觉融合改造工作区
- **覆盖率**：185 / 185 文件（184 个已追踪文件 + `web/js/color.js`，覆盖率 **100%**）

### 整改回执（A3-01 → A3-10）

| 编号 | 级别 | 修改文件 | 整改内容摘要 | 状态 |
| --- | :---: | --- | --- | :---: |
| A3-01 | P0 | `server/internal/lyrics/scraper.go`, `docker-compose.yml`, `.env.example` | `NewLrcLibScraper()` 剥离尾部 `/api/get` 后再拼接 `/api/get`，防止默认配置拼出 `/api/get/api/get` 404；同步将 `.env.example` 与 `docker-compose.yml` 默认值对齐为 `https://lrclib.net`。 | 已修复 |
| A3-02 | P1 | `web/js/app.js` | 对齐后端 `connect/hub.go` 的 `positionMs`（毫秒）契约：`publishConnectState` 发送 `positionMs`，`onTransfer` 与 `onCommand(command_seek)` 优先按 `positionMs / 1000` 还原秒数并兼容 `positionSec` 回退。 | 已修复 |
| A3-03 | P1 | `web/js/api.js`, `web/js/app.js` | 新增 `api.track(id)` 单曲接口，多端接管 `onTransfer` 改为按 `trackId` 精准拉取单曲，避免曲库超过 500 首时静默接管失败。 | 已修复 |
| A3-04 | P1 | `server/internal/transcode/transcode.go` | `runFFmpegToResponse()` 在 `w.WriteHeader(http.StatusOK)` 提交响应头后返回 `nil`，避免流中断时调用方对已提交响应重复执行 `http.Error(..., 500)`。 | 已修复 |
| A3-05 | P1 | `web/js/player.js` | 初始化 `this.deckBlobUrls = [null, null]`，引入 `setDeckUrl()` / `clearDeckUrl()` 统一管理双音频槽位 Blob URL 生命周期，并在切歌、预加载替换与 `startCrossfade` 结束时自动 `URL.revokeObjectURL()`，消除离线缓存播放的内存泄漏。 | 已修复 |
| A3-06 | P1 | `server/internal/api/handlers.go` | `PUT /api/sources/{id}` 将 `Password` 改为 `*string`，仅在显式提供非空密码时更新，防止局部更新（改名/启停）静默清空已保存的 WebDAV 密码。 | 已修复 |
| A3-07 | P1 | `Dockerfile` | 核验确认第 7 行已采用 `go mod download && CGO_ENABLED=0 GOOS=linux go build ...`，无需二次修改。 | 已核验无问题 |
| A3-08 | P1 | `client_flutter/lib/core/storage/offline_cache_service.dart` | 离线缓存下载由全量内存缓冲 `http.get` 改造为 `http.Client` 流式分块写入 `IOSink`，增加 30 秒连接/流超时与写入期配额校验，失败自动清理半成品文件并关闭客户端。 | 已修复 |
| A3-09 | P2 | `server/internal/connect/hub.go`, `server/internal/api/handlers.go` | `Hub` 新增 `AllowedOrigins` 与 `isOriginAllowed()`，在 `ServeWS` 握手前校验 `Origin`（不匹配返回 `403 Forbidden`），并在 `NewServer()` 中接入 `cfg.AllowedOrigins`。 | 已修复 |
| A3-10 | P2 | `client_flutter/lib/shared/theme/apple_music_theme.dart`, `client_flutter/lib/features/player/player_widgets.dart`, `client_flutter/lib/features/library/library_screens.dart` | 全面替换 Flutter 客户端全部 10 处已弃用的 `.withOpacity(...)` 为 `.withValues(alpha: ...)`；`TrackListTile` 标题高亮改为 `ValueListenableBuilder<TrackModel?>` 监听 `currentTrackNotifier`，切歌自动响应。 | 已修复 |

### 第三轮增量回归复审与零残留扫描结果

| 验证项 | 检查方式 | 结果 |
| --- | --- | :---: |
| 100% 源码词法括号/字符串平衡校验 | Python 扫描 30 个 `.go`、8 个 `.js`、13 个 `.dart` 文件 | **通过**（0 错误） |
| Go 导入完整性与单测契约兼容复审 | 静态扫描修改的 4 个 Go 文件并交叉核对 `transcode_test.go` / `scraper_test.go` / `hub_more_test.go` | **通过**（0 未使用导入、0 破坏性变更） |
| Flutter `.withOpacity(` 零残留扫描 | 遍历 `client_flutter/lib/**/*.dart` | **通过**（0 处残留） |
| LrcLib 双路径与 Blob URL 零残留扫描 | 检查 `.env.example`、`docker-compose.yml`、`web/js/player.js`、`web/js/app.js`、`web/js/connect.js` | **通过**（0 残留） |
| Web 前端 DOM ID 一致性 / 字号 / 原生弹窗扫描 | 校验 `web/index.html`、`web/js/*.js`、`web/styles.css` | **通过**（0 缺失 ID、0 `<12px` 字号、0 原生弹窗） |
| Go / Flutter / Docker 构建机回归命令 | `cd server && go test -race ./... && go vet ./...` / `cd client_flutter && flutter analyze && flutter test` | **待构建机/CI 执行**（当前本机仅安装 `python3`，未安装 `go`/`flutter`/`docker`/`node`） |

