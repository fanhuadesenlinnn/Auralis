usage: |
  Auralis 自托管个人音乐服务器：
  - 默认使用用户网盘 `Music` 目录（兼容单实例 `/lzcapp/run/mnt/home/<user>/Music` 与多实例 `/lzcapp/run/mnt/home/Music`；也可在打包 profile 中通过 `music_bind` 显式指定）。
  - 默认开启登录鉴权；若未预先写入 /lzcapp/var/data/credentials/admin-password，首次启动会自动生成高强度随机管理员密码。
  - 如需第三方 OpenSubsonic 客户端或桌面端外网直连，建议配合独立反向代理域名（如 FRP + OpenResty）并将该域名加入 ALLOWED_ORIGINS 与 PUBLIC_URL。

application:
  subdomain: __SUBDOMAIN__
  background_task: true
  routes:
    - /=http://auralis.__PACKAGE_ID__.lzcapp:8080

services:
  auralis:
    image: __IMAGE__
    binds:
      - /lzcapp/var/data:/data
      - __MUSIC_BIND__
    environment:
      - PORT=8080
      - MUSIC_DIRS=/music
      - AUTO_DETECT_LAZYCAT_MUSIC=true
      - DATA_DIR=/data
      - WEB_DIR=/app/web
      - STORE_DRIVER=sqlite
      - ADMIN_USER=__ADMIN_USER__
      - ADMIN_PASSWORD_FILE=/data/credentials/admin-password
      - GENERATE_ADMIN_PASSWORD=true
      - PUBLIC_URL=__PUBLIC_URL__
      - ALLOWED_ORIGINS=__ALLOWED_ORIGINS__
      - API_AUTH_ENABLED=true
      - SESSION_TTL_HOURS=720
      - SCAN_ON_START=true
      - LYRICS_SCRAPER_ENABLED=__LYRICS_SCRAPER_ENABLED__
      - LYRICS_SCRAPER_URL=https://lrclib.net
      - PUID=__PUID__
      - PGID=__PGID__
      - TZ=Asia/Shanghai
    healthcheck:
      test: ["CMD", "wget", "-q", "-O", "-", "http://127.0.0.1:8080/api/health"]
      interval: 30s
      timeout: 5s
      retries: 3
      start_period: 15s
