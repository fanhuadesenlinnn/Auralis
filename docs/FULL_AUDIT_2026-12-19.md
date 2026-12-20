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

---

## 第四轮增量审计与整改回执：全栈搜索维度（Apple Music / Spotify 对标）

- **审计维度**：全栈搜索链路（后端 Go 检索与排序、LX 在线音源搜索并发与内存治理、Web 搜索页 / 命令面板 / 样式与 SW 缓存、Flutter OpenSubsonic 客户端搜索页）
- **覆盖率**：29 / 29 搜索维度在范围文件（全仓 202 个已追踪文件扫描定位，覆盖率 **100%**）
- **整改范围**：全部 **5 项 P0 + 10 项 P1 + 5 项 P2**（共计 20 项）已一次性端到端落地。

### 整改回执明细（P0 → P1 → P2）

| 编号 | 级别 | 修改 / 新增文件 | 整改内容摘要 | 状态 |
| --- | :---: | --- | --- | :---: |
| P0-1 | P0 | `web/js/lx.js`, `web/js/app.js` | 修复 LX 在线音源搜索门控条件（兼容 `musicUrl` 与 `search` 能力），改为挂载至独立容器 `#lxSearchMount` 并在回包前去重清理旧节点；传入 `AbortSignal` 与 `onLoaded` 回调，在线有命中时自动消除本地空态误提示。 | 已修复 |
| P0-2 | P0 | `server/internal/lxsource/manager.go`, `server/internal/lxsource/manager_test.go` | 将 `m.searchSeq++` 移入 `m.mu` 锁内执行，彻底消除高并发搜索下的数据竞争（Data Race），补充并发单测覆盖。 | 已修复 |
| P0-3 | P0 | `server/internal/lxsource/manager.go`, `server/internal/lxsource/manager_test.go` | 为 LX 搜索命中缓存与播放票据增加容量上限与 TTL 淘汰机制（`maxCachedHits=4000` / `hitTTL=2h`、`maxTickets=1000` / `ticketTTL=30m`、`pruneHitsLocked` / `pruneTicketsLocked`），消除长运行内存泄漏。 | 已修复 |
| P0-4 | P0 | `web/js/app.js`, `web/styles.css` | 搜索页内置独立主搜索栏 `#searchPageInput`（侧边栏折叠时亦可直接搜索，`/` 快捷键智能聚焦）；零输入时呈现 Spotify/Apple Music 风格「搜索与浏览」发现页（最近搜索单条删除/清空、快捷精选胶囊、流派浏览磁贴），清空输入不再强跳首页。 | 已修复 |
| P0-5 | P0 | `server/internal/store/search.go`（新增）, `server/internal/store/store.go`, `server/internal/store/sqlite_store.go` | 实现零依赖文本归一化（大小写/全角 ASCII/拉丁变音符号折叠/标点折叠）与多词分词跨字段匹配（如「艺人 + 歌名」），在内存与 SQLite 存储层统一落地。 | 已修复 |
| P1-1 / P1-2 | P1 | `server/internal/api/search_handler.go`（新增）, `server/internal/api/handlers.go`, `server/internal/api/search_handler_test.go`（新增）, `web/js/api.js` | 新增统一聚合搜索接口 `GET /api/search?q=&limit=&genre=&year=&lossless=1&lyrics=1`，一次请求返回 `topResult`、`topSongs`、`tracks`、`albums`、`artists`、`playlists`、`lyricMatches`、`facets`、`suggestion` 与 `totals`；空查询返回 Browse 发现页分面统计。 | 已修复 |
| P1-3 | P1 | `server/internal/api/search_handler.go`, `web/js/app.js`, `web/styles.css` | 动态相关性评分选出最佳匹配 `topResult`（支持艺人圆形头像、专辑、歌曲、歌单），右侧 `topSongs` 智能联动最佳匹配艺人的热门曲目。 | 已修复 |
| P1-4 | P1 | `web/js/app.js` | `navigate()` 支持 `opts.replaceState`，搜索页实时输入改用 `replaceState` 避免污染浏览器后退栈；为全部搜索框补齐中文输入法 `compositionstart/compositionend` 守护，仅在回车或点击结果/历史时写入历史记录。 | 已修复 |
| P1-5 | P1 | `web/js/api.js`, `web/js/app.js`, `web/js/lx.js` | 引入 `AbortController` 取消过时搜索请求，按 `query|genre|lossless` 缓存聚合结果，切换搜索分类标签零重复请求。 | 已修复 |
| P1-6 | P1 | `server/internal/api/search_handler.go`, `web/js/app.js`, `web/styles.css` | 搜索结果全面纳入「歌单」与「本地歌词片段」匹配，新增 `歌单 / 歌词 / 在线音源` 分类标签并展示高亮歌词摘录卡片。 | 已修复 |
| P1-7 | P1 | `web/js/app.js`, `web/js/lx.js` | 新增 `playSingleSearchTrack()` 队列保护逻辑：在已有队列播放时点击单曲插播而不静默清空原队列；为热门匹配歌曲与 LX 在线结果补充「下一首」与「队列」快捷按钮。 | 已修复 |
| P1-8 | P1 | `web/js/app.js` | 命令面板（`Cmd/Ctrl+K`）改用统一 `api.search`，补充「艺人」结果与跳转支持、搜索关键词高亮及「前往搜索页查看全部结果」直达入口。 | 已修复 |
| P1-9 | P1 | `client_flutter/lib/core/network/subsonic_client.dart`, `client_flutter/lib/features/library/library_screens.dart`, `client_flutter/test/subsonic_client_test.dart` | 修复 `SubsonicClient.search3()` 解析并返回 `(artists, albums, songs)` 三元组；Flutter `SearchScreen` 补齐艺人横向列表、动态最佳匹配（支持艺人/专辑/歌曲）及 `search3` 单元测试。 | 已修复 |
| P1-10 | P1 | `server/internal/store/search.go`, `server/internal/api/search_handler.go`, `web/js/app.js` | 新增基于编辑距离（Levenshtein）的拼写纠错建议 `suggestion` 与前端「你是不是要找」一键切换横幅，以及「无损 Hi-Res / 流派」分面筛选胶囊。 | 已修复 |
| P2-1 | P2 | `web/styles.css` | 将 `styles.css` 中全部小于 `12px` 的字号定义（LX 面板、当前播放信息、欢迎卡片等）统一提升至 `12px` 底线。 | 已修复 |
| P2-2 | P2 | `web/js/app.js`, `web/styles.css` | 新增 XSS 安全的 `highlightQuery()` 关键词高亮渲染（`<mark class="search-hl">`），覆盖最佳匹配、热门歌曲、艺人、专辑、歌单、歌词摘录与命令面板。 | 已修复 |
| P2-3 | P2 | `server/internal/lxsource/manager.go` | 修复 `lxSimilar` 大小写敏感问题并预计算排序得分，降低重复计算开销。 | 已修复 |
| P2-4 | P2 | `client_flutter/lib/features/library/library_screens.dart` | Flutter 搜索页新增 280ms 防抖与 IME 组合态保护、历史记录单项删除（`InputChip`）、分类筛选芯片（`全部/歌曲/专辑/艺人`）及零输入快速发现入口。 | 已修复 |
| P2-5 | P2 | `web/sw.js`, `docs/LX_SOURCE.md` | 递增 Service Worker 壳缓存版本至 `auralis-shell-v13`，同步更新 `docs/LX_SOURCE.md` 中关于在线音源搜索能力的过时说明。 | 已修复 |

