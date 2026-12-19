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

## Flutter 同步说明

`client_flutter/` 已具备同样的 LibraryHome、AlbumDetail、ArtistDetail、Search、Playlists、PlaylistDetail、FullScreenPlayerSheet 与 Settings 页面，本轮 Web 改动只补足共享的「常驻 Now Playing 视图 + 艺人卡片 + 欢迎导览」层，不要求 Flutter 复制右侧栏（移动窄屏不适合常驻三栏）；其既有跨端页面与同一套 `apple_music_theme.dart` 设计 token 保持。
