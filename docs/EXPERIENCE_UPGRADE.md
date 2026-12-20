# Auralis 体验升级（基于逆向材料的 UI / 交互 / 状态流完善）

参考材料：`../Tunefuse/tunefuse-ui-clone/docs/{04-state-machines,05-interaction-spec,06-design-system,08-coverage-matrix}.md` 与 `../Tunefuse/spotify-inspired-app/materials/reports/{spotify-architecture-report,ui-surface-inventory}.md`。只使用其交互规格、页面结构和设计原则，不使用任何品牌素材或源码。

## 本次落地

### 1. 常驻 Now Playing 视图（三标签右侧栏）
- 左侧「探索」组新增「搜索」一级入口，与「现在就听」并列；原全局搜索框仍保留。
- 桌面端（≥1180px）首次打开默认显示右侧 Now Playing 视图；选择会被 `localStorage.openmusic-now-playing-view` 记住。
- 顶部栏新增「正在播放」按钮（`#nowPlayingViewBtn`）：从其他视图一键切回 Now Playing，再次点击隐藏；`aria-pressed` 同步。
- 三标签：正在播放 / 歌词 / 队列；保持原有歌词高亮与队列拖拽。

### 2. Now Playing 空态与艺人卡片
- 无播放歌曲时展示「开始聆听」空态和「播放全部歌曲」入口，不再是一句占位文本。
- 正在播放时新增「关于艺人」卡片：艺人头像、专辑数、曲目数、前 3 张专辑快捷入口、查看艺人入口。
- 艺人信息通过 `/api/artists/{id}` 加载并缓存于内存 `state.nowArtistCache`；请求带序号防过期响应回写。

### 3. 首次使用欢迎导览
- 首次打开（localStorage 无 `openmusic-welcome-guide-seen`）自动弹出 4 步引导：品牌欢迎 → 三栏布局 → 视觉风味 → 开始使用。
- 支持「上一步」「下一步」、步骤点、即时切换深色/浅色与强调色；完成写入 seen 标记。
- 用户菜单新增「欢迎导览」可随时重开。

### 4. 键盘快捷键补齐
- `⌘/Ctrl + ,` 直接打开「音源与设置」。
- `⌘/Ctrl + B` 切换侧边栏折叠。
- 快捷键说明弹窗同步列出。

### 5. 状态与可访问性
- 侧栏折叠、Now Playing 视图状态、欢迎导览已读均持久化。
- 新增按钮统一有 `aria-label` / `aria-pressed`，标题、hover、focus 状态继承既有设计 token。
- 加载中占位（`.now-about-loading`）使用无布局跳动的点状动画。



### 6. 搜索结果分类
- 搜索有结果时新增四枚 tab：全部 / 歌曲 / 专辑 / 艺人（`state.searchTab`）。
- 「艺人」结果复用艺人大卡（头像、专辑数、曲目数），点击进入 Artist 详情。
- 每个空分类给出对应的空态文案。

## 验证

```bash
node --check web/js/app.js web/js/*.js web/sw.js
cd server && go test ./... && go build ./...
```

已通过：全部 Go 包测试（api/auth/config/connect/lyrics/opensubsonic/scanner/store/transcode/webdav）与 `go build ./...`；Web 全部 JS 语法检查；本地 1440×900 浏览器交互走查（欢迎导览四步、默认 Now Playing、播放后艺人卡片、三标签切换、顶部按钮切换、⌘, / ⌘B）全部 PASS，0 page/console error。

## 改动文件

- `web/index.html`：顶部「正在播放」按钮、用户菜单「欢迎导览」
- `web/js/app.js`：drawer 默认显示与持久化、Now Playing 空态/艺人卡片、欢迎导览、快捷键
- `web/styles.css`：对应样式（`topbar-view-btn`、`now-about-*`、`welcome-*`、`now-empty`）
- `web/sw.js`：`auralis-shell-v8` → `v9`，确保升级后的静态资源进入新缓存
- `docs/screenshots/`：三张 1440×900 走查截图（欢迎导览 / 默认 Now Playing / 播放后艺人卡片）

