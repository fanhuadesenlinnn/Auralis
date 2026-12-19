# Auralis Visual Showcase Upgrade

参考材料（不是照抄品牌/素材，只是取设计系统与交互原则）：
- `../Tunefuse/tunefuse-ui-clone/docs/06-design-system.md`：artwork palette、motion、elevation、easing、reduced motion
- `../Tunefuse/tunefuse-ui-clone/docs/05-interaction-spec.md`：hover play、card lift、equalizer state
- `../Tunefuse/spotify-inspired-app/materials/reports/ui-surface-inventory.md`：首页 hero/卡片货架、Now Playing 视图

## 本轮新增效果

### Home Hero Spotlight
- 首页顶部从纯标题升级为 270px 级 Spotlight： blurred cover 背景、深色面纱、kicker（精选专辑 · FOR YOU）、大号 display type、年份/曲目数、主副 CTA
- 右侧旋转封面卡，hover 时回正放大；鼠标在 hero 上移动时更新 `--mx/--my`，产生随指针移动的 radial glow
- 「立即播放」调用 `api.album(id)` 后 `player.playQueue`；「查看专辑」跳转 Album 详情

### Artwork-driven ambient aurora
- `#ambient-aurora` 固定层：两团 52vw 的 ambient-rgb 径向 blob，`auroraA/auroraB` 26–32s 缓慢漂移/缩放
- 与现有 `applyAmbientFromCover` 共用 `--ambient-rgb`，切歌/封面变化时自动换色
- `.main-content` 顶部渐变之上叠一层鼠标跟随的 hero light

### Motion（受 reduced-motion 保护）
- `#viewContainer > *` 统一 `viewRise` 入场（0.38s，nth-child 40/80/120ms 错峰）
- `.album-cover-wrap img` hover 1.065 zoom + saturate + glass sheen；`.album-card` hover 抬升 4px + 阴影
- `html.is-playing`：Now Playing 封面 7s 上下浮动、Player 封面呼吸阴影、Stage 封面 9s 浮动
- 全局 `:focus-visible` outline；`prefers-reduced-motion: reduce` 全部动画降级到 .01ms

### 文件
- `web/index.html`: 增加 `.ambient-aurora`
- `web/js/app.js`: `renderHome()` home hero DOM/事件/pointer glow；`onStateChange` 切换 `html.is-playing`
- `web/styles.css`: 末段完整视觉层（tokens `--ease-out/--ease-spring`, aurora, hero, viewRise, artwork hover, playing breathing, reduced motion）

### 验证
- `node --check web/js/app.js` 通过
- 1440×900 screenshot: `docs/screenshots/06-home-hero-spotlight.png`
- 点击 hero 的「立即播放」：`#playerTitle=Blue Horizon`, readyState=4, currentTime≈0.95s, `html.is-playing=true`；「查看专辑」→ viewTitle `Skyline`；0 console/page error