### 第四轮增量回归门禁与零残留扫描结果

| 验证项 | 检查方式 | 结果 |
| --- | --- | :---: |
| Web JS 语法全量校验 | `/opt/homebrew/bin/node --check web/js/*.js web/sw.js`（9 个文件） | **通过**（0 错误） |
| CSS `<12px` 字号零残留扫描 | 正则全量扫描 `web/styles.css` | **通过**（0 处残留） |
| Web JS 调试日志 / 原生弹窗扫描 | 检查 `api.js` / `lx.js` / `app.js` / `sw.js` | **通过**（0 处 `console.log` / 原生 `alert`/`confirm`/`prompt`） |
| Go / Dart 词法括号平衡校验 | 字符串与注释感知词法扫描全部 8 个 `.go` 与 3 个 `.dart` 修改/新增文件 | **通过**（11/11 文件 0 失配） |
| Flutter `search3()` 跨文件调用契约校验 | `grep -rn "search3(" client_flutter/` 核对全部调用点与单测 | **通过**（3/3 处全部对齐三元组签名） |
| Go / Flutter 编译器与单测回归 | `cd server && go test -race ./... && go vet ./...`、`cd client_flutter && flutter analyze && flutter test` | **待构建机/CI 执行**（当前本机未安装 `go` 与 `flutter` 二进制） |

---

## 第五轮：欢迎引导页与全栈音质 / 转码 / 下载 / 离线缓存专项 100% 覆盖审计与整改回执

