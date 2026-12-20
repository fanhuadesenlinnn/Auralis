# LX 音乐源（可选在线源）

Auralis 现在可以把 [lx-music-desktop](https://github.com/lyswhut/lx-music-desktop) 风格的「自定义源」JavaScript 脚本当成可选在线检索/解析源。

## 配置入口

`设置（右上角头像） → 音源与设置 → LX 音乐源`

- 总开关：默认关闭；关闭时搜索页不会出现「在线音源 · LX」，现有界面完全不变
- 脚本 URL 输入 + 导入；`示例源` 可一键导入：
  - `https://raw.githubusercontent.com/pdone/lx-music-source/main/fish/latest.js`
  - `https://raw.githubusercontent.com/pdone/lx-music-source/main/suyin/latest.js`
- 已导入脚本卡片：名称、版本、描述、平台能力（播放/搜索）、音质清单、启用/停用、重载、删除
- 状态存储：`DATA_DIR/lx/sources.json`，脚本原文：`DATA_DIR/lx/scripts/<id>.js`

## 协议兼容

Auralis 的 `server/internal/lxsource/host.mjs` 在 Node `vm` 里提供 LX 宿主 API：
`globalThis.lx = { EVENT_NAMES, on, send, request, utils }`。

- `inited` → 记录 `sources`：key / name / actions / qualitys / features / defaultQuality / supportSearchSuggestions
- `request` → 调用脚本 handler `{source, action, info}`
  - `action: 'musicUrl'` → 返回 URL（支持 `{url: ...}` 或字符串）
  - `action: 'search'` → 返回数组 `[{name, singer, albumName, id, source, interval, meta}]`
- 音质按 `inited` 的 `qualitys` 动态列出（不限于官方文档四档，suyin 的 hires/atmos/master 也支持）
- 解析失败会按音质从高到低回退；返回结果中的实际 `quality` 会反馈给 UI
- 兼容补丁：`oiapi.net/api/Music_163` 现在把结果放到 `data.items[]`，host 会把第一条折回 `data`，让 suyin 的网易分支继续可用；实测 kw/kg/tx/wy/mg 五源首条结果 `musicUrl` 均可解析
- 支持 `showConfigView`：当前 Auralis 不弹脚本自定义配置窗口（suyin 的 QQ Key 使用脚本内置默认值）

## API

- `GET  /api/lx/status` → `{enabled, nodeAvailable, scripts}`
- `POST /api/lx/toggle` → `{enabled:bool}`
- `GET  /api/lx/sources` → state
- `POST /api/lx/sources` → `{url}` 或 `{script}` 导入并 probe
- `POST /api/lx/sources/{id}/reload | /toggle`，`DELETE /api/lx/sources/{id}`
- `GET  /api/lx/search?q=周杰伦&limit=20` → `{results:[{token,name,singer,albumName,interval,source,sourceName,scriptId,scriptName,cover}],total,errors?}`
- `POST /api/lx/resolve` `{token,quality}` → `{url,streamUrl,quality,scriptId,source}`；`streamUrl=/api/lx/stream?token=...`（音质回退按所选档位平滑向下逐级降级，再视需要尝试更高可用档位）
- `GET  /api/lx/stream?token=...` → 服务端代理远端音频（独立 `ResponseHeaderTimeout: 30s`、无总时长截断，透传 `Range`），加 `&download=1` 触发附件下载并按实际音质 / `Content-Type` 自动补齐音频扩展名；前端跟随全局统一音质偏好（`web/js/quality.js`），在线下载若实际可用音质低于预期默认弹窗询问用户是否降级下载
- `POST /api/lx/save-to-library` → `{token, streamToken, quality, sourceId, subDir, organizeByArtistAlbum, title, artist, album, duration, cover}`，将在线音频直接原子落盘至所选可写本地音乐库目录（带严格目录前缀穿越校验），并立即调用单文件扫描器增量入库返回 `201 Created` `{track, savedPath, relativePath, sourceId, sourceName, quality, bytes}`
- `GET  /api/download-targets` → 返回已配置的本地音源目录及其 `writable` / `readOnly` 状态与一级子目录列表，供前端「在线下载保存位置」选择

## 搜索与专辑（与 LX Music 搜索对齐）

- 普通搜索仍先显示本地曲库结果；启用后，页面底部出现「在线音源 · LX」区
- **搜索不依赖脚本的 `search` action**：按 lx-music-desktop 的 `src/renderer/utils/musicSdk/*/musicSearch.js` 移植了 5 个内置搜索源（kw/kg/tx/wy/mg）到 `server/internal/lxsource/builtin_search.mjs`，和 LX 的「全部」搜索一样五个源并发、每源每页 30 条、按来源 tab 切换、可「加载更多」
- 实测 `Q=周杰伦` 第 1 页：**189 条**（酷我 30 / 酷狗 41 / QQ 30 / 网易 30 / 咪咕 58），总约 **5209 条**；旧版只用了 suyin 非标准 search action（实际只返回 4 条）
- 播放时再用 LX custom source 的 `musicUrl` action 解析：按 source 选择 enabled 且声明该 source 的脚本（suyin kw/tx/wy/mg；fish kw/kg/tx/wy/mg），依次尝试所有脚本/音质
- 在线结果支持直接收藏、加入歌单与播放历史记录（持久化轻量曲目快照，与音源解耦），并可按设置一键保存到私有本地音乐库自动增量入库；「专辑分组」是按 `albumName` 的 chips 聚合，不是完整 album API
- 搜索源 tabs 对应 LX 的 source tabs（全部 / 酷我 / 酷狗 / QQ / 网易 / 咪咕）
- 「全部」tab 结果按 LX 的 `similar()` 字符串相似度排序（`server/internal/lxsource/manager.go` 的 `lxSimilar`）；按 source tab 时保留该源自身顺序

## 限制

- `fish_music` 的 `inited` 只声明 `musicUrl`（无 `search`），但前端与服务端统一走内置 5 源（kw/kg/tx/wy/mg）搜索，因此仅启用 `fish_music` 时同样支持在线搜索与 URL 解析
- 两个脚本是第三方代码，会调用第三方接口；脚本在 Node VM 里运行（无 fs 访问，HTTP 只走 host 的 request），出问题可在设置页停用/删除
- 解析出的 URL 会过期；当前成功结果缓存于内存（重启失效），流 token 30 分钟后过期，过期后重新搜索即可
- Docker 镜像需 Node 18+：Dockerfile 已加 `apk add nodejs`（本地开发环境已有 node）
