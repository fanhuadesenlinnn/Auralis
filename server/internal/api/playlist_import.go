package api

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type parsedPlaylist struct {
	Name        string
	Description string
	Platform    string
	Tracks      []importedTrackEntry
}

var (
	reNetEaseID   = regexp.MustCompile(`(?:music\.163\.com/(?:#/|m/)?playlist(?:\?id=|/)|^netease:)(\d+)`)
	reQQID        = regexp.MustCompile(`(?:y\.qq\.com/n/ryqq/playlist/|disstid=|taoge\.html\?[^#]*\bid=|^qq:)(\d+)`)
	reSpotifyID   = regexp.MustCompile(`(?:open\.spotify\.com/(?:embed/)?playlist/|^spotify:playlist:)([A-Za-z0-9]+)`)
	reAppleURL    = regexp.MustCompile(`^https?://music\.apple\.com/`)
	reLineNumber  = regexp.MustCompile(`^\s*\d+\s*[\.、\)\]]\s*`)
	reScriptJSON  = regexp.MustCompile(`(?is)<script[^>]*id="__NEXT_DATA__"[^>]*>(.*?)</script>`)
	reAppleData   = regexp.MustCompile(`(?is)<script[^>]*id="serialized-server-data"[^>]*>(.*?)</script>`)
	reJSONLD      = regexp.MustCompile(`(?is)<script[^>]*type="application/ld\+json"[^>]*>(.*?)</script>`)
	reHTMLTitle   = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)
)

func externalHTTPClient() *http.Client {
	return &http.Client{Timeout: 15 * time.Second}
}

// fetchExternalPlaylist fetches track entries from a public playlist URL or platform ID
// for NetEase Cloud Music, QQ Music, Spotify, or Apple Music.
// overseasClient (if non-nil) is used only for Spotify and Apple Music requests.
func fetchExternalPlaylist(ctx context.Context, rawURL string, overseasClient *http.Client) (parsedPlaylist, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return parsedPlaylist{}, errors.New("playlist URL is empty")
	}
	if overseasClient == nil {
		overseasClient = externalHTTPClient()
	}

	// Follow short-link redirects (163cn.tv, c6.y.qq.com, etc.) first.
	resolvedURL := rawURL
	if strings.HasPrefix(rawURL, "http://") || strings.HasPrefix(rawURL, "https://") {
		if u, err := url.Parse(rawURL); err == nil {
			host := strings.ToLower(u.Hostname())
			if strings.Contains(host, "163cn.tv") || strings.Contains(host, "c6.y.qq.com") || strings.Contains(host, "t.cn") {
				if finalURL, err := resolveRedirectURL(ctx, rawURL, externalHTTPClient()); err == nil && finalURL != "" {
					resolvedURL = finalURL
				}
			} else if strings.Contains(host, "spotify.link") {
				if finalURL, err := resolveRedirectURL(ctx, rawURL, overseasClient); err == nil && finalURL != "" {
					resolvedURL = finalURL
				}
			}
		}
	}

	if m := reNetEaseID.FindStringSubmatch(resolvedURL); len(m) == 2 {
		return fetchNetEasePlaylist(ctx, m[1])
	}
	if m := reQQID.FindStringSubmatch(resolvedURL); len(m) == 2 {
		return fetchQQPlaylist(ctx, m[1])
	}
	if m := reSpotifyID.FindStringSubmatch(resolvedURL); len(m) == 2 {
		return fetchSpotifyPlaylist(ctx, m[1], overseasClient)
	}
	if reAppleURL.MatchString(resolvedURL) {
		return fetchAppleMusicPlaylist(ctx, resolvedURL, overseasClient)
	}
	return parsedPlaylist{}, errors.New("暂不支持该链接，请提供网易云音乐、QQ音乐、Spotify 或 Apple Music 公开歌单链接，或直接粘贴文本/上传 CSV")
}