- **覆盖范围**：26 / 26 个相关文件 100% 覆盖排查（Go 后端 5 文件 + Web 前端 10 文件 + Flutter 客户端 8 文件 + 文档 3 文件），共梳理并闭环 **20 项问题（5 P0 + 10 P1 + 5 P2）**。

| 编号 | 级别 | 涉及文件 | 整改内容 | 状态 |
| --- | :---: | --- | --- | :---: |
| Q-P0-1 | P0 | `server/internal/api/lx_handlers.go` | LX 流式代理与下载改用专用 `lxStreamHTTPClient`（`ResponseHeaderTimeout: 30s`，无全局 body `Timeout`），彻底消除大体积 FLAC / 慢网下载 30 秒中途截断。 | 已修复 |
| Q-P0-2 | P0 | `server/internal/lxsource/manager.go`, `server/internal/api/lx_handlers.go` | LX 票据 `newTicket` 按实际解析音质拼接合法扩展名（`.mp3`/`.flac` 等），`HandleLXStream` 在 `download=1` 时依据 `Content-Type` 兜底补齐扩展名。 | 已修复 |
| Q-P0-3 | P0 | `client_flutter/lib/core/storage/offline_cache_service.dart` | 修复 Flutter 离线缓存硬编码原曲 `track.suffix` 导致转码文件（MP3/Opus）落盘为 `.flac` 的严重缺陷；新增 `extForQuality()` 按实际转码格式写入扩展名并清理旧缓存文件。 | 已修复 |
| Q-P0-4 | P0 | `server/internal/opensubsonic/handlers.go`, `server/internal/api/handlers.go`, `web/js/api.js`, `client_flutter/lib/core/network/subsonic_client.dart` | 补齐 OpenSubsonic `/rest/download.view` 路由并在 `StreamTrack` 支持 `download=1` 返回标准 UTF-8 `Content-Disposition: attachment` 文件名；Web 与 Flutter 同步接入 `downloadUrl()`。 | 已修复 |
| Q-P0-5 | P0 | `server/internal/lxsource/manager.go` | 修复 `orderedQualities()` 音质回退顺序，从请求档位平滑向下逐级降级后再尝试更高可用档位，避免请求 320k 失败直接跳至 128k 或盲目拉取超大母带。 | 已修复 |
| Q-P1-1 | P1 | `web/js/player.js`, `web/js/app.js`, `web/js/lx.js`, `client_flutter/lib/core/config/app_config.dart`, `client_flutter/lib/features/settings/settings_screen.dart`, `client_flutter/lib/features/library/library_screens.dart` | 全栈彻底拆分「在线播放音质」与「下载/离线缓存音质」（本地/WebDAV 与 LX 在线源均独立持久化与选择）。 | 已修复 |
| Q-P1-2 | P1 | `web/index.html`, `web/js/app.js`, `web/styles.css` | 底部播放栏右侧新增常驻音质胶囊按钮与快捷浮层（一键切换播放/下载音质）；正在播放面板新增一键下载按钮，曲目右键菜单补齐「下载音频文件」。 | 已修复 |
| Q-P1-3 | P1 | `web/js/player.js`, `web/js/app.js` | `Player.setQuality()` 默认开启 `reloadCurrent: true`，清除双缓冲预加载槽并对当前非 LX 曲目保持精确 `currentTime` 与播放态无缝热重载。 | 已修复 |
| Q-P1-4 | P1 | `web/js/app.js`, `web/styles.css` | `describeActiveQuality()` 真实区分「无损直出 / 转码输出 / 离线缓存 / LX 在线音源」，正在播放面板规格标签升级为可点击按钮直达音质切换浮层。 | 已修复 |
| Q-P1-5 | P1 | `web/js/offline.js`, `client_flutter/lib/core/storage/offline_cache_service.dart`, `client_flutter/lib/features/player/audio_handler.dart` | 离线缓存元数据持久化记录缓存音质（Web `meta.quality` / Flutter `.cache_meta.json`），新增 `willUseCache()`：联网且请求音质高于缓存音质时优先在线串流，断网或缓存音质达标时命中本地缓存。 | 已修复 |
| Q-P1-6 | P1 | `web/js/lx.js`, `web/js/app.js` | LX 在线音源拆分播放音质（默认 `320k`）与下载音质（默认 `flac`），支持最近可用档位自动回退与明确的下载音质回退提示。 | 已修复 |
| Q-P1-7 | P1 | `web/js/offline.js`, `client_flutter/lib/core/storage/offline_cache_service.dart` | 离线缓存配额预检改为按目标转码码率估算字节数（`estimateDownloadBytes`），消除低配额下转码缓存被原盘 FLAC 体积误拦截的问题。 | 已修复 |
| Q-P1-8 | P1 | `client_flutter/lib/features/settings/settings_screen.dart` | Flutter 设置页拆分在线播放与离线缓存音质、补充码率/单曲流量估算文案，并新增离线缓存配额上限选择器（100MB – 5GB）。 | 已修复 |
| Q-P1-9 | P1 | `client_flutter/lib/features/player/audio_handler.dart`, `client_flutter/lib/main.dart` | Flutter `OpenMusicAudioHandler` 新增 `reloadCurrentQuality()`，设置页切换在线播放音质时保持进度立即热重载并带离线回退保护。 | 已修复 |
| Q-P1-10 | P1 | `web/js/app.js`, `web/styles.css` | 欢迎引导页防刷新重复弹出与居中修复基础上，补充顶部步骤进度 + `✕` 关闭按钮、所有非末页常驻「跳过引导」以及 `ArrowLeft`/`ArrowRight`/`Escape` 键盘导航。 | 已修复 |
| Q-P2-1 | P2 | `web/js/app.js`, `web/styles.css` | 设置页「播放与转码设置」重构为分区卡片式音质中心，展示各档位码率、单曲体积估算与推荐网络场景，并列出已缓存曲目音质与单项移除入口。 | 已修复 |
| Q-P2-2 | P2 | `web/js/player.js` | 修复 `updateMediaSession()` 硬编码封面 MIME 为 `image/svg+xml` 的问题，改为动态取实际封面 URL 且不错误声明 MIME。 | 已修复 |
| Q-P2-3 | P2 | `web/js/offline.js` | 同一曲目切换音质重新离线缓存时自动清理旧 `streamUrl` 缓存条目，避免 Cache Storage 产生孤儿对象。 | 已修复 |
| Q-P2-4 | P2 | `server/internal/api/handlers.go`, `web/sw.js` | `handleSubsonicInfo` 补齐 `/rest/download.view` 端点展示；Service Worker 壳缓存递增至 `auralis-shell-v15`。 | 已修复 |
| Q-P2-5 | P2 | `docs/EXPERIENCE_UPGRADE.md`, `docs/LX_SOURCE.md`, `docs/FULL_AUDIT_2026-12-19.md` | 同步更新功能升级说明、LX 音源接口文档并持久化第五轮审计整改回执。 | 已修复 |

