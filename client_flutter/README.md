# OpenMusic Flutter 跨平台客户端规划 (`client_flutter/`)

Phase 2 将在此目录构建基于 **Flutter** 的原生跨平台客户端（macOS / Windows / iOS / Android），通过标准 **OpenSubsonic API**（推荐 `f=json`）与 OpenMusic 服务端通信。

## 推荐目录结构

```text
client_flutter/
├── pubspec.yaml
├── lib/
│   ├── main.dart
│   ├── core/
│   │   ├── config/             # 服务器 URL、主题与缓存配置
│   │   ├── network/            # Dio + OpenSubsonic Token/Salt 鉴权拦截器
│   │   └── storage/            # Hive / Drift 离线元数据与缓存索引
│   ├── features/
│   │   ├── auth/               # 服务器连接、ping 校验与多账号切换
│   │   ├── library/            # 专辑网格、艺术家列表、曲目表、搜索
│   │   ├── player/             # 播放控制、队列抽屉、Mini/Full 播放器
│   │   ├── lyrics/             # .lrc 同步歌词滚动组件
│   │   └── settings/           # 音源信息、转码质量、离线缓存管理
│   └── shared/
│       └── theme/              # Apple Music 风格配色与毛玻璃组件
└── test/
```

## OpenSubsonic 接入要点

1. **鉴权参数生成**（每个请求附带）：
   - `u`: 用户名
   - `s`: 随机 salt（6-12 位字母数字）
   - `t`: `md5(password + salt)`（小写十六进制）
   - `v`: `1.16.1`
   - `c`: `openmusic-flutter`
   - `f`: `json`
2. **核心接口**：
   - 启动检查：`GET /rest/ping.view`
   - 专辑列表：`GET /rest/getAlbumList2.view?type=newest&size=50`
   - 艺术家索引：`GET /rest/getArtists.view`
   - 搜索：`GET /rest/search3.view?query=<keyword>`
   - 封面：`GET /rest/getCoverArt.view?id=<coverArtId>&size=512`
   - 播放流：`GET /rest/stream.view?id=<songId>`（服务端支持 HTTP Range，可直接交给 `just_audio` 流式播放）
3. **推荐依赖**：
   - `just_audio` + `audio_service`（后台播放、通知栏、锁屏与桌面媒体键）
   - `dio`（HTTP 客户端）
   - `riverpod`（状态管理）
   - `cached_network_image`（封面缓存）
   - `crypto`（生成 Subsonic MD5 Token）

## 跨平台音频注意事项

- **iOS**：在 `Info.plist` 中开启 `UIBackgroundModes` 的 `audio`，并在 `AppDelegate` 配置 `AVAudioSessionCategoryPlayback`。
- **macOS**：如需连接局域网 HTTP Alist/OpenMusic 服务，需在 Sandbox entitlements 中启用 `com.apple.security.network.client`。
- **Android**：使用 `media3` / `audio_service` 前台服务声明 `FOREGROUND_SERVICE_MEDIA_PLAYBACK`。
- **Windows**：推荐搭配 `just_audio_media_kit` 或 `audioplayers` 处理 FLAC/Opus 解码。
