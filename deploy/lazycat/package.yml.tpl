package: __PACKAGE_ID__
version: __VERSION__
name: Auralis
description: 自托管个人音乐服务器：纯 Go 单容器、本地曲库与 WebDAV 统一扫库、LX 在线音源、OpenSubsonic 兼容、PWA 离线播放与多端接管。
author: fanhuadesenlinnn
license: MIT
min_os_version: 1.5.0
locales:
  zh-CN:
    name: Auralis
    description: 自托管个人音乐服务器，支持本地曲库、WebDAV、在线歌词、LX 音源、PWA 离线播放与 OpenSubsonic。
    usage: 默认启用登录鉴权并自动使用用户网盘 Music 目录作为默认曲库；管理员初始密码首次启动时自动生成并保存在应用数据 data/credentials/admin-password 中。
permissions:
  required:
    - net.internet