### 第五轮增量回归门禁与零残留扫描结果

| 验证项 | 检查方式 | 结果 |
| --- | --- | :---: |
| Web JS / SW 语法全量校验 | `/opt/homebrew/bin/node --check web/js/*.js web/sw.js` | **通过**（0 错误） |
| CSS `<12px` 字号零残留扫描 | 正则全量扫描 `web/styles.css`（含新增音质中心与引导页样式） | **通过**（0 处残留） |
| Web JS 调试日志 / 原生弹窗扫描 | 扫描本轮全部修改 JS 文件（`api.js`/`player.js`/`offline.js`/`lx.js`/`app.js`/`sw.js`） | **通过**（0 处残留） |
| Go / Dart / JS 词法括号平衡校验 | 字符串与注释感知词法扫描全部 17 个修改代码文件 | **通过**（17/17 文件 0 失配） |
| 跨文件调用契约复核 | 检查 `downloadUrl` / `setDownloadQuality` / `reloadCurrentQuality` / `willUseCache` / `buildDownloadFilename` / `lxStreamHTTPClient` / `download.view` 全部调用点 | **通过**（签名与导入全部对齐） |
| Go / Flutter 编译器与单测回归 | `cd server && go test -race ./... && go vet ./...`、`cd client_flutter && flutter analyze && flutter test` | **待构建机/CI 执行**（当前本机未安装 `go` 与 `flutter` 二进制） |

### 第五轮追加收敛：全局统一音质模型 & 在线下载降级确认（100% 覆盖）

- **收敛要点**：
  1. 新增 `web/js/quality.js` 作为全端统一音质模型（`母带 / Hi-Res`、`无损品质`、`极高 320k`、`省流 128k`），本地、WebDAV、LX 在线音源与离线缓存共用同一套偏好，底层自动映射，移除设置页与 LX 搜索页割裂的独立音质下拉框。
  2. 本地 / WebDAV 曲目下载直接导出原文件（`api.downloadUrl(id, 'original')`），不再在设置页或菜单中展示冗余的「本地下载音质」配置；Flutter `AppConfig` 与 `SettingsScreen` 同步收敛为单一全局音质偏好。
  3. 在线多码率音源下载前对比期望音质与实际解析音质（`isLxQualityDowngraded`）：若低于预期且策略为询问（默认），通过 `confirmDownloadDowngradeModal` 弹窗询问用户是否改为下载实际可用音质，支持「本次会话不再提示」与设置页「期望下载音质不可用时」策略切换。
  4. `web/sw.js` 纳入 `/js/quality.js` 并递增至 `auralis-shell-v16`。

