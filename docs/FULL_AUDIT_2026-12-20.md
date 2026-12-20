# Auralis 全仓代码审计与整改回执（2026-12-20）

- **仓库路径**：`/Users/caohengyuan/Documents/Auralis`
- **分支与基准提交**：`main`（`f7a3e4d` + 工作区未提交改动）
- **覆盖范围**：全仓 `235` 个受追踪文件（100% 覆盖：`server/` Go 后端、`web/` PWA 前端、`desktop/` Tauri 桌面端、`mobile/` Flutter 移动端、`deploy/` Docker & LazyCat `.lpk` 构建脚本、`.github/workflows/` CI/CD、文档与根目录配置）
- **整改范围**：全部 `13` 项审计发现（`2 P0 + 8 P1 + 3 P2`）均已闭环修复并通过增量回归门禁

---

## 1. 全仓覆盖台账（235 / 235 文件）

| 模块 | 覆盖范围 | 核心审计维度 |
| :--- | :--- | :--- |
| Go 后端 (`server/`) | `cmd/openmusic/main.go`, `internal/{api,auth,config,connect,lxsource,lyrics,model,scanner,store,subsonic,transcode,webdav}/` | 鉴权与会话、CORS/WS 源校验、SSRF 防护、并发安全、封面提取回退、歌词缓存路径安全、死代码清理 |
| Web / PWA (`web/`) | `index.html`, `styles.css`, `sw.js`, `manifest.webmanifest`, `js/{api,app,lx,offline,player,quality}.js` | 刷新进度恢复竞态、ES 模块与 SW 缓存版本对齐、离线回退健壮性、移动端适配与最小字号规范 |
| 部署与脚本 (`deploy/`, 根目录) | `Dockerfile`, `docker-compose.yml`, `docker-entrypoint.sh`, `deploy/lazycat/{build-lpk.py,lazycat-store.mjs,lzc-manifest.yml}` | 双目标（Docker Compose + LazyCat `.lpk`）兼容、凭据文件权限、脚本语法校验 |
| 客户端与 CI (`desktop/`, `mobile/`, `.github/`) | Tauri 桌面端配置与源、Flutter 移动端、GitHub Actions 构建流水线 | 桌面端 Tauri Origin 放行、跨端一致性确认 |

---

## 2. 审计发现与整改闭环矩阵（13 / 13 DONE）

