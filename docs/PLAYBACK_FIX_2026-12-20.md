# 播放兼容性修复：ID3v2 前缀的 MP4/AAC 被误当 MP3

## 现象
- 「Rocksteady — The Bloody Beetroots」「Silver Surfer, Ghost Rider Go — Trentemøller」在 Web 端点击播放时提示：
  `播放受阻: Failed to load because no supported source was found.`
- `<audio>` 错误码 4：`PipelineStatus::DEMUXER_ERROR_COULD_NOT_OPEN: FFmpegDemuxer: open context failed`
- 列表时长为空（显示“—”）。

## 根因
不是服务器/网络问题：`GET /api/stream/{id}` 原本已返回 `206 Partial Content` 与完整字节。
问题是**音源文件后缀与真实容器不一致**：
- 文件名为 `.mp3`，开头有 ID3v2.3 标签（APIC/TIT2/TPE1/TALB 等）；
- 去掉 `10 + ID3 size` 字节后，实际从 `ftypmp42` 开始，是 ISO BMFF MP4（AAC 44.1kHz stereo），不是 MPEG Audio；
- scanner 仅按扩展名给出 `suffix=mp3` / `Content-Type: audio/mpeg`；且 ID3 里没有 TLEN，duration = 0；
- Chromium 的 MP3 demuxer 看到的是 MP4 ftyp header → 打不开。`ffprobe` 对原文件亦报 `moov atom not found`（需先剥离 ID3 后按 m4a 才能解析，duration 222.354s / 260.644s）。

全库筛查同类的“ID3 + ftyp”伪装 `.mp3` 共 7 首：Pulsar、Rocksteady、Silver Surfer Ghost Rider Go、Vodka Aspirin、晴空月儿明、看我跃马扬鞭、说书人。

## 修复
1. `server/internal/scanner/tags.go`：新增 `ID3MP4Offset(path) (int64, bool)` 检测 ID3v2 + ftyp；`ReadAudioMetadata` 对 .mp3 遇此情况用 `readMP4MetaAt` 从 offset 合并 duration/bitrate；抽取 `readMP4MetaAt`。
2. `server/internal/scanner/scanner.go`：扫描时对检测到的文件把 ext 从 `.mp3` 更正为 `.m4a` 并设 `Content-Type: audio/mp4`（Suffix 变 m4a，duration=222/260，bitRate=193）。
3. `server/internal/api/handlers.go`：本地 stream 直出使用 `io.NewSectionReader(f, off, size-off)` 并设 `Content-Type: audio/mp4`；`format/maxBitRate` 转码分支用 `transcode.StreamReader` 喂剥离前缀后的 SectionReader。
4. `server/internal/scanner/tags_test.go`：`TestID3MP4OffsetDetectsID3PrefixedMP4` 回归测试。

## 验证
- `go test ./...` 全部通过；`go vet ./...` 通过。
- 修复后 `/api/tracks?q=Rocksteady`：suffix=m4a, contentType=audio/mp4, duration=222, bitRate=193。
- Range `0-1023` → 206；Content-Range `bytes 0-1023/5374941`（已剔除 67116 字节的 ID3 前缀）；响应头 `audio/mp4`，首字节 `00000020 66747970... ftypmp42`。
- Chrome 实测两首：`<audio>.error=null`, readyState=4, currentTime 1.95s, duration 222.354286 / 260.643991，无 toast。
- 转码实测 `?format=mp3&maxBitRate=128` → HTTP 200, audio/mpeg, 3557474 bytes, MPEG ADTS 128kbps。