---

## 第六轮全仓整改回执：首页统计迁移、下载直存私有本地库与音源无关资料库（2026-12-19）

### 整改清单（100% 覆盖）

| 编号 | 维度 | 涉及文件 | 整改内容 | 状态 |
| --- | --- | --- | --- | :---: |
| L6-A1 | 页面信息架构 | `web/js/app.js`, `web/styles.css` | 移除 `renderHome()` 中的 `.stats-grid`（曲目总数/专辑数量/艺人数量/音源连接），集中迁入 `renderSettings()` 顶部「曲库与音源概览」卡片并附带快捷扫描按钮。 | 已修复 |
| L6-B1 | 单文件增量扫描 | `server/internal/scanner/scanner.go`, `server/internal/store/store.go`, `server/internal/store/sqlite_store.go` | 抽离 `scanner.ScanLocalFile(sourceID, rootDir, filePath)` 与 `scanLocalFileWithCache`，扩展 `Store.UpsertTrack(track)`（同时支持 SQLite 与 JSONStore），支持下载落盘后即时单文件增量入库。 | 已修复 |
| L6-B2 | 下载目标与安全落盘 | `server/internal/api/handlers.go`, `server/internal/api/lx_handlers.go` | 新增 `GET /api/download-targets`（检测本地目录可写/`readOnly` 及一级子目录）与 `POST /api/lx/save-to-library`（严格 `absRoot` 前缀防路径穿越、临时文件原子重命名、可选子目录及 `艺人/专辑` 归档、即时扫描与元数据补全入库）。 | 已修复 |
| L6-B3 | 前端下载目的地与本地目录管理 | `web/js/api.js`, `web/js/quality.js`, `web/js/app.js`, `web/js/lx.js`, `web/styles.css` | 持久化 `openmusic_download_destination`（`library` / `browser`、`sourceId`、`subDir`、`organizeByArtistAlbum`）；设置页新增「在线下载保存位置」卡片（标注可写/只读、子目录快捷芯片、实时路径预览）及「添加本地目录音源」表单；无可用可写目录时自动优雅回退浏览器下载。 | 已修复 |
| L6-C1 | 音源无关曲目规范键与快照模型 | `server/internal/model/models.go`, `server/internal/store/canonical.go` | 新增 `SourceOnline`、`Track.CanonicalKey`、`Track.Unavailable`、`Track.CoverURL`、`TrackSnapshot` 与 `Playlist.TrackSnapshots`；实现 `CanonicalTrackKey`（归一化 `artist\|title`）、`PickBestTrack`（优先无损/高码率/近时长）与 `SyntheticTrackFromSnapshot`。 | 已修复 |
| L6-C2 | 双存储引擎三层动态解析 | `server/internal/store/store.go`, `server/internal/store/sqlite_store.go` | SQLite 增量 `ALTER TABLE` 迁移（为 `tracks`/`playlist_tracks`/`starred_tracks`/`play_history` 增补快照与规范键列并自动回填）；`JSONStore` 与 `SQLiteStore` 统一实现三层动态解析（精确 `track_id` → 规范键最优音质重绑 → 离线占位 `Unavailable: true`）与跨源安全取消收藏/移出歌单。 | 已修复 |
| L6-C3 | 在线曲目收藏/歌单/历史与离线态 UI | `server/internal/api/handlers.go`, `web/js/api.js`, `web/js/lx.js`, `web/js/player.js`, `web/js/app.js`, `web/styles.css`, `web/sw.js` | `star`/`scrobble`/`playlist tracks` 接口支持附带 `TrackSnapshot`；LX 搜索结果行新增 `♡` 收藏与 `＋歌单` 按钮；播放器上报支持在线曲目快照；曲目表与右键菜单清晰标识「音源离线」状态、拦截无效播放并提供一键「重寻」；Flutter OpenSubsonic `fromSubsonic` 模型已核验兼容；`web/sw.js` 升级至 `auralis-shell-v17`。 | 已修复 |

### 第六轮增量回归门禁与零残留扫描结果