## 欢迎导览与全栈音质体验升级（2026-12-19）

- **欢迎导览防重复弹出与居中/跳过**：在展示前同步持久化 `openmusic-welcome-guide-seen`（含无痕模式容错），居中弹层；顶部新增步骤进度与 `✕` 关闭按钮，所有非末页保留「跳过引导」，并支持键盘 `ArrowLeft` / `ArrowRight` / `Escape` 操作。
- **全局统一音质与下载降级确认（`web/js/quality.js`）**：
  - 本地、WebDAV 与 LX 在线音源共用同一套统一音质档位（`母带 / Hi-Res`、`无损品质`、`极高 320k`、`省流 128k`），由底层自动映射至后端串流或 LX 在线档位，不再按数据源重复配置。
  - 播放栏右侧提供常驻音质胶囊按钮与快捷浮层（切换播放音质即刻保持进度热重载）；本地 / WebDAV 曲目下载直接导出原文件，不额外配置本地下载音质；在线多码率音源下载若实际可用音质低于预期，默认弹窗询问「是否降级下载 XX 音质」（支持勾选「本次会话不再提示」或在设置页切换自动降级）。
  - `web/sw.js` 升级至 `auralis-shell-v16`（纳入 `/js/quality.js`）。

## Flutter 同步说明

`client_flutter/` 已同步收敛为单一「全局音质偏好（在线播放与离线缓存统一）」，新增 `reloadCurrentQuality()` 在切换音质时保持进度热重载，修复转码离线缓存的文件扩展名与配额估算，新增 `SubsonicClient.downloadUrl()` 对应服务端 `/rest/download.view`，并在 `SettingsScreen` 中补齐缓存配额上限选择器。

## 第六轮升级：首页去噪、下载直存私有本地库与音源无关资料库（2026-12-19）

- **首页概览卡移至设置页**：移除首页 `renderHome()` 底部的「曲目总数 / 专辑数量 / 艺人数量 / 音源连接」四格统计卡片，集中迁入「音源与设置」顶部的「曲库与音源概览」卡片并附带快捷扫描按钮。
- **在线下载直存私有本地曲库 + 单文件即时增量入库**：
  - 后端新增 `GET /api/download-targets`（检测已配置本地音源目录是否可写，并返回一级非隐藏子目录列表）与 `POST /api/lx/save-to-library`（严格防路径穿越校验，临时文件原子落盘，支持可选子文件夹与 `艺人/专辑` 自动归档，落盘后立即调用 `scanner.ScanLocalFile` + `store.UpsertTrack` 增量入库，无需全量扫描）。
  - 设置页新增「在线下载保存位置」卡片（支持在「保存到私有本地曲库」与「浏览器直接下载」间切换、区分可写与 `:ro` 只读目录、快捷子目录标签与实时路径预览）以及「添加本地目录音源」表单；若无任何可写本地目录，下载自动优雅回退为浏览器下载并给出提示。
- **资料库与音源解耦（换源不丢收藏 / 歌单 / 播放历史，支持在线曲目互动）**：
  - `TrackSnapshot` 轻量快照持久化在 SQLite（增量 `ALTER TABLE` 迁移 + `canonical_key` 自动回填）与 JSONStore 中；读取收藏、歌单、播放历史时按「精确 `track_id` → 规范化键 `normalize(artist)|normalize(title)` 最优音质重绑 → 离线占位曲目（`unavailable: true`）」三层动态解析。
  - 在线 LX 曲目支持直接收藏（`♡`）、加入歌单（`＋歌单`）与播放历史记录；原音源离线时列表保留曲目并标记「音源离线」，提供一键「重寻」跳转搜索，重新挂载或下载同名曲目后自动恢复可播。
  - `web/sw.js` 升级至 `auralis-shell-v17`。
