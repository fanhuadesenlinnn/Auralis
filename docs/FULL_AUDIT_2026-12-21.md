# Auralis UI 审计复核与修复记录（2026-12-21）

依据 2026-12-21 的六路只读复核（CSS token / 层级几何 / 交互逻辑 /
CSS-DOM 契约 / 响应式无障碍 / headless Chrome 实测），完成以下修复。

## 高优先级修复

- 补齐 8 个被引用却从未定义的 CSS token：`--bg-soft`、`--surface-elevated`、
  `--border-strong`、`--shadow-md`、`--shadow-lg`、`--surface-hover`、`--content-pad`，
  并修正 `--player-height` → `--player-h`、`--mobile-nav-height` → `--mobile-nav-h`
  （含移动端两处）。修复 EQ/下载队列/接管栏/歌词搜索等弹窗的透明、无边框、无阴影。
- 完成 `data-theme` × `data-accent` 四套 token：Apple 暗/亮（crimson）、
  Spotify 暗/亮（emerald）。提升深/浅文字的对比度（`--text-tertiary`、
  浅色 accent），加入 `--accent-ink` 解决 Spotify 绿底白字对比度不足，
  增加 `--btn-radius` 苹果圆角 / Spotify 胶囊、侧栏激活态、移除 play-btn 悬停变红。
- 把 `#toast` 从 `.app-shell`（z-index:1 的 stacking context）移到 body 级，
  并用 `top:64px` 避开顶栏；`.audio-eq-popover` 的 160 → 140，低于
  `.stage-overlay` 的 150；topbar 打开子弹层时用 `:has()` 提到 270，
  解除其 stacking context 对 user-menu(260)/dl-queue(150) 的困住。
- 修复 960px 边界：`innerWidth >= 960` → `> 960`（CSS 的 max-width:960 含 960）。
- 新增 `closeAllPopovers(except)` 并接入所有 popover 开关、navigate、clearSessionUI、
  openStage、openCmdPalette；`Escape` 只关最上层（弹窗优先于 stage），
  并补上 connect/userMenu 的关闭；补 4 个 trigger 的 aria-expanded 同步。
- remote banner：只认 devices 里 active 的 device（不再使用过期的
  `rs.activeDeviceId`）；离线/设备消失时清 `state.remoteState`；新增 ✕ dismiss
  (`state.remoteBannerDismissedKey`)；相同 banner 不再每 4s 重写 innerHTML。
- 3 个永不命中的 data-* 事件委托已从死代码中清理（见 git log）。

## 细节修复

- `.eq-bars` 动画仅在 `html.is-playing` 时运行；补 `.ctrl-btn:active` /
  `.play-btn:active` 按压反馈；移动端隐藏 #audioEqBtn / #lyricsToggleBtn /
  #queueToggleBtn；thead sticky top 计入 safe-area；移动 stage-grid 改 100dvh；
  `.stage-overlay` 锁暗色局部 token，杜绝亮色主题泄漏。
- 9+1 处 <12px 字号恢复至 12px（含 app.js:6399 内联）；`.section-head-row` →
  `.section-header`；`.lx-row-check` 在 ≤720 的 grid 中补 `grid-area: check`。
- 浅色主题下硬编码语义色补充 AA 可读的覆盖值；暗色 `--text-tertiary` 透明度
  0.44→0.52，浅色 0.46→0.62。
- service worker `auralis-shell-v30` → `v31`，保证旧客户端拿到新的静态资源。

## 验证

- `node --check web/js/*.js web/sw.js`：通过。
- `web/styles.css` 花括号 1119/1119 配对；无 CSS 侧未定义变量（余下 6 个
  --line-progress / --buffered / --word-p / --dot-p / --mx / --my 均由 JS setProperty）。
- headless Chrome 1440×900 实测：`#audioEqPopover` bottom=94px、background 非透明、
  border 1px、z=140；`#remoteControlBanner` bottom=90px、z=95；toast 父级为 BODY；
  四主题 token 解析为预期值；页面 load 无 runtime exception。