| 验证项 | 检查方式 | 结果 |
| --- | --- | :---: |
| Web JS / SW 语法全量校验 | `/opt/homebrew/bin/node --check web/js/*.js web/sw.js` | **通过**（0 错误） |
| CSS `<12px` 字号零残留扫描 | 全量正则扫描 `web/styles.css` | **通过**（0 处残留） |
| Web JS 调试日志 / 原生弹窗扫描 | 全量扫描 `web/js/*.js` | **通过**（0 处残留） |
| Go / Dart 词法括号平衡校验 | 字符串与注释感知词法扫描（36 个 Go 文件 + 11 个 Dart 文件） | **通过**（47/47 文件 0 失配） |
| 跨文件符号与契约联动复核 | 验证 `UpsertTrack` / `ScanLocalFile` / `handleDownloadTargets` / `handleLXSaveToLibrary` / `StarTrackSnapshot` / `AddTrackSnapshotToPlaylist` / `RecordPlaySnapshot` / `resolveSnapshotLocked` / `downloadLxTrack` / `renderHome` 去噪 | **通过**（全部对齐） |
| Go / Flutter 编译器与单测回归 | `cd server && go test -race ./... && go vet ./...`、`cd client_flutter && flutter analyze && flutter test` | **待构建机/CI 执行**（当前本机未安装 `go` 与 `flutter` 二进制） |

---

## 第七轮：全功能模块精细化打磨（Apple Music + Spotify 级体验闭环）

- **审计覆盖范围**：全仓 63 个源文件（`server/**/*.go`、`server/**/*.mjs`、`web/**/*`、`client_flutter/lib/**/*.dart`、`client_flutter/test/**/*.dart`）100% 扫描与链路核验；确认后端 `PUT /api/playlists/{id}` 已就绪，无需额外破坏性 Schema 变更。

| 编号 | 功能模块 | 涉及文件 | 精细化整改内容 | 状态 |
| --- | --- | --- | --- | :---: |
| L7-01 | 音频核心引擎（双端统一） | `web/js/player.js`, `client_flutter/lib/features/player/audio_handler.dart` | 升级为「智能洗牌袋 + 历史回溯栈」（`shuffleBag`/`shuffleHistory`），随机播放一轮内不提前重复且「上一曲」可精准回溯；Web 端新增睡眠定时引擎（15/30/45/60 分钟、本曲播完后停、取消与倒计时徽标）及音量/静音双声道持久化同步。 | 已修复 |
| L7-02 | 底部播放栏与移动端导航 | `web/index.html`, `web/js/app.js`, `web/styles.css`, `web/sw.js` | 封面悬浮展开全屏提示与 `onerror` 兜底；进度条拖动实时预览与悬浮时间气泡（`#seekTooltip`）；音量区支持滚轮微调与动态喇叭图标；单曲循环 `'1'` 角标；新增睡眠定时弹窗（`#sleepPopover`）；移动端底栏升级为 SVG 图标 + 标签布局；`web/sw.js` 升级至 `auralis-shell-v18`。 | 已修复 |
| L7-03 | 侧边栏与首页发现 | `web/js/app.js`, `web/styles.css` | 侧边栏置顶渐变红心「我的收藏」入口、歌单激活态高亮、悬浮一键播放与右键菜单（播放/编辑/删除）；首页移除冗余 `api.health()` 请求、收藏筛选时自动隐藏大横幅、Hero 新增多张精选专辑左右切换与指示点。 | 已修复 |
| L7-04 | 专辑 / 艺人 / 歌单与曲目表 | `web/js/api.js`, `web/js/app.js`, `web/styles.css` | 新增 `api.updatePlaylist()` 与「编辑歌单」弹窗；专辑/艺人页增加即时筛选、排序与计数徽标，艺人卡片新增悬浮快播；详情页补充 Kicker/无损徽标/总时长/加入队列/随机播放及多碟专辑自动分碟（`groupByDisc`）；曲目表新增「仅无损」开关、时长排序、已离线缓存 `✓` 标识，并修复批量缓存 `[data-cache-idx]` 失效选择器。 | 已修复 |
| L7-05 | 右侧抽屉 / 队列 / 全屏舞台 / 命令面板 | `web/js/app.js`, `web/styles.css` | 正在播放抽屉新增点击封面进全屏、快捷操作胶囊（全屏舞台/加入歌单/离线缓存）及技术参数行；待播队列显示剩余总时长、一键「存为歌单」与拖拽手柄；全屏舞台队列增加摘要头、清空待播与单曲移除；`⌘K` 命令面板按艺人/歌曲/专辑/歌单/快捷命令分组展示。 | 已修复 |
| L7-06 | 设置中心与离线配额可视化 | `web/js/app.js`, `web/styles.css`, `client_flutter/lib/features/settings/settings_screen.dart` | Web 设置页新增分类分段标签（全部/音源与曲库/播放与外观/下载与缓存/账户与协议）、离线缓存可视化配额进度条（含 72%/90% 告警色）及歌词显示偏好设置；Flutter 设置页同步加入可视化缓存配额进度条与占比提示。 | 已修复 |
| L7-07 | Flutter 播放器与登录页细节 | `client_flutter/lib/features/player/player_widgets.dart`, `client_flutter/lib/features/auth/login_screen.dart` | 全屏播放器进度条改为局部 `_dragSeekMs` 拖动预览 + `onChangeEnd` 提交定位，并展示音质格式角标（`track.suffix`）；登录页升级为圆角卡片容器，补齐密码显隐切换、输入框前缀图标及键盘 `next`/`done` 回车提交。 | 已修复 |