func resolveRedirectURL(ctx context.Context, target string, baseClient *http.Client) (string, error) {
	var tr http.RoundTripper
	if baseClient != nil {
		tr = baseClient.Transport
	}
	client := &http.Client{
		Timeout:   8 * time.Second,
		Transport: tr,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 6 {
				return http.ErrUseLastResponse
			}
			return nil
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/125.0.0.0 Safari/537.36")
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.Request != nil && resp.Request.URL != nil {
		return resp.Request.URL.String(), nil
	}
	return target, nil
}

func fetchNetEasePlaylist(ctx context.Context, playlistID string) (parsedPlaylist, error) {
	client := externalHTTPClient()
	apiURL := fmt.Sprintf("https://music.163.com/api/v6/playlist/detail?id=%s&n=1000&s=0", url.QueryEscape(playlistID))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return parsedPlaylist{}, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/125.0.0.0 Safari/537.36")
	req.Header.Set("Referer", "https://music.163.com/")
	resp, err := client.Do(req)
	if err != nil {
		return parsedPlaylist{}, fmt.Errorf("网易云接口请求失败: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return parsedPlaylist{}, err
	}

	var parsed struct {
		Code     int `json:"code"`
		Playlist struct {
			Name        string `json:"name"`
			Description string `json:"description"`
			Tracks      []struct {
				ID   int64  `json:"id"`
				Name string `json:"name"`
				DT   int    `json:"dt"`
				Ar   []struct {
					Name string `json:"name"`
				} `json:"ar"`
				Al struct {
					Name string `json:"name"`
				} `json:"al"`
			} `json:"tracks"`
			TrackIDs []struct {
				ID int64 `json:"id"`
			} `json:"trackIds"`
		} `json:"playlist"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return parsedPlaylist{}, fmt.Errorf("网易云返回解析失败: %w", err)
	}
	if parsed.Code != 200 || parsed.Playlist.Name == "" {
		return parsedPlaylist{}, errors.New("网易云歌单获取失败（可能是私密歌单或 ID 无效）")
	}

	byID := make(map[int64]importedTrackEntry, len(parsed.Playlist.Tracks))
	for _, t := range parsed.Playlist.Tracks {
		artists := make([]string, 0, len(t.Ar))
		for _, a := range t.Ar {
			if strings.TrimSpace(a.Name) != "" {
				artists = append(artists, strings.TrimSpace(a.Name))
			}
		}
		byID[t.ID] = importedTrackEntry{
			Title:    strings.TrimSpace(t.Name),
			Artist:   strings.Join(artists, " / "),
			Album:    strings.TrimSpace(t.Al.Name),
			Duration: t.DT / 1000,
		}
	}

	// NetEase v6 detail sometimes caps inline tracks; fetch remaining trackIds in batches of 200.
	var missingIDs []int64
	for _, tid := range parsed.Playlist.TrackIDs {
		if _, ok := byID[tid.ID]; !ok {
			missingIDs = append(missingIDs, tid.ID)
		}
	}
	for start := 0; start < len(missingIDs) && start < 5000; start += 200 {
		end := start + 200
		if end > len(missingIDs) {
			end = len(missingIDs)
		}
		batch := missingIDs[start:end]
		cItems := make([]string, 0, len(batch))
		for _, id := range batch {
			cItems = append(cItems, fmt.Sprintf(`{"id":%d}`, id))
		}
		detailURL := "https://music.163.com/api/v3/song/detail?c=" + url.QueryEscape("["+strings.Join(cItems, ",")+"]")
		dreq, err := http.NewRequestWithContext(ctx, http.MethodGet, detailURL, nil)
		if err != nil {
			break
		}
		dreq.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7)")
		dreq.Header.Set("Referer", "https://music.163.com/")
		dresp, err := client.Do(dreq)
		if err != nil {
			break
		}
		dbody, _ := io.ReadAll(io.LimitReader(dresp.Body, 4<<20))
		_ = dresp.Body.Close()
		var dp struct {
			Songs []struct {
				ID   int64  `json:"id"`
				Name string `json:"name"`
				DT   int    `json:"dt"`
				Ar   []struct {
					Name string `json:"name"`
				} `json:"ar"`
				Al struct {
					Name string `json:"name"`
				} `json:"al"`
			} `json:"songs"`
		}
		if json.Unmarshal(dbody, &dp) == nil {
			for _, t := range dp.Songs {
				artists := make([]string, 0, len(t.Ar))
				for _, a := range t.Ar {
					if strings.TrimSpace(a.Name) != "" {
						artists = append(artists, strings.TrimSpace(a.Name))
					}
				}
				byID[t.ID] = importedTrackEntry{
					Title:    strings.TrimSpace(t.Name),
					Artist:   strings.Join(artists, " / "),
					Album:    strings.TrimSpace(t.Al.Name),
					Duration: t.DT / 1000,
				}
			}
		}
	}

	var entries []importedTrackEntry
	if len(parsed.Playlist.TrackIDs) > 0 {
		for _, tid := range parsed.Playlist.TrackIDs {
			if e, ok := byID[tid.ID]; ok && e.Title != "" {
				entries = append(entries, e)
			}
		}
	} else {
		for _, t := range parsed.Playlist.Tracks {
			if e, ok := byID[t.ID]; ok && e.Title != "" {
				entries = append(entries, e)
			}
		}
	}
	return parsedPlaylist{
		Name:        strings.TrimSpace(parsed.Playlist.Name),
		Description: strings.TrimSpace(parsed.Playlist.Description),
		Platform:    "netease",
		Tracks:      entries,
	}, nil
}

func fetchQQPlaylist(ctx context.Context, disstid string) (parsedPlaylist, error) {
	client := externalHTTPClient()
	apiURL := fmt.Sprintf("https://c.y.qq.com/qzone/fcg-bin/fcg_ucc_getcdinfo_byids_cp.fcg?type=1&json=1&utf8=1&onlysong=0&new_format=1&disstid=%s&format=json&inCharset=utf8&outCharset=utf-8", url.QueryEscape(disstid))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return parsedPlaylist{}, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/125.0.0.0 Safari/537.36")
	req.Header.Set("Referer", "https://y.qq.com/")
	resp, err := client.Do(req)
	if err != nil {
		return parsedPlaylist{}, fmt.Errorf("QQ音乐接口请求失败: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return parsedPlaylist{}, err
	}

	var parsed struct {
		Code   int `json:"code"`
		CDList []struct {
			DissName string `json:"dissname"`
			Desc     string `json:"desc"`
			SongList []struct {
				Name     string `json:"name"`
				SongName string `json:"songname"`
				Interval int    `json:"interval"`
				Album    struct {
					Name string `json:"name"`
				} `json:"album"`
				AlbumName string `json:"albumname"`
				Singer    []struct {
					Name string `json:"name"`
				} `json:"singer"`
			} `json:"songlist"`
		} `json:"cdlist"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return parsedPlaylist{}, fmt.Errorf("QQ音乐返回解析失败: %w", err)
	}
	if len(parsed.CDList) == 0 {
		return parsedPlaylist{}, errors.New("QQ音乐歌单获取失败（可能是私密歌单或 ID 无效）")
	}
	cd := parsed.CDList[0]
	entries := make([]importedTrackEntry, 0, len(cd.SongList))
	for _, s := range cd.SongList {
		title := strings.TrimSpace(s.Name)
		if title == "" {
			title = strings.TrimSpace(s.SongName)
		}
		if title == "" {
			continue
		}
		artists := make([]string, 0, len(s.Singer))
		for _, sg := range s.Singer {
			if strings.TrimSpace(sg.Name) != "" {
				artists = append(artists, strings.TrimSpace(sg.Name))
			}
		}
		album := strings.TrimSpace(s.Album.Name)
		if album == "" {
			album = strings.TrimSpace(s.AlbumName)
		}
		entries = append(entries, importedTrackEntry{
			Title:    html.UnescapeString(title),
			Artist:   html.UnescapeString(strings.Join(artists, " / ")),
			Album:    html.UnescapeString(album),
			Duration: s.Interval,
		})
	}
	return parsedPlaylist{
		Name:        html.UnescapeString(strings.TrimSpace(cd.DissName)),
		Description: html.UnescapeString(strings.TrimSpace(cd.Desc)),
		Platform:    "qq",
		Tracks:      entries,
	}, nil
}

func fetchSpotifyPlaylist(ctx context.Context, playlistID string, client *http.Client) (parsedPlaylist, error) {
	if client == nil {
		client = externalHTTPClient()
	}
	embedURL := fmt.Sprintf("https://open.spotify.com/embed/playlist/%s", url.PathEscape(playlistID))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, embedURL, nil)
	if err != nil {
		return parsedPlaylist{}, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/125.0.0.0 Safari/537.36")
	resp, err := client.Do(req)
	if err != nil {
		return parsedPlaylist{}, fmt.Errorf("Spotify 歌单请求失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return parsedPlaylist{}, fmt.Errorf("Spotify 返回 HTTP %d（请确认歌单为公开状态，或改用 Exportify 导出 CSV 上传）", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return parsedPlaylist{}, err
	}
	return parseSpotifyEmbedHTML(string(body))
}

func parseSpotifyEmbedHTML(page string) (parsedPlaylist, error) {
	m := reScriptJSON.FindStringSubmatch(page)
	if len(m) < 2 {
		return parsedPlaylist{}, errors.New("未能从 Spotify 页面解析出歌单数据（可改用 Exportify 导出 CSV 上传）")
	}
	var root struct {
		Props struct {
			PageProps struct {
				State struct {
					Data struct {
						Entity struct {
							Name      string `json:"name"`
							Title     string `json:"title"`
							Subtitle  string `json:"subtitle"`
							TrackList []struct {
								Title    string `json:"title"`
								Subtitle string `json:"subtitle"`
								Duration int    `json:"duration"`
							} `json:"trackList"`
						} `json:"entity"`
					} `json:"data"`
				} `json:"state"`
			} `json:"pageProps"`
		} `json:"props"`
	}
	if err := json.Unmarshal([]byte(m[1]), &root); err != nil {
		return parsedPlaylist{}, fmt.Errorf("Spotify 歌单 JSON 解析失败: %w", err)
	}
	ent := root.Props.PageProps.State.Data.Entity
	name := strings.TrimSpace(ent.Name)
	if name == "" {
		name = strings.TrimSpace(ent.Title)
	}
	entries := make([]importedTrackEntry, 0, len(ent.TrackList))
	for _, t := range ent.TrackList {
		title := strings.TrimSpace(t.Title)
		if title == "" {
			continue
		}
		artist := strings.ReplaceAll(strings.TrimSpace(t.Subtitle), "\u00a0", " ")
		entries = append(entries, importedTrackEntry{
			Title:    title,
			Artist:   artist,
			Duration: t.Duration / 1000,
		})
	}
	if len(entries) == 0 {
		return parsedPlaylist{}, errors.New("Spotify 歌单中未找到曲目（可能为私密歌单）")
	}
	return parsedPlaylist{
		Name:        name,
		Description: strings.TrimSpace(ent.Subtitle),
		Platform:    "spotify",
		Tracks:      entries,
	}, nil
}

func fetchAppleMusicPlaylist(ctx context.Context, pageURL string, client *http.Client) (parsedPlaylist, error) {
	if client == nil {
		client = externalHTTPClient()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, pageURL, nil)
	if err != nil {
		return parsedPlaylist{}, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/125.0.0.0 Safari/537.36")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8")
	resp, err := client.Do(req)
	if err != nil {
		return parsedPlaylist{}, fmt.Errorf("Apple Music 请求失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return parsedPlaylist{}, fmt.Errorf("Apple Music 返回 HTTP %d（请确认歌单为公开分享链接，或导出 TXT/CSV 上传）", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 6<<20))
	if err != nil {
		return parsedPlaylist{}, err
	}
	return parseAppleMusicHTML(string(body))
}

func parseAppleMusicHTML(page string) (parsedPlaylist, error) {
	out := parsedPlaylist{Platform: "apple"}
	if tm := reHTMLTitle.FindStringSubmatch(page); len(tm) == 2 {
		t := html.UnescapeString(strings.TrimSpace(tm[1]))
		if idx := strings.Index(t, " - "); idx > 0 {
			t = t[:idx]
		}
		out.Name = strings.TrimSpace(t)
	}

	// Strategy 1: serialized-server-data JSON embedded in Apple Music Web pages
	if m := reAppleData.FindStringSubmatch(page); len(m) == 2 {
		var raw any
		if json.Unmarshal([]byte(m[1]), &raw) == nil {
			seen := make(map[string]bool)
			walkAppleTracks(raw, &out.Tracks, seen)
		}
	}

	// Strategy 2: fallback to JSON-LD MusicPlaylist schema
	if len(out.Tracks) == 0 {
		for _, m := range reJSONLD.FindAllStringSubmatch(page, -1) {
			if len(m) < 2 {
				continue
			}
			var ld struct {
				Name  string `json:"name"`
				Track []struct {
					Name     string `json:"name"`
					ByArtist []struct {
						Name string `json:"name"`
					} `json:"byArtist"`
					InAlbum struct {
						Name string `json:"name"`
					} `json:"inAlbum"`
				} `json:"track"`
			}
			if json.Unmarshal([]byte(m[1]), &ld) == nil && len(ld.Track) > 0 {
				if strings.TrimSpace(ld.Name) != "" {
					out.Name = strings.TrimSpace(ld.Name)
				}
				for _, tr := range ld.Track {
					if strings.TrimSpace(tr.Name) == "" {
						continue
					}
					artists := make([]string, 0, len(tr.ByArtist))
					for _, a := range tr.ByArtist {
						if strings.TrimSpace(a.Name) != "" {
							artists = append(artists, strings.TrimSpace(a.Name))
						}
					}
					out.Tracks = append(out.Tracks, importedTrackEntry{
						Title:  strings.TrimSpace(tr.Name),
						Artist: strings.Join(artists, " / "),
						Album:  strings.TrimSpace(tr.InAlbum.Name),
					})
				}
			}
		}
	}
	if len(out.Tracks) == 0 {
		return parsedPlaylist{}, errors.New("未能从 Apple Music 页面解析出曲目（可在 Apple Music 导出播放列表文本/CSV 后上传）")
	}
	return out, nil
}

func walkAppleTracks(node any, out *[]importedTrackEntry, seen map[string]bool) {
	switch v := node.(type) {
	case map[string]any:
		// Apple Music trackLockup / song item shape: { title, artistName, tertiaryLinks/album, duration }
		title, _ := v["title"].(string)
		artist, _ := v["artistName"].(string)
		if title != "" && artist != "" {
			if _, hasDur := v["duration"]; hasDur || v["contentDescriptor"] != nil {
				key := strings.ToLower(strings.TrimSpace(title) + "|" + strings.TrimSpace(artist))
				if !seen[key] {
					seen[key] = true
					dur := 0
					if df, ok := v["duration"].(float64); ok {
						if df > 10000 {
							dur = int(df / 1000)
						} else {
							dur = int(df)
						}
					}
					album := ""
					if links, ok := v["tertiaryLinks"].([]any); ok && len(links) > 0 {
						if lm, ok := links[0].(map[string]any); ok {
							album, _ = lm["title"].(string)
						}
					}
					*out = append(*out, importedTrackEntry{
						Title:    strings.TrimSpace(title),
						Artist:   strings.TrimSpace(artist),
						Album:    strings.TrimSpace(album),
						Duration: dur,
					})
				}
			}
		}
		for _, child := range v {
			walkAppleTracks(child, out, seen)
		}
	case []any:
		for _, item := range v {
			walkAppleTracks(item, out, seen)
		}
	}
}

// parseCSVPlaylistEntries parses standard CSV/TSV exports from Spotify (Exportify),
// Apple Music / iTunes ("导出播放列表" tab-separated), TuneMyMusic, or Soundiiz.
func parseCSVPlaylistEntries(content string) []importedTrackEntry {
	content = strings.TrimPrefix(content, "\ufeff")
	if strings.TrimSpace(content) == "" {
		return nil
	}
	firstLine := content
	if idx := strings.IndexByte(content, '\n'); idx >= 0 {
		firstLine = content[:idx]
	}
	r := csv.NewReader(strings.NewReader(content))
	r.FieldsPerRecord = -1
	r.LazyQuotes = true
	if strings.Count(firstLine, "\t") > strings.Count(firstLine, ",") {
		r.Comma = '\t'
	}
	records, err := r.ReadAll()
	if err != nil || len(records) < 2 {
		return nil
	}

	titleIdx, artistIdx, albumIdx, durIdx := -1, -1, -1, -1
	durIsMs := false
	for i, rawCol := range records[0] {
		col := strings.ToLower(strings.TrimSpace(rawCol))
		switch {
		case titleIdx < 0 && (col == "track name" || col == "title" || col == "name" || col == "song" || col == "song name" || col == "名称" || col == "歌曲" || col == "歌名" || col == "曲名"):
			titleIdx = i
		case artistIdx < 0 && (col == "artist name(s)" || col == "artist name" || col == "artist" || col == "artists" || col == "歌手" || col == "艺人" || col == "艺术家"):
			artistIdx = i
		case albumIdx < 0 && (col == "album name" || col == "album" || col == "专辑" || col == "专辑名称"):
			albumIdx = i
		case durIdx < 0 && (col == "duration (ms)" || col == "duration_ms" || col == "track duration (ms)" || col == "duration" || col == "time" || col == "时长"):
			durIdx = i
			durIsMs = strings.Contains(col, "ms")
		}
	}
	if titleIdx < 0 {
		return nil
	}

	out := make([]importedTrackEntry, 0, len(records)-1)
	for _, row := range records[1:] {
		if titleIdx >= len(row) {
			continue
		}
		title := strings.TrimSpace(row[titleIdx])
		if title == "" {
			continue
		}
		artist := ""
		if artistIdx >= 0 && artistIdx < len(row) {
			artist = strings.TrimSpace(strings.ReplaceAll(row[artistIdx], ";", " / "))
		}
		album := ""
		if albumIdx >= 0 && albumIdx < len(row) {
			album = strings.TrimSpace(row[albumIdx])
		}
		dur := 0
		if durIdx >= 0 && durIdx < len(row) {
			rawDur := strings.TrimSpace(row[durIdx])
			if n, err := strconv.Atoi(rawDur); err == nil && n > 0 {
				if durIsMs || n > 10000 {
					dur = n / 1000
				} else {
					dur = n
				}
			}
		}
		out = append(out, importedTrackEntry{
			Title:    title,
			Artist:   artist,
			Album:    album,
			Duration: dur,
		})
	}
	return out
}

// parsePlainTextPlaylistEntries parses line-by-line text lists like "晴天 - 周杰伦"
// or "周杰伦 - 晴天" (when artistFirst is true).
func parsePlainTextPlaylistEntries(content string, artistFirst bool) []importedTrackEntry {
	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	out := make([]importedTrackEntry, 0, len(lines))
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = reLineNumber.ReplaceAllString(line, "")
		var title, artist string
		for _, sep := range []string{" - ", " — ", " – ", " / ", "\t", "-"} {
			if idx := strings.Index(line, sep); idx > 0 {
				left := strings.TrimSpace(line[:idx])
				right := strings.TrimSpace(line[idx+len(sep):])
				if left != "" && right != "" {
					if artistFirst {
						artist, title = left, right
					} else {
						title, artist = left, right
					}
					break
				}
			}
		}
		if title == "" {
			title = line
		}
		out = append(out, importedTrackEntry{
			Title:  title,
			Artist: artist,
		})
	}
	return out
}
