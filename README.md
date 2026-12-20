# Auralis

自托管的个人音乐服务器，Go 后端单容器运行，带内置 Web 播放器、PWA 离线播放、Windows / macOS 桌面客户端，以及完整的 OpenSubsonic 接口兼容。

适合把 NAS 或服务器上的本地曲库、Alist / OpenList WebDAV 音乐统一管起来，在电脑、手机和平板上随时听。

## 主要功能

- **多音源统一扫库**：支持本地目录（MP3 / FLAC / M4A / WAV / OGG / AAC / OPUS）和标准 WebDAV（Alist、OpenList、Nextcloud 等），纯 Go 解析内嵌标签与封面。
- **在线歌词与落盘**：支持同目录 `.lrc` 歌词读取，缺少时可自动通过 LrcLib 刮削缓存；下载歌曲到本地曲库时支持同步保存同名 `.lrc` 文件。
- **可选 LX 自定义音源**：可在设置中按需导入 LX Music 规则脚本，支持在线搜索、按音质试听与下载，详见 [`docs/LX_SOURCE.md`](docs/LX_SOURCE.md)。
- **实时转码与流畅播放**：原文件支持 HTTP Range 直出，弱网下可通过 FFmpeg 实时转码（Opus / MP3）；Web 端内置无缝切歌（Gapless）、淡入淡出、ReplayGain 响度均衡及多端 WebSocket 播放接管。
- **PWA 离线缓存**：可将常听曲目（含音频、封面、歌词）缓存到浏览器本地，断网或服务端不可达时自动切换至离线曲库继续播放。
- **账户与权限隔离**：默认开启登录鉴权（HttpOnly Cookie 会话），支持管理员与普通听众两种角色；同时完整兼容 OpenSubsonic `/rest/` 协议，可直接接入 Feishin、Symfonium、Amperfy、Substreamer 等客户端。
- **轻量单容器存储**：默认使用纯 Go SQLite（WAL + FTS5 全文检索），零外部数据库依赖，启动即用。

## 快速部署（Docker Compose）

所有配置、数据库和曲库目录都集中在 `docker-compose.yml` 同一目录下，方便备份和整目录迁移：

```text
.
├── docker-compose.yml
├── .env          # 你的部署配置（从 .env.example 复制）
├── data/         # SQLite 数据库、会话密钥、缓存与脚本数据
└── music/        # 本地音乐目录
```

启动步骤：

```bash
cp .env.example .env
# 至少修改 .env 里的 ADMIN_PASSWORD；如果仅在局域网 IP 直接访问，把 BIND_HOST 改成 0.0.0.0
mkdir -p music data

# 把音乐文件放进 ./music 后启动
docker compose up -d --build
```

默认只监听 `127.0.0.1:8080` 且开启登录验证（`API_AUTH_ENABLED=true`）。启动后打开对应地址，用 `.env` 中设置的管理员账号登录即可。

- 健康检查：`/api/health`
- OpenSubsonic 地址：直接填你的服务根地址（客户端会自动请求 `/rest/*.view`）

### 公网域名与 HTTPS

公网访问建议前置 Caddy 或 Nginx 做反向代理并启用 HTTPS，仓库已提供现成配置模板 [`deploy/Caddyfile.example`](deploy/Caddyfile.example)。

上线前建议检查 `.env` 中的这几项：

```env
BIND_HOST=127.0.0.1
ADMIN_USER=admin
ADMIN_PASSWORD=换成高强度密码
PUBLIC_URL=https://music.example.com
ALLOWED_ORIGINS=https://music.example.com
API_AUTH_ENABLED=true
```

> 首次启动后如果修改了 `.env` 中的 `ADMIN_PASSWORD`，重启容器会自动同步到数据库，并使旧设备的登录 Cookie 失效。

## 客户端使用

- **浏览器 / PWA**：直接访问服务端地址即可使用；在 Chrome / Edge / Safari 中选择「安装应用」或「添加到主屏幕」，即可作为独立窗口运行并支持离线缓存播放。
- **Windows / macOS 桌面应用**：`client_desktop/` 基于 Tauri v2 封装，首次打开输入你的服务端地址即可连接，支持菜单栏快速切换服务端地址。
  - 推送 `v*` 标签（如 `git tag v1.0.0 && git push origin v1.0.0`）时，GitHub Actions 会自动编译 macOS `.dmg` 与 Windows `.msi` / `.exe` 并生成 Draft Release。
  - 也可以在 GitHub Actions 页面手动触发 `Build Desktop Installers` 直接下载构建产物。
- **移动端与其他客户端**：可通过 OpenSubsonic 接入任意第三方客户端，或基于仓库内的 `client_flutter/` 自行构建。

## 本地开发

后端（需要 Go 1.22+）：

```bash
cd server
go test -race ./...
go run ./cmd/openmusic
```

桌面端（需要 Node.js 20+ 与 Rust）：

```bash
cd client_desktop
npm install
npm run dev
```

Flutter 客户端（需要 Flutter 3.22+）：

```bash
cd client_flutter
flutter pub get
flutter test
flutter run
```

## 目录结构

```text
.
├── Dockerfile                  # 多阶段镜像构建（Go + Alpine + FFmpeg + Node.js）
├── docker-entrypoint.sh        # 容器权限初始化入口
├── docker-compose.yml          # 单目录集中式 Compose 编排
├── .env.example                # 环境变量配置模板
├── deploy/                     # 反向代理示例（Caddyfile.example）
├── server/                     # Go 后端（REST API / OpenSubsonic / WebDAV / 转码 / WS）
├── web/                        # 原生 JS Web 播放器与 PWA Service Worker
├── client_desktop/             # Tauri v2 桌面端外壳（Windows / macOS）
├── client_flutter/             # Flutter 跨平台客户端源码
└── docs/                       # 架构设计、LX 音源说明与记录文档
```