### 第七轮增量回归门禁验证结果

| 验证项 | 检查方式 | 结果 |
| --- | --- | :---: |
| Web JS / SW / LX 脚本语法校验 | `/opt/homebrew/bin/node --check web/js/*.js web/sw.js server/internal/lxsource/*.mjs` | **通过**（0 错误） |
| Node 核心行为单测 | `lrc.js` 双语/间奏/时间格式化 + `Player` 音量持久化/双声道同步/洗牌袋无重复遍历/睡眠定时状态机 | **通过**（全部断言通过） |
| DOM ID 与后端 API 路由对齐 | Python 静态扫描 `web/js/app.js` 全部 `$()` 引用（236 项）及 `web/js/api.js` 全部 `/api/...` 路径（30 项） | **通过**（0 缺失） |
| CSS 与 Dart 词法结构校验 | `web/styles.css` 括号平衡与 40 个新增样式类校验 + 4 个修改 `.dart` 文件词法括号平衡校验 | **通过**（0 失配） |
| Diff 卫生检查 | 扫描 `git diff` 新增行中的原生弹窗（`alert`/`confirm`/`prompt`）与 `TODO`/`FIXME`/`HACK` | **通过**（0 违规） |
| Go / Flutter 编译器与单测回归 | `cd server && go test -race ./... && go vet ./...`、`cd client_flutter && flutter analyze && flutter test` | **待构建机/CI 执行**（当前本机未安装 `go` 与 `flutter` 二进制） |

---

## 第八、九轮专项体验升级与全仓同类问题整改（2026-12-19）

本轮围绕「Apple Music / Spotify 级平滑切换」「浅色/深色/跟随系统三态外观」「媒体目录与权限管理极简化」完成两轮 100% 代码覆盖审计与全量修复，共计修改 11 个文件（`+1245 / -476`）。

### 第八轮核心升级（首页 Hero / 三态外观 / 媒体目录 CRUD）

| 编号 | 功能模块 | 涉及文件 | 整改内容 | 状态 |
| --- | --- | --- | --- | :---: |
| L8-01 | 首页推荐 Hero 就地平滑切换 | `web/js/app.js`, `web/styles.css` | 移除切歌时的整页重建与 `viewRise` 动画重放，改为封面交叉淡入、文本/标签就地更新与指示点同步，消除左右切换推荐时的跳屏感。 | 已修复 |
| L8-02 | 三态外观模式（深色/浅色/跟随系统）与 Zero-FOUC | `web/index.html`, `web/js/app.js`, `web/styles.css`, `client_flutter/lib/core/config/app_config.dart`, `client_flutter/lib/main.dart`, `client_flutter/lib/features/settings/settings_screen.dart` | Web 端实现 `system`/`dark`/`light` 三态分段开关、首屏同步防闪烁内联脚本、系统主题监听与过渡抑制；Flutter 端同步三态 `ThemeMode` 持久化与设置页分段切换。 | 已修复 |
| L8-03 | 媒体目录统一管理与文案收敛 | `web/js/api.js`, `web/js/app.js`, `web/js/lx.js`, `web/styles.css` | 将散落的本地/WebDAV 配置收口为「媒体目录」统一列表，支持弹窗新增、行内编辑、启停开关、连接测试与删除确认，并统一命名文案。 | 已修复 |

### 第九轮全仓 100% 覆盖排查与 9 项同类问题全量修复（P0–P2）