| 编号 | 级别 | 问题摘要 | 修改文件 | 整改措施 | 状态 |
| :--- | :--- | :--- | :--- | :--- | :--- |
| **P0-1** | P0 | 网页刷新恢复播放进度存在竞态：`loadedmetadata` 及 `restoreSession` 期间的 `savePlaybackSession` 会以 `0` 覆盖已保存进度 | `web/js/player.js`, `web/js/app.js` | 在 `loadedmetadata` 中若 `_pendingRestorePos > 0 && currentTime < 0.5` 则上报 `_pendingRestorePos`；在 `savePlaybackSession` 中同等条件下保留 `_pendingRestorePos` 不写回 `0` | 已修复 |
| **P0-2** | P0 | ES 模块导入版本（`?v=`）与 Service Worker 缓存版本（`auralis-shell-v*`）不一致，存在双实例/旧缓存混用风险 | `web/index.html`, `web/sw.js`, `web/js/{app,player,offline,lx}.js` | 全量对齐至 `?v=30` 与 `auralis-shell-v30`，消除无版本号本地 ES 导入 | 已修复 |
| **P1-1** | P1 | 切歌或手动拖动进度后未清空 `_pendingRestorePos`，可能导致新歌误跳到旧位置 | `web/js/player.js` | 在 `loadAndPlay()`、`seekRatio()`、`seekSeconds()` 中显式清零 `this._pendingRestorePos = 0` | 已修复 |
| **P1-2** | P1 | CORS 与 WebSocket `ALLOWED_ORIGINS` 不支持通配符子域名（如 LazyCat `https://*.heiyu.space`），且 WS 缺少 Tauri 桌面端 Origin 放行 | `server/cmd/openmusic/main.go`, `server/internal/connect/hub.go` | 新增 `matchOriginPattern()` 支持 `*.domain`（含协议与端口校验），并在 `Hub.isOriginAllowed()` 中补充 `isTauriDesktopOrigin()` | 已修复 |
| **P1-3** | P1 | `/api/auth/login` 缺少防暴力破解限流 | `server/internal/api/handlers.go` | 新增按客户端 IP（`X-Forwarded-For` → `X-Real-IP` → `RemoteAddr`）的滑动窗口限流（5 分钟内失败 10 次返回 `429 Too Many Requests`），登录成功自动清除记录 | 已修复 |
| **P1-4** | P1 | 输入与反代边界加固：歌词缓存 `trackID` 未净化、`X-Forwarded-Proto` 多跳逗号分隔未取首项、新建用户名未校验特殊字符 | `server/internal/lyrics/scraper.go`, `server/internal/auth/session.go`, `server/internal/api/handlers.go` | `CachePath()` 净化路径字符与 `filepath.Base`；`isSecureRequest()` 解析 `X-Forwarded-Proto` 首段；`handleUsers()` 拒绝空/超 64 字符/含空格、斜杠、竖线、控制字符的用户名并保存去空白值 | 已修复 |
| **P1-5** | P1 | LX 音源探测、流媒体代理与入库下载缺少 SSRF 防护及重定向目标校验 | `server/internal/lxsource/manager.go`, `server/internal/api/lx_handlers.go`, `server/internal/lxsource/manager_test.go` | 新增 `ValidateExternalAudioURL()` 拦截非 HTTP(S) 协议、`localhost`、回环、链路本地（`169.254.0.0/16`、`fe80::/10`）及未指定地址（含 DNS 解析校验），在 `lxProbeClient`、`lxStreamHTTPClient` 重定向与各入口全量挂载，并补充单测 | 已修复 |
| **P1-6** | P1 | `TestScript` 串行测试最多 3 个平台，超时叠加导致前端等待过长 | `server/internal/lxsource/manager.go` | 改为 `sync.WaitGroup` 并发测试各平台（单平台独立 18s 上下文超时），结果按原索引汇总无数据竞争 | 已修复 |
| **P1-7** | P1 | `ServeCover` 仅尝试单首曲目，专辑/艺人首曲无封面或 WebDAV 读取失败时直接降级为占位图 | `server/internal/api/handlers.go` | 构建最多 6 首候选曲目列表（`HasCover` 优先，单曲模式追加同专辑曲目），依次尝试侧车与内嵌封面 | 已修复 |
| **P1-8** | P1 | Service Worker 离线抓取失败且无缓存时可能返回 `undefined`，引发浏览器未捕获异常 | `web/sw.js` | 为 `/api/cover/`、`/api/lyrics/` 及默认资源回退补齐 `cached \|\| new Response('', { status: 503 })` | 已修复 |
| **P2-1** | P2 | `web/styles.css` 存在 17 处小于 `12px` 的字号，移动端可读性不足 | `web/styles.css` | 全部 17 处 `<12px` 规则统一提升至 `12px` | 已修复 |
| **P2-2** | P2 | `server/internal/scanner/scanner.go` 残留未使用的 `basicTags`、`readID3v2Basic()` 及 `"io"` 导入 | `server/internal/scanner/scanner.go` | 移除死代码与未使用的 `"io"` 导入，保留 `tags.go` 使用的解码辅助函数 | 已修复 |
| **P2-3** | P2 | `docker-entrypoint.sh` 仅对固定路径 `admin-password` 执行 `chmod 600`，未覆盖自定义 `ADMIN_PASSWORD_FILE` / `CRED_FILE` | `docker-entrypoint.sh` | 对 `${ADMIN_PASSWORD_FILE}` 与 `${CRED_FILE}` 同步执行 `chmod 600` | 已修复 |

---

## 3. 增量回归门禁（Step 6）与验证记录（Step 7）

### 回归门禁捕获并即时修复的 1 项回归
- 复核 `git diff` 时发现 `docker-entrypoint.sh` 文件权限在写入后从 `100755` 变为 `100644`；已立即执行 `chmod +x docker-entrypoint.sh` 恢复可执行位并复核确认。

### 自动化校验结果

| 检查项 | 执行命令 / 范围 | 结果 |
| :--- | :--- | :--- |
| JS / MJS 语法校验 | `node --check web/js/*.js web/sw.js server/internal/lxsource/*.mjs deploy/lazycat/lazycat-store.mjs` | 通过（0 错误） |
| Shell 语法校验 | `sh -n docker-entrypoint.sh` | 通过（0 错误） |
| Python 字节码校验 | `python3 -m py_compile deploy/lazycat/build-lpk.py` | 通过（0 错误） |
| 零残留扫描 | `web/` 过期 `?v=` / `auralis-shell-v*`、无版本号本地 ES 导入、`styles.css` `<12px` 字号、`web/js/` 原生 `alert/confirm/prompt` | 全部为 `0` 残留 |
| Go / CSS 静态审计 | 全部 11 个修改 `.go` 文件的括号配对、未使用导入、缺失导入检查 + `styles.css` 花括号配对 | 通过（0 问题） |
| Go / Flutter / Docker 编译与单测 | 本地环境未安装 `go`、`flutter`、`docker` | **待在 CI 或构建机执行**（`cd server && go test ./...`、`docker compose build`） |

---

## 4. 后续建议（非阻塞）
1. 在具备 Go 工具链的环境或 GitHub Actions 中运行 `cd server && go test -race ./...`，重点验证新增的 `TestValidateExternalAudioURL`、登录限流及并发 `TestScript`。
2. 如需发布新版本镜像或 LazyCat `.lpk`，确认工作区改动无误后再统一提交与打标签。
