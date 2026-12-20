# 懒猫微服（LazyCat Microserver）部署与适配指南

Auralis 支持作为懒猫微服原生 `.lpk` 应用部署，与标准 Docker Compose 共享同一套镜像与源码（单容器、纯 Go `CGO_ENABLED=0`、SQLite + `ffmpeg` + `nodejs`）。

## 设计原则（代码与个人配置分离）

- 本目录（`deploy/lazycat/`）仅包含**通用、参数化、无个人域名和凭据**的打包模板与构建脚本。
- 真实的 `package_id`、`registry.lazycat.cloud/...` 镜像地址、公网域名、FRP/反代配置与管理员密码均通过外部 `--profile <json>`（不提交至 Git）注入。
- 默认开启 `API_AUTH_ENABLED=true`；当 `/data/credentials/admin-password` 不存在时，容器入口脚本会自动生成 18 字节随机密码并写入该文件（权限 `600`），避免在清单中写死明文密码。

## 构建步骤

### 方式 A：GitHub Actions 流水线（推荐）

仓库已提供 [`.github/workflows/server-release.yml`](../.github/workflows/server-release.yml)：

1. 在仓库 Secrets 中配置 `LAZYCAT_USERNAME` 与 `LAZYCAT_PASSWORD`（可选；不配置时仅构建推送 GHCR）。
2. 推送 `v*` 标签或在 Actions 页面手动运行 `Build Server Image & Mirror to LazyCat`。
3. 流水线会自动：
   - 跑服务端测试 `go test -race ./...` 并校验懒猫脚本；
   - 构建并推送 `ghcr.io/<owner>/auralis:<version>`（及 `:latest`）；
   - 调用 `lzc-cli appstore copy-image` 转存到 `registry.lazycat.cloud`；
   - 上传 `IMAGE-amd64.txt`、`image-amd64.json` 与通用 `.lpk` Artifact。
4. 使用你本地私有的 `profile.json` 和 Artifact 中的 `registry.lazycat.cloud/...` 镜像地址，即可在 1 秒内打出带个人生产域名的 `.lpk` 并安装/升级。

### 方式 B：本地手动构建

1. 构建 `linux/amd64` 镜像并转存到懒猫私有仓库（`registry.lazycat.cloud/<account>/...`）：

   ```bash
   docker buildx build --platform linux/amd64 -t ghcr.io/<owner>/auralis:1.0.0 --load .
   # 推送源仓库后，使用 @lazycatcloud/lzc-cli copy-image 转存至 registry.lazycat.cloud
   ```

2. 准备外部 `profile.json`（示例，不要提交到仓库）：

   ```json
   {
     "package_id": "cc.example.auralis",
     "version": "1.0.0",
     "subdomain": "auralis",
     "image": "registry.lazycat.cloud/<account>/auralis:<tag>",
     "admin_user": "admin",
     "public_url": "https://auralis.example.com",
     "allowed_origins": "https://auralis.example.com,https://auralis.<box>.heiyu.space",
     "lyrics_scraper_enabled": true,
     "music_bind": "/lzcapp/run/mnt/home/<user>/Music:/music",
     "puid": 0,
     "pgid": 0
   }
   ```

   > 说明：懒猫构建默认启用 `AUTO_DETECT_LAZYCAT_MUSIC=true` 与 `puid=0`、`pgid=0`：若未显式指定 `music_bind`（`/music` 为空），启动时会自动探测并使用用户网盘 `Music` 目录（优先 `/lzcapp/run/mnt/home/Music`，其次顶层 `/lzcapp/run/mnt/home/*/Music`，不做递归扫描），若不存在则回退到 `/lzcapp/var/music`。如需严格限定单个目录或只读权限，可显式填写 `music_bind`（以及按需设为 `puid: 10001, pgid: 10001`）。

3. 生成并校验 `.lpk`（默认复用 `client_desktop/src-tauri/icons/icon.png`）：

   ```bash
   python3 deploy/lazycat/build-lpk.py \
     --profile /path/to/profile.json \
     --lzc-cli-root /path/to/@lazycatcloud/lzc-cli
   ```

4. 使用 `lpk-manager install <path-to.lpk>` 安装或原地升级。

## 第三方客户端与公网直连

- `https://<subdomain>.<box>.heiyu.space` 默认受懒猫微服登录网关保护，适合浏览器 / PWA 使用。
- 若需 OpenSubsonic 第三方客户端（Feishin / Symfonium / Amperfy 等）或 Auralis 桌面端外网无感直连，建议在微服通过 `override` 文件仅向回环发布容器 `8080` 端口，再经 FRP / 反向代理暴露独立 HTTPS 域名，并确保反代透传：
  - `X-Forwarded-Proto: https`（用于设置 `Secure` 会话 Cookie）
  - WebSocket `Upgrade` / `Connection`（用于 `/api/ws/connect`）
  - `proxy_buffering off` / `proxy_request_buffering off`（用于音频 `Range` 与大文件下载）

## 后续开发兼容性底线

见仓库根目录 [`AGENTS.md`](../AGENTS.md)。