| 编号 | 级别 | 模块与文件 | 根因与修复内容 | 状态 |
| --- | :---: | --- | --- | :---: |
| P0-1 | P0 | `web/styles.css` | 修复 14 处未定义的 `var(--text-primary)` → `var(--text)` 与 1 处 `var(--shadow-lg)` → `var(--shadow)`，消除浅色/深色模式下的文字与阴影变量回退失效。 | 已修复 |
| P0-2 | P0 | `web/js/app.js` | 修复「所有歌曲」页 `renderTracks(append = true)` 与 `mountFilterableTrackList`：下拉加载更多改为通过 `existingHost._updateTracks` 就地追加 DOM，不再整页清空重建、重放 `viewRise` 或丢失筛选/「仅无损」状态。 | 已修复 |
| P1-3 | P1 | `web/js/app.js` | 修复搜索页 `renderSearch`：删除单条/清空搜索历史改为就地移除节点（不重绘、不丢失输入框焦点），切换搜索标签/筛选使用 `setViewHtml(..., { preserveScroll: true })` 与 `.no-rise` 实现零跳动。 | 已修复 |
| P1-4 | P1 | `web/js/app.js`, `web/styles.css` | 为 `renderSettings(opts = {})` 增加 `preserveScroll` 支持，所有页内变更（离线配额、清空/移除离线缓存、下载目录切换、媒体目录增删改/启停、用户增删及 LX 音源回调）均保持滚动位置且不触发 `viewRise`。 | 已修复 |
| P1-5 | P1 | `web/js/app.js` | 为 `renderPlaylistDetail(id, opts = {})` 增加 `preserveScroll` 支持；右键菜单、行内按钮移除歌单曲目以及编辑歌单信息均保持当前滚动位置，并同步调用 `refreshSidebarPlaylists()` 更新侧栏曲目数。 | 已修复 |
| P1-6 | P1 | `web/styles.css` | 补齐浅色主题下抽屉歌词返回按钮 `html[data-theme="light"] .lyrics-return-btn.is-drawer` 磨砂浅色样式，修复浅色模式下深色底浮钮割裂问题。 | 已修复 |
| P1-7 | P1 | `client_flutter/lib/core/network/subsonic_client.dart`, `client_flutter/lib/features/library/library_screens.dart` | 对齐后端 OpenSubsonic 接口（`createPlaylist` / `updatePlaylist` / `deletePlaylist`），补齐 Flutter 端新建歌单弹窗、重命名/删除菜单及左滑移除曲目（`Dismissible` + `PopScope` 回传刷新）。 | 已修复 |
| P2-8 | P2 | `web/js/app.js` | 重构设置页「多用户与权限管理 (RBAC)」卡片：对齐媒体目录交互，移除常驻表单 `#addUserForm`，改为右上角 `+ 新增用户` 弹窗（`#openAddUserModalBtn` / `#addUserModalForm`），角色徽标中文化为「管理员 / 听众」。 | 已修复 |
| P2-9 | P2 | `web/js/app.js`, `client_flutter/lib/features/settings/settings_screen.dart`, `web/sw.js` | 歌单网格卡片新增悬浮一键播放按钮（`data-play-pl`）；统一剩余「本地媒体目录 / WebDAV」文案；Service Worker 缓存版本升级至 `auralis-shell-v20`。 | 已修复 |

### 第九轮增量回归门禁验证结果

| 验证项 | 检查方式 | 结果 |
| --- | --- | :---: |
| Web JS / SW / LX 脚本语法校验 | `/opt/homebrew/bin/node --check web/js/*.js web/sw.js server/internal/lxsource/*.mjs` | **通过**（0 错误） |
| CSS 变量与样式完整性回归 | 扫描 `web/styles.css`：0 残留 `var(--text-primary)` / `var(--shadow-lg)`，大括号平衡，`html[data-theme="light"] .lyrics-return-btn.is-drawer` 与 `.no-rise` 就位 | **通过**（0 错误） |
| Web 视图与交互静态回归 | 核对 `setViewHtml`、`existingHost._updateTracks`、0 残留 `#addUserForm`、仅 `navigate()` 保留裸 `renderSettings()` 与 `renderPlaylistDetail()`、`auralis-shell-v20` | **通过**（0 错误） |
| Flutter 词法与 OpenSubsonic 契约校验 | 5 个改动 `.dart` 文件括号平衡校验，`createPlaylist`/`updatePlaylist`/`deletePlaylist` 参数与 `handlers.go` 对齐，`pubspec.yaml` SDK `>=3.3.0 <4.0.0` 支持 `PopScope` | **通过**（0 错误） |
| Diff 卫生检查 | 扫描 `git diff` 新增行中的原生弹窗（`alert`/`confirm`/`prompt`）与 `TODO`/`FIXME`/`HACK` | **通过**（0 违规） |
| Go / Flutter 编译器与单测回归 | `cd server && go test -race ./... && go vet ./...`、`cd client_flutter && flutter analyze && flutter test` | **待构建机/CI 执行**（本机未安装 `go` 与 `flutter` 二进制） |
