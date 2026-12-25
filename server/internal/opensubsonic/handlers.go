package opensubsonic

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"math/rand"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"openmusic/server/internal/api"
	"openmusic/server/internal/auth"
	"openmusic/server/internal/config"
	"openmusic/server/internal/model"
	"openmusic/server/internal/scanner"
	"openmusic/server/internal/store"
)

const (
	subsonicVersion = "1.16.1"
	subsonicNS      = "http://subsonic.org/restapi"
	serverType      = "auralis"
)

// Handler serves OpenSubsonic API endpoints under /rest/.
type Handler struct {
	Cfg   config.Config
	Store store.Store
	API   *api.Server
}

// NewHandler creates an OpenSubsonic handler sharing Store and streaming helpers.
func NewHandler(cfg config.Config, st store.Store, apiSrv *api.Server) *Handler {
	return &Handler{
		Cfg:   cfg,
		Store: st,
		API:   apiSrv,
	}
}

// RegisterRoutes mounts /rest/ on mux.
func (h *Handler) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/rest/", h.dispatch)
}

func (h *Handler) dispatch(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	endpoint := strings.TrimPrefix(r.URL.Path, "/rest/")
	endpoint = strings.TrimSuffix(endpoint, ".view")
	format := strings.ToLower(r.FormValue("f"))
	if format != "json" {
		format = "xml"
	}

	user, ok := auth.AuthenticateSubsonic(r, h.API.LookupUser)
	if !ok {
		h.writeError(w, format, 40, "Wrong username or password.")
		return
	}

	switch endpoint {
	case "ping":
		h.writeOK(w, format, "ping", nil)
	case "getLicense":
		h.handleGetLicense(w, format)
	case "getMusicFolders":
		h.handleGetMusicFolders(w, format)
	case "getUser":
		h.handleGetUser(w, r, user, format)
	case "getGenres":
		h.handleGetGenres(w, format)
	case "getSongsByGenre":
		h.handleGetSongsByGenre(w, r, format)
	case "getRandomSongs":
		h.handleGetRandomSongs(w, r, format)
	case "getArtists":
		h.handleGetArtists(w, format)
	case "getArtist":
		h.handleGetArtist(w, r, format)
	case "getArtistInfo2":
		h.handleGetArtistInfo2(w, r, format)
	case "getAlbumList":
		h.handleGetAlbumList(w, r, format, false)
	case "getAlbumList2":
		h.handleGetAlbumList(w, r, format, true)
	case "getAlbum":
		h.handleGetAlbum(w, r, format)
	case "getAlbumInfo2":
		h.handleGetAlbumInfo2(w, r, format)
	case "getSong":
		h.handleGetSong(w, r, format)
	case "getSimilarSongs2":
		h.handleGetSimilarSongs2(w, r, user.Username, format)
	case "getTopSongs":
		h.handleGetTopSongs(w, r, format)
	case "stream":
		id := r.FormValue("id")
		if id == "" {
			h.writeError(w, format, 10, "Required parameter is missing: id")
			return
		}
		// StreamTrack automatically honors format, maxBitRate, and timeOffset query/form params
		h.API.StreamTrack(w, r, id)
	case "download":
		id := r.FormValue("id")
		if id == "" {
			h.writeError(w, format, 10, "Required parameter is missing: id")
			return
		}
		q := r.URL.Query()
		q.Set("download", "1")
		r.URL.RawQuery = q.Encode()
		// dispatch() already called ParseForm, so r.Form is a cached snapshot and
		// will not see the RawQuery change; set it explicitly for StreamTrack.
		r.Form.Set("download", "1")
		h.API.StreamTrack(w, r, id)
	case "getCoverArt":
		id := r.FormValue("id")
		h.API.ServeCover(w, r, id)
	case "search3":
		h.handleSearch3(w, r, format)
	case "star":
		h.handleStar(w, r, user.Username, format, true)
	case "unstar":
		h.handleStar(w, r, user.Username, format, false)
	case "getStarred":
		h.handleGetStarred(w, user.Username, format, false)
	case "getStarred2":
		h.handleGetStarred(w, user.Username, format, true)
	case "getPlaylists":
		h.handleGetPlaylists(w, r, user, format)
	case "getPlaylist":
		h.handleGetPlaylist(w, r, user, format)
	case "createPlaylist":
		h.handleCreatePlaylist(w, r, user, format)
	case "updatePlaylist":
		h.handleUpdatePlaylist(w, r, format)
	case "deletePlaylist":
		h.handleDeletePlaylist(w, r, format)
	case "getPlayQueue":
		h.handleGetPlayQueue(w, user.Username, format)
	case "savePlayQueue":
		h.handleSavePlayQueue(w, r, user.Username, format)
	case "getScanStatus":
		h.handleGetScanStatus(w, format)
	case "startScan":
		h.handleStartScan(w, user, format)
	case "getLyrics":
		h.handleGetLyrics(w, r, format)
	case "getLyricsBySongId":
		h.handleGetLyricsBySongID(w, r, format)
	case "scrobble":
		h.handleScrobble(w, r, user.Username, format)
	case "getOpenSubsonicExtensions":
		h.handleExtensions(w, format)
	default:
		h.writeError(w, format, 0, "Unsupported OpenSubsonic endpoint: "+endpoint)
	}
}

func (h *Handler) handleGetLicense(w http.ResponseWriter, format string) {
	payload := map[string]any{
		"license": map[string]any{"valid": true},
	}
	if format == "json" {
		h.writeJSON(w, payload)
		return
	}
	type xmlLicense struct {
		Valid bool `xml:"valid,attr"`
	}
	h.writeXML(w, struct {
		XMLName       xml.Name   `xml:"subsonic-response"`
		Xmlns         string     `xml:"xmlns,attr"`
		Status        string     `xml:"status,attr"`
		Version       string     `xml:"version,attr"`
		Type          string     `xml:"type,attr"`
		ServerVersion string     `xml:"serverVersion,attr"`
		OpenSubsonic  bool       `xml:"openSubsonic,attr"`
		License       xmlLicense `xml:"license"`
	}{
		Xmlns:         subsonicNS,
		Status:        "ok",
		Version:       subsonicVersion,
		Type:          serverType,
		ServerVersion: h.Cfg.Version,
		OpenSubsonic:  true,
		License:       xmlLicense{Valid: true},
	})
}

func (h *Handler) handleGetMusicFolders(w http.ResponseWriter, format string) {
	sources := h.Store.ListSources()
	type folderJSON struct {
		ID   int    `json:"id"`
		Name string `json:"name"`
	}
	type folderXML struct {
		ID   int    `xml:"id,attr"`
		Name string `xml:"name,attr"`
	}
	jFolders := make([]folderJSON, 0, len(sources))
	xFolders := make([]folderXML, 0, len(sources))
	for i, src := range sources {
		jFolders = append(jFolders, folderJSON{ID: i + 1, Name: src.Name})
		xFolders = append(xFolders, folderXML{ID: i + 1, Name: src.Name})
	}
	if format == "json" {
		h.writeJSON(w, map[string]any{
			"musicFolders": map[string]any{"musicFolder": jFolders},
		})
		return
	}
	type musicFoldersXML struct {
		MusicFolder []folderXML `xml:"musicFolder"`
	}
	h.writeXML(w, struct {
		XMLName       xml.Name        `xml:"subsonic-response"`
		Xmlns         string          `xml:"xmlns,attr"`
		Status        string          `xml:"status,attr"`
		Version       string          `xml:"version,attr"`
		Type          string          `xml:"type,attr"`
		ServerVersion string          `xml:"serverVersion,attr"`
		OpenSubsonic  bool            `xml:"openSubsonic,attr"`
		MusicFolders  musicFoldersXML `xml:"musicFolders"`
	}{
		Xmlns:         subsonicNS,
		Status:        "ok",
		Version:       subsonicVersion,
		Type:          serverType,
		ServerVersion: h.Cfg.Version,
		OpenSubsonic:  true,
		MusicFolders:  musicFoldersXML{MusicFolder: xFolders},
	})
}

func (h *Handler) handleGetArtists(w http.ResponseWriter, format string) {
	artists := h.Store.ListArtists("")
	grouped := make(map[string][]model.Artist)
	for _, ar := range artists {
		bucket := indexBucket(ar.Name)
		grouped[bucket] = append(grouped[bucket], ar)
	}
	keys := make([]string, 0, len(grouped))
	for k := range grouped {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	if format == "json" {
		indexes := make([]map[string]any, 0, len(keys))
		for _, k := range keys {
			list := make([]map[string]any, 0, len(grouped[k]))
			for _, ar := range grouped[k] {
				list = append(list, artistToMap(ar))
			}
			indexes = append(indexes, map[string]any{
				"name":   k,
				"artist": list,
			})
		}
		h.writeJSON(w, map[string]any{
			"artists": map[string]any{
				"ignoredArticles": "The El La Los Las Le Les",
				"index":           indexes,
			},
		})
		return
	}

	type artistXML struct {
		ID         string `xml:"id,attr"`
		Name       string `xml:"name,attr"`
		CoverArt   string `xml:"coverArt,attr,omitempty"`
		AlbumCount int    `xml:"albumCount,attr"`
	}
	type indexXML struct {
		Name   string      `xml:"name,attr"`
		Artist []artistXML `xml:"artist"`
	}
	type artistsXML struct {
		IgnoredArticles string     `xml:"ignoredArticles,attr"`
		Index           []indexXML `xml:"index"`
	}
	idxs := make([]indexXML, 0, len(keys))
	for _, k := range keys {
		list := make([]artistXML, 0, len(grouped[k]))
		for _, ar := range grouped[k] {
			list = append(list, artistXML{
				ID:         ar.ID,
				Name:       ar.Name,
				CoverArt:   ar.CoverID,
				AlbumCount: ar.AlbumCount,
			})
		}
		idxs = append(idxs, indexXML{Name: k, Artist: list})
	}
	h.writeXML(w, struct {
		XMLName       xml.Name   `xml:"subsonic-response"`
		Xmlns         string     `xml:"xmlns,attr"`
		Status        string     `xml:"status,attr"`
		Version       string     `xml:"version,attr"`
		Type          string     `xml:"type,attr"`
		ServerVersion string     `xml:"serverVersion,attr"`
		OpenSubsonic  bool       `xml:"openSubsonic,attr"`
		Artists       artistsXML `xml:"artists"`
	}{
		Xmlns:         subsonicNS,
		Status:        "ok",
		Version:       subsonicVersion,
		Type:          serverType,
		ServerVersion: h.Cfg.Version,
		OpenSubsonic:  true,
		Artists: artistsXML{
			IgnoredArticles: "The El La Los Las Le Les",
			Index:           idxs,
		},
	})
}

func (h *Handler) handleGetArtist(w http.ResponseWriter, r *http.Request, format string) {
	id := r.FormValue("id")
	if id == "" {
		h.writeError(w, format, 10, "Required parameter is missing: id")
		return
	}
	ar, albums, _, err := h.Store.GetArtist(id)
	if err != nil {
		h.writeError(w, format, 70, "Artist not found.")
		return
	}
	if format == "json" {
		m := artistToMap(ar)
		alList := make([]map[string]any, 0, len(albums))
		for _, al := range albums {
			alList = append(alList, albumToMap(al))
		}
		m["album"] = alList
		h.writeJSON(w, map[string]any{"artist": m})
		return
	}
	xAlbums := make([]xmlAlbum, 0, len(albums))
	for _, al := range albums {
		xAlbums = append(xAlbums, toXMLAlbum(al))
	}
	type artistDetailXML struct {
		ID         string     `xml:"id,attr"`
		Name       string     `xml:"name,attr"`
		CoverArt   string     `xml:"coverArt,attr,omitempty"`
		AlbumCount int        `xml:"albumCount,attr"`
		Album      []xmlAlbum `xml:"album"`
	}
	h.writeXML(w, struct {
		XMLName       xml.Name        `xml:"subsonic-response"`
		Xmlns         string          `xml:"xmlns,attr"`
		Status        string          `xml:"status,attr"`
		Version       string          `xml:"version,attr"`
		Type          string          `xml:"type,attr"`
		ServerVersion string          `xml:"serverVersion,attr"`
		OpenSubsonic  bool            `xml:"openSubsonic,attr"`
		Artist        artistDetailXML `xml:"artist"`
	}{
		Xmlns:         subsonicNS,
		Status:        "ok",
		Version:       subsonicVersion,
		Type:          serverType,
		ServerVersion: h.Cfg.Version,
		OpenSubsonic:  true,
		Artist: artistDetailXML{
			ID:         ar.ID,
			Name:       ar.Name,
			CoverArt:   ar.CoverID,
			AlbumCount: ar.AlbumCount,
			Album:      xAlbums,
		},
	})
}

func (h *Handler) handleGetAlbumList(w http.ResponseWriter, r *http.Request, format string, v2 bool) {
	listType := r.FormValue("type")
	size, _ := strconv.Atoi(r.FormValue("size"))
	if size <= 0 {
		size = 20
	}
	if size > 500 {
		size = 500
	}
	offset, _ := strconv.Atoi(r.FormValue("offset"))
	if offset < 0 {
		offset = 0
	}

	albums := h.Store.ListAlbums("", "", listType)
	if listType == "random" {
		rng := rand.New(rand.NewSource(time.Now().UnixNano()))
		rng.Shuffle(len(albums), func(i, j int) {
			albums[i], albums[j] = albums[j], albums[i]
		})
	} else if listType == "byGenre" {
		genre := strings.TrimSpace(r.FormValue("genre"))
		if genre != "" {
			wantNorm := scanner.NormalizeGenre(genre)
			filtered := make([]model.Album, 0, len(albums))
			for _, al := range albums {
				if (wantNorm != "" && strings.EqualFold(scanner.NormalizeGenre(al.Genre), wantNorm)) ||
					strings.EqualFold(strings.TrimSpace(al.Genre), genre) {
					filtered = append(filtered, al)
				}
			}
			albums = filtered
		}
	} else if listType == "byYear" {
		fromY, _ := strconv.Atoi(r.FormValue("fromYear"))
		toY, _ := strconv.Atoi(r.FormValue("toYear"))
		if fromY > 0 || toY > 0 {
			lo, hi := fromY, toY
			reverse := false
			if lo > hi && hi > 0 {
				lo, hi = hi, lo
				reverse = true
			}
			filtered := make([]model.Album, 0, len(albums))
			for _, al := range albums {
				if lo > 0 && al.Year < lo {
					continue
				}
				if hi > 0 && al.Year > hi {
					continue
				}
				filtered = append(filtered, al)
			}
			if reverse {
				sort.Slice(filtered, func(i, j int) bool { return filtered[i].Year > filtered[j].Year })
			} else {
				sort.Slice(filtered, func(i, j int) bool { return filtered[i].Year < filtered[j].Year })
			}
			albums = filtered
		}
	}
	if offset >= len(albums) {
		albums = []model.Album{}
	} else {
		albums = albums[offset:]
		if size < len(albums) {
			albums = albums[:size]
		}
	}

	key := "albumList"
	if v2 {
		key = "albumList2"
	}
	if format == "json" {
		list := make([]map[string]any, 0, len(albums))
		for _, al := range albums {
			list = append(list, albumToMap(al))
		}
		h.writeJSON(w, map[string]any{
			key: map[string]any{"album": list},
		})
		return
	}
	xAlbums := make([]xmlAlbum, 0, len(albums))
	for _, al := range albums {
		xAlbums = append(xAlbums, toXMLAlbum(al))
	}
	type albumListXML struct {
		XMLName xml.Name
		Album   []xmlAlbum `xml:"album"`
	}
	h.writeXML(w, struct {
		XMLName       xml.Name     `xml:"subsonic-response"`
		Xmlns         string       `xml:"xmlns,attr"`
		Status        string       `xml:"status,attr"`
		Version       string       `xml:"version,attr"`
		Type          string       `xml:"type,attr"`
		ServerVersion string       `xml:"serverVersion,attr"`
		OpenSubsonic  bool         `xml:"openSubsonic,attr"`
		List          albumListXML `xml:",any"`
	}{
		Xmlns:         subsonicNS,
		Status:        "ok",
		Version:       subsonicVersion,
		Type:          serverType,
		ServerVersion: h.Cfg.Version,
		OpenSubsonic:  true,
		List:          albumListXML{XMLName: xml.Name{Local: key}, Album: xAlbums},
	})
}

func (h *Handler) handleGetAlbum(w http.ResponseWriter, r *http.Request, format string) {
	id := r.FormValue("id")
	if id == "" {
		h.writeError(w, format, 10, "Required parameter is missing: id")
		return
	}
	al, tracks, err := h.Store.GetAlbum(id)
	if err != nil {
		h.writeError(w, format, 70, "Album not found.")
		return
	}
	if format == "json" {
		m := albumToMap(al)
		songs := make([]map[string]any, 0, len(tracks))
		for _, tr := range tracks {
			songs = append(songs, songToMap(tr))
		}
		m["song"] = songs
		h.writeJSON(w, map[string]any{"album": m})
		return
	}
	xSongs := make([]xmlSong, 0, len(tracks))
	for _, tr := range tracks {
		xSongs = append(xSongs, toXMLSong(tr))
	}
	type albumDetailXML struct {
		xmlAlbum
		Song []xmlSong `xml:"song"`
	}
	h.writeXML(w, struct {
		XMLName       xml.Name       `xml:"subsonic-response"`
		Xmlns         string         `xml:"xmlns,attr"`
		Status        string         `xml:"status,attr"`
		Version       string         `xml:"version,attr"`
		Type          string         `xml:"type,attr"`
		ServerVersion string         `xml:"serverVersion,attr"`
		OpenSubsonic  bool           `xml:"openSubsonic,attr"`
		Album         albumDetailXML `xml:"album"`
	}{
		Xmlns:         subsonicNS,
		Status:        "ok",
		Version:       subsonicVersion,
		Type:          serverType,
		ServerVersion: h.Cfg.Version,
		OpenSubsonic:  true,
		Album: albumDetailXML{
			xmlAlbum: toXMLAlbum(al),
			Song:     xSongs,
		},
	})
}

func (h *Handler) handleGetSong(w http.ResponseWriter, r *http.Request, format string) {
	id := r.FormValue("id")
	if id == "" {
		h.writeError(w, format, 10, "Required parameter is missing: id")
		return
	}
	tr, err := h.Store.GetTrack(id)
	if err != nil {
		h.writeError(w, format, 70, "Song not found.")
		return
	}
	if format == "json" {
		h.writeJSON(w, map[string]any{"song": songToMap(tr)})
		return
	}
	h.writeXML(w, struct {
		XMLName       xml.Name `xml:"subsonic-response"`
		Xmlns         string   `xml:"xmlns,attr"`
		Status        string   `xml:"status,attr"`
		Version       string   `xml:"version,attr"`
		Type          string   `xml:"type,attr"`
		ServerVersion string   `xml:"serverVersion,attr"`
		OpenSubsonic  bool     `xml:"openSubsonic,attr"`
		Song          xmlSong  `xml:"song"`
	}{
		Xmlns:         subsonicNS,
		Status:        "ok",
		Version:       subsonicVersion,
		Type:          serverType,
		ServerVersion: h.Cfg.Version,
		OpenSubsonic:  true,
		Song:          toXMLSong(tr),
	})
}

func (h *Handler) handleSearch3(w http.ResponseWriter, r *http.Request, format string) {
	query := strings.TrimSpace(r.FormValue("query"))
	// Subsonic/OpenSubsonic clients send "" or `""` for full library sync.
	if query == `""` || query == `''` {
		query = ""
	}
	artistCount := parseCount(r.FormValue("artistCount"), 20)
	artistOffset := parseOffset(r.FormValue("artistOffset"))
	albumCount := parseCount(r.FormValue("albumCount"), 20)
	albumOffset := parseOffset(r.FormValue("albumOffset"))
	songCount := parseCount(r.FormValue("songCount"), 20)
	songOffset := parseOffset(r.FormValue("songOffset"))

	var artists []model.Artist
	if artistCount > 0 {
		allArtists := h.Store.ListArtists(query)
		if artistOffset < len(allArtists) {
			artists = allArtists[artistOffset:]
			if len(artists) > artistCount {
				artists = artists[:artistCount]
			}
		}
	}
	var albums []model.Album
	if albumCount > 0 {
		allAlbums := h.Store.ListAlbums(query, "", "name")
		if albumOffset < len(allAlbums) {
			albums = allAlbums[albumOffset:]
			if len(albums) > albumCount {
				albums = albums[:albumCount]
			}
		}
	}
	var tracks []model.Track
	if songCount > 0 {
		tracks = h.Store.ListTracks(model.TrackQuery{
			Query:  query,
			Limit:  songCount,
			Offset: songOffset,
		})
	}

	if format == "json" {
		jArtists := make([]map[string]any, 0, len(artists))
		for _, ar := range artists {
			jArtists = append(jArtists, artistToMap(ar))
		}
		jAlbums := make([]map[string]any, 0, len(albums))
		for _, al := range albums {
			jAlbums = append(jAlbums, albumToMap(al))
		}
		jSongs := make([]map[string]any, 0, len(tracks))
		for _, tr := range tracks {
			jSongs = append(jSongs, songToMap(tr))
		}
		h.writeJSON(w, map[string]any{
			"searchResult3": map[string]any{
				"artist": jArtists,
				"album":  jAlbums,
				"song":   jSongs,
			},
		})
		return
	}

	type xmlArtist struct {
		ID         string `xml:"id,attr"`
		Name       string `xml:"name,attr"`
		CoverArt   string `xml:"coverArt,attr,omitempty"`
		AlbumCount int    `xml:"albumCount,attr"`
	}
	type searchResult3XML struct {
		Artist []xmlArtist `xml:"artist"`
		Album  []xmlAlbum  `xml:"album"`
		Song   []xmlSong   `xml:"song"`
	}
	xArtists := make([]xmlArtist, 0, len(artists))
	for _, ar := range artists {
		xArtists = append(xArtists, xmlArtist{ID: ar.ID, Name: ar.Name, CoverArt: ar.CoverID, AlbumCount: ar.AlbumCount})
	}
	xAlbums := make([]xmlAlbum, 0, len(albums))
	for _, al := range albums {
		xAlbums = append(xAlbums, toXMLAlbum(al))
	}
	xSongs := make([]xmlSong, 0, len(tracks))
	for _, tr := range tracks {
		xSongs = append(xSongs, toXMLSong(tr))
	}
	h.writeXML(w, struct {
		XMLName       xml.Name         `xml:"subsonic-response"`
		Xmlns         string           `xml:"xmlns,attr"`
		Status        string           `xml:"status,attr"`
		Version       string           `xml:"version,attr"`
		Type          string           `xml:"type,attr"`
		ServerVersion string           `xml:"serverVersion,attr"`
		OpenSubsonic  bool             `xml:"openSubsonic,attr"`
		SearchResult3 searchResult3XML `xml:"searchResult3"`
	}{
		Xmlns:         subsonicNS,
		Status:        "ok",
		Version:       subsonicVersion,
		Type:          serverType,
		ServerVersion: h.Cfg.Version,
		OpenSubsonic:  true,
		SearchResult3: searchResult3XML{
			Artist: xArtists,
			Album:  xAlbums,
			Song:   xSongs,
		},
	})
}

// --- Phase 2 / 4 Extensions: Star / Unstar / GetStarred2 ---

func (h *Handler) handleStar(w http.ResponseWriter, r *http.Request, username, format string, star bool) {
	ids := r.Form["id"]
	if len(ids) == 0 {
		if single := r.FormValue("id"); single != "" {
			ids = []string{single}
		}
	}
	if len(ids) == 0 {
		h.writeError(w, format, 10, "Required parameter is missing: id")
		return
	}
	for _, id := range ids {
		if star {
			_ = h.Store.StarTrack(username, id)
		} else {
			_ = h.Store.UnstarTrack(username, id)
		}
	}
	h.writeOK(w, format, "star", nil)
}

func (h *Handler) handleGetStarred(w http.ResponseWriter, username, format string, v2 bool) {
	tracks := h.Store.ListStarredTracks(username)
	key := "starred"
	if v2 {
		key = "starred2"
	}
	if format == "json" {
		songs := make([]map[string]any, 0, len(tracks))
		for _, tr := range tracks {
			songs = append(songs, songToMap(tr))
		}
		h.writeJSON(w, map[string]any{
			key: map[string]any{
				"artist": []any{},
				"album":  []any{},
				"song":   songs,
			},
		})
		return
	}
	xSongs := make([]xmlSong, 0, len(tracks))
	for _, tr := range tracks {
		xSongs = append(xSongs, toXMLSong(tr))
	}
	type starredXML struct {
		XMLName xml.Name
		Song    []xmlSong `xml:"song"`
	}
	h.writeXML(w, struct {
		XMLName       xml.Name   `xml:"subsonic-response"`
		Xmlns         string     `xml:"xmlns,attr"`
		Status        string     `xml:"status,attr"`
		Version       string     `xml:"version,attr"`
		Type          string     `xml:"type,attr"`
		ServerVersion string     `xml:"serverVersion,attr"`
		OpenSubsonic  bool       `xml:"openSubsonic,attr"`
		Starred       starredXML `xml:",any"`
	}{
		Xmlns:         subsonicNS,
		Status:        "ok",
		Version:       subsonicVersion,
		Type:          serverType,
		ServerVersion: h.Cfg.Version,
		OpenSubsonic:  true,
		Starred:       starredXML{XMLName: xml.Name{Local: key}, Song: xSongs},
	})
}

// --- Playlists ---

func (h *Handler) handleGetPlaylists(w http.ResponseWriter, r *http.Request, user model.User, format string) {
	targetUser := strings.TrimSpace(r.FormValue("username"))
	if targetUser == "" || user.Role != model.RoleAdmin {
		targetUser = user.Username
	}
	allPls := h.Store.ListPlaylists()
	pls := make([]model.Playlist, 0, len(allPls))
	for _, pl := range allPls {
		if pl.Owner != "" && !strings.EqualFold(pl.Owner, targetUser) && user.Role != model.RoleAdmin {
			continue
		}
		if pl.Owner != "" && r.FormValue("username") != "" && !strings.EqualFold(pl.Owner, targetUser) {
			continue
		}
		pls = append(pls, pl)
	}
	if format == "json" {
		list := make([]map[string]any, 0, len(pls))
		for _, pl := range pls {
			list = append(list, playlistToMap(pl, targetUser))
		}
		h.writeJSON(w, map[string]any{
			"playlists": map[string]any{"playlist": list},
		})
		return
	}
	xPls := make([]xmlPlaylist, 0, len(pls))
	for _, pl := range pls {
		xPls = append(xPls, toXMLPlaylist(pl, targetUser))
	}
	type playlistsXML struct {
		Playlist []xmlPlaylist `xml:"playlist"`
	}
	h.writeXML(w, struct {
		XMLName       xml.Name     `xml:"subsonic-response"`
		Xmlns         string       `xml:"xmlns,attr"`
		Status        string       `xml:"status,attr"`
		Version       string       `xml:"version,attr"`
		Type          string       `xml:"type,attr"`
		ServerVersion string       `xml:"serverVersion,attr"`
		OpenSubsonic  bool         `xml:"openSubsonic,attr"`
		Playlists     playlistsXML `xml:"playlists"`
	}{
		Xmlns:         subsonicNS,
		Status:        "ok",
		Version:       subsonicVersion,
		Type:          serverType,
		ServerVersion: h.Cfg.Version,
		OpenSubsonic:  true,
		Playlists:     playlistsXML{Playlist: xPls},
	})
}

func (h *Handler) handleGetPlaylist(w http.ResponseWriter, r *http.Request, user model.User, format string) {
	id := r.FormValue("id")
	if id == "" {
		h.writeError(w, format, 10, "Required parameter is missing: id")
		return
	}
	pl, tracks, err := h.Store.GetPlaylist(id)
	if err != nil {
		h.writeError(w, format, 70, "Playlist not found.")
		return
	}
	if format == "json" {
		m := playlistToMap(pl, user.Username)
		entries := make([]map[string]any, 0, len(tracks))
		for _, tr := range tracks {
			entries = append(entries, songToMap(tr))
		}
		m["entry"] = entries
		h.writeJSON(w, map[string]any{"playlist": m})
		return
	}
	xEntries := make([]xmlSong, 0, len(tracks))
	for _, tr := range tracks {
		xEntries = append(xEntries, toXMLSong(tr))
	}
	type playlistDetailXML struct {
		xmlPlaylist
		Entry []xmlSong `xml:"entry"`
	}
	h.writeXML(w, struct {
		XMLName       xml.Name          `xml:"subsonic-response"`
		Xmlns         string            `xml:"xmlns,attr"`
		Status        string            `xml:"status,attr"`
		Version       string            `xml:"version,attr"`
		Type          string            `xml:"type,attr"`
		ServerVersion string            `xml:"serverVersion,attr"`
		OpenSubsonic  bool              `xml:"openSubsonic,attr"`
		Playlist      playlistDetailXML `xml:"playlist"`
	}{
		Xmlns:         subsonicNS,
		Status:        "ok",
		Version:       subsonicVersion,
		Type:          serverType,
		ServerVersion: h.Cfg.Version,
		OpenSubsonic:  true,
		Playlist: playlistDetailXML{
			xmlPlaylist: toXMLPlaylist(pl, user.Username),
			Entry:       xEntries,
		},
	})
}

func (h *Handler) handleCreatePlaylist(w http.ResponseWriter, r *http.Request, user model.User, format string) {
	playlistID := r.FormValue("playlistId")
	name := strings.TrimSpace(r.FormValue("name"))
	songIDs := r.Form["songId"]

	var pl model.Playlist
	var err error
	if playlistID != "" {
		pl, err = h.Store.UpdatePlaylist(playlistID, name, "")
		if err != nil {
			h.writeError(w, format, 70, "Playlist not found.")
			return
		}
	} else {
		if name == "" {
			h.writeError(w, format, 10, "Required parameter is missing: name")
			return
		}
		pl, err = h.Store.CreatePlaylist(name, "")
		if err != nil {
			h.writeError(w, format, 0, err.Error())
			return
		}
	}
	for _, sid := range songIDs {
		if updated, err := h.Store.AddTrackToPlaylist(pl.ID, sid); err == nil {
			pl = updated
		}
	}
	if format == "json" {
		h.writeJSON(w, map[string]any{"playlist": playlistToMap(pl, user.Username)})
		return
	}
	h.writeXML(w, struct {
		XMLName       xml.Name    `xml:"subsonic-response"`
		Xmlns         string      `xml:"xmlns,attr"`
		Status        string      `xml:"status,attr"`
		Version       string      `xml:"version,attr"`
		Type          string      `xml:"type,attr"`
		ServerVersion string      `xml:"serverVersion,attr"`
		OpenSubsonic  bool        `xml:"openSubsonic,attr"`
		Playlist      xmlPlaylist `xml:"playlist"`
	}{
		Xmlns:         subsonicNS,
		Status:        "ok",
		Version:       subsonicVersion,
		Type:          serverType,
		ServerVersion: h.Cfg.Version,
		OpenSubsonic:  true,
		Playlist:      toXMLPlaylist(pl, user.Username),
	})
}

func (h *Handler) handleUpdatePlaylist(w http.ResponseWriter, r *http.Request, format string) {
	id := r.FormValue("playlistId")
	if id == "" {
		h.writeError(w, format, 10, "Required parameter is missing: playlistId")
		return
	}
	name := r.FormValue("name")
	comment := r.FormValue("comment")
	if name != "" || comment != "" {
		if _, err := h.Store.UpdatePlaylist(id, name, comment); err != nil {
			h.writeError(w, format, 70, "Playlist not found.")
			return
		}
	}
	for _, sid := range r.Form["songIdToAdd"] {
		_, _ = h.Store.AddTrackToPlaylist(id, sid)
	}
	if removeIndices := r.Form["songIndexToRemove"]; len(removeIndices) > 0 {
		if _, tracks, err := h.Store.GetPlaylist(id); err == nil {
			for _, idxStr := range removeIndices {
				if idx, err := strconv.Atoi(idxStr); err == nil && idx >= 0 && idx < len(tracks) {
					_, _ = h.Store.RemoveTrackFromPlaylist(id, tracks[idx].ID)
				}
			}
		}
	}
	h.writeOK(w, format, "updatePlaylist", nil)
}

func (h *Handler) handleDeletePlaylist(w http.ResponseWriter, r *http.Request, format string) {
	id := r.FormValue("id")
	if id == "" {
		h.writeError(w, format, 10, "Required parameter is missing: id")
		return
	}
	if err := h.Store.DeletePlaylist(id); err != nil {
		h.writeError(w, format, 70, "Playlist not found.")
		return
	}
	h.writeOK(w, format, "deletePlaylist", nil)
}

// --- Lyrics ---

func (h *Handler) handleGetLyrics(w http.ResponseWriter, r *http.Request, format string) {
	artist := strings.TrimSpace(r.FormValue("artist"))
	title := strings.TrimSpace(r.FormValue("title"))
	q := strings.TrimSpace(title)
	if q == "" {
		q = artist
	}
	var matched model.Track
	found := false
	for _, tr := range h.Store.ListTracks(model.TrackQuery{Query: q, Limit: 20}) {
		if (title == "" || strings.EqualFold(tr.Title, title)) && (artist == "" || strings.EqualFold(tr.Artist, artist)) {
			matched = tr
			found = true
			break
		}
	}
	var res model.LyricsResponse
	if found {
		res = h.API.ResolveLyrics(r.Context(), matched, true)
	}
	if format == "json" {
		h.writeJSON(w, map[string]any{
			"lyrics": map[string]any{
				"artist": matched.Artist,
				"title":  matched.Title,
				"value":  res.Raw,
			},
		})
		return
	}
	type xmlLyrics struct {
		Artist string `xml:"artist,attr,omitempty"`
		Title  string `xml:"title,attr,omitempty"`
		Value  string `xml:",chardata"`
	}
	h.writeXML(w, struct {
		XMLName       xml.Name  `xml:"subsonic-response"`
		Xmlns         string    `xml:"xmlns,attr"`
		Status        string    `xml:"status,attr"`
		Version       string    `xml:"version,attr"`
		Type          string    `xml:"type,attr"`
		ServerVersion string    `xml:"serverVersion,attr"`
		OpenSubsonic  bool      `xml:"openSubsonic,attr"`
		Lyrics        xmlLyrics `xml:"lyrics"`
	}{
		Xmlns:         subsonicNS,
		Status:        "ok",
		Version:       subsonicVersion,
		Type:          serverType,
		ServerVersion: h.Cfg.Version,
		OpenSubsonic:  true,
		Lyrics:        xmlLyrics{Artist: matched.Artist, Title: matched.Title, Value: res.Raw},
	})
}

func (h *Handler) handleGetLyricsBySongID(w http.ResponseWriter, r *http.Request, format string) {
	id := r.FormValue("id")
	if id == "" {
		h.writeError(w, format, 10, "Required parameter is missing: id")
		return
	}
	tr, err := h.Store.GetTrack(id)
	if err != nil {
		h.writeError(w, format, 70, "Song not found.")
		return
	}
	res := h.API.ResolveLyrics(r.Context(), tr, true)
	if format == "json" {
		lines := make([]map[string]any, 0, len(res.Lines))
		for _, ln := range res.Lines {
			lines = append(lines, map[string]any{"start": ln.TimeMs, "value": ln.Text})
		}
		structured := []map[string]any{}
		if len(lines) > 0 || strings.TrimSpace(res.Raw) != "" {
			structured = append(structured, map[string]any{
				"displayArtist": tr.Artist,
				"displayTitle":  tr.Title,
				"lang":          "und",
				"synced":        res.Synced,
				"line":          lines,
			})
		}
		h.writeJSON(w, map[string]any{
			"lyricsList": map[string]any{"structuredLyrics": structured},
		})
		return
	}
	type xmlLine struct {
		Start int64  `xml:"start,attr"`
		Value string `xml:",chardata"`
	}
	type xmlStructured struct {
		DisplayArtist string    `xml:"displayArtist,attr"`
		DisplayTitle  string    `xml:"displayTitle,attr"`
		Lang          string    `xml:"lang,attr"`
		Synced        bool      `xml:"synced,attr"`
		Line          []xmlLine `xml:"line"`
	}
	type xmlLyricsList struct {
		StructuredLyrics []xmlStructured `xml:"structuredLyrics"`
	}
	var list []xmlStructured
	if len(res.Lines) > 0 {
		xLines := make([]xmlLine, 0, len(res.Lines))
		for _, ln := range res.Lines {
			xLines = append(xLines, xmlLine{Start: ln.TimeMs, Value: ln.Text})
		}
		list = append(list, xmlStructured{
			DisplayArtist: tr.Artist,
			DisplayTitle:  tr.Title,
			Lang:          "und",
			Synced:        res.Synced,
			Line:          xLines,
		})
	}
	h.writeXML(w, struct {
		XMLName       xml.Name      `xml:"subsonic-response"`
		Xmlns         string        `xml:"xmlns,attr"`
		Status        string        `xml:"status,attr"`
		Version       string        `xml:"version,attr"`
		Type          string        `xml:"type,attr"`
		ServerVersion string        `xml:"serverVersion,attr"`
		OpenSubsonic  bool          `xml:"openSubsonic,attr"`
		LyricsList    xmlLyricsList `xml:"lyricsList"`
	}{
		Xmlns:         subsonicNS,
		Status:        "ok",
		Version:       subsonicVersion,
		Type:          serverType,
		ServerVersion: h.Cfg.Version,
		OpenSubsonic:  true,
		LyricsList:    xmlLyricsList{StructuredLyrics: list},
	})
}

// --- Scrobble ---

func (h *Handler) handleScrobble(w http.ResponseWriter, r *http.Request, username, format string) {
	id := r.FormValue("id")
	if id == "" {
		h.writeError(w, format, 10, "Required parameter is missing: id")
		return
	}
	submission := strings.ToLower(strings.TrimSpace(r.FormValue("submission")))
	if submission != "false" {
		ts := time.Now()
		if rawMs := r.FormValue("time"); rawMs != "" {
			if ms, err := strconv.ParseInt(rawMs, 10, 64); err == nil && ms > 0 {
				ts = time.UnixMilli(ms)
			}
		}
		_ = h.Store.RecordPlay(username, id, ts)
	}
	h.writeOK(w, format, "scrobble", nil)
}

func (h *Handler) handleExtensions(w http.ResponseWriter, format string) {
	if format == "json" {
		h.writeJSON(w, map[string]any{
			"openSubsonicExtensions": []map[string]any{
				{"name": "formPost", "versions": []int{1}},
				{"name": "transcodeOffset", "versions": []int{1}},
				{"name": "songLyrics", "versions": []int{1}},
			},
		})
		return
	}
	type xmlExt struct {
		Name     string `xml:"name,attr"`
		Versions []int  `xml:"versions"`
	}
	h.writeXML(w, struct {
		XMLName                xml.Name `xml:"subsonic-response"`
		Xmlns                  string   `xml:"xmlns,attr"`
		Status                 string   `xml:"status,attr"`
		Version                string   `xml:"version,attr"`
		Type                   string   `xml:"type,attr"`
		ServerVersion          string   `xml:"serverVersion,attr"`
		OpenSubsonic           bool     `xml:"openSubsonic,attr"`
		OpenSubsonicExtensions []xmlExt `xml:"openSubsonicExtensions"`
	}{
		Xmlns:         subsonicNS,
		Status:        "ok",
		Version:       subsonicVersion,
		Type:          serverType,
		ServerVersion: h.Cfg.Version,
		OpenSubsonic:  true,
		OpenSubsonicExtensions: []xmlExt{
			{Name: "formPost", Versions: []int{1}},
			{Name: "transcodeOffset", Versions: []int{1}},
			{Name: "songLyrics", Versions: []int{1}},
		},
	})
}

func (h *Handler) writeOK(w http.ResponseWriter, format, _ string, extra map[string]any) {
	if format == "json" {
		h.writeJSON(w, extra)
		return
	}
	h.writeXML(w, struct {
		XMLName       xml.Name `xml:"subsonic-response"`
		Xmlns         string   `xml:"xmlns,attr"`
		Status        string   `xml:"status,attr"`
		Version       string   `xml:"version,attr"`
		Type          string   `xml:"type,attr"`
		ServerVersion string   `xml:"serverVersion,attr"`
		OpenSubsonic  bool     `xml:"openSubsonic,attr"`
	}{
		Xmlns:         subsonicNS,
		Status:        "ok",
		Version:       subsonicVersion,
		Type:          serverType,
		ServerVersion: h.Cfg.Version,
		OpenSubsonic:  true,
	})
}

func (h *Handler) writeError(w http.ResponseWriter, format string, code int, msg string) {
	if format == "json" {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"subsonic-response": map[string]any{
				"status":        "failed",
				"version":       subsonicVersion,
				"type":          serverType,
				"serverVersion": h.Cfg.Version,
				"openSubsonic":  true,
				"error": map[string]any{
					"code":    code,
					"message": msg,
				},
			},
		})
		return
	}
	type xmlErr struct {
		Code    int    `xml:"code,attr"`
		Message string `xml:"message,attr"`
	}
	h.writeXML(w, struct {
		XMLName       xml.Name `xml:"subsonic-response"`
		Xmlns         string   `xml:"xmlns,attr"`
		Status        string   `xml:"status,attr"`
		Version       string   `xml:"version,attr"`
		Type          string   `xml:"type,attr"`
		ServerVersion string   `xml:"serverVersion,attr"`
		OpenSubsonic  bool     `xml:"openSubsonic,attr"`
		Error         xmlErr   `xml:"error"`
	}{
		Xmlns:         subsonicNS,
		Status:        "failed",
		Version:       subsonicVersion,
		Type:          serverType,
		ServerVersion: h.Cfg.Version,
		OpenSubsonic:  true,
		Error:         xmlErr{Code: code, Message: msg},
	})
}

func (h *Handler) writeJSON(w http.ResponseWriter, extra map[string]any) {
	resp := map[string]any{
		"status":        "ok",
		"version":       subsonicVersion,
		"type":          serverType,
		"serverVersion": h.Cfg.Version,
		"openSubsonic":  true,
	}
	for k, v := range extra {
		resp[k] = v
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"subsonic-response": resp,
	})
}

func (h *Handler) writeXML(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(xml.Header))
	_ = xml.NewEncoder(w).Encode(v)
}

type xmlAlbum struct {
	ID        string `xml:"id,attr"`
	Name      string `xml:"name,attr"`
	Artist    string `xml:"artist,attr"`
	ArtistID  string `xml:"artistId,attr"`
	CoverArt  string `xml:"coverArt,attr,omitempty"`
	SongCount int    `xml:"songCount,attr"`
	Duration  int    `xml:"duration,attr"`
	Year      int    `xml:"year,attr,omitempty"`
	Genre     string `xml:"genre,attr,omitempty"`
	Created   string `xml:"created,attr,omitempty"`
}

type xmlSong struct {
	ID          string `xml:"id,attr"`
	Parent      string `xml:"parent,attr"`
	Title       string `xml:"title,attr"`
	Album       string `xml:"album,attr"`
	Artist      string `xml:"artist,attr"`
	AlbumID     string `xml:"albumId,attr"`
	ArtistID    string `xml:"artistId,attr"`
	Track       int    `xml:"track,attr,omitempty"`
	DiscNumber  int    `xml:"discNumber,attr,omitempty"`
	Year        int    `xml:"year,attr,omitempty"`
	Genre       string `xml:"genre,attr,omitempty"`
	CoverArt    string `xml:"coverArt,attr,omitempty"`
	Size        int64  `xml:"size,attr"`
	ContentType string `xml:"contentType,attr"`
	Suffix      string `xml:"suffix,attr"`
	Duration    int    `xml:"duration,attr,omitempty"`
	BitRate     int    `xml:"bitRate,attr,omitempty"`
	Starred     string `xml:"starred,attr,omitempty"`
	IsDir       bool   `xml:"isDir,attr"`
	Type        string `xml:"type,attr"`
}

type xmlPlaylist struct {
	ID        string `xml:"id,attr"`
	Name      string `xml:"name,attr"`
	Comment   string `xml:"comment,attr,omitempty"`
	Owner     string `xml:"owner,attr"`
	Public    bool   `xml:"public,attr"`
	SongCount int    `xml:"songCount,attr"`
	CoverArt  string `xml:"coverArt,attr,omitempty"`
	Created   string `xml:"created,attr"`
	Changed   string `xml:"changed,attr"`
}

func toXMLAlbum(al model.Album) xmlAlbum {
	return xmlAlbum{
		ID:        al.ID,
		Name:      al.Name,
		Artist:    al.Artist,
		ArtistID:  al.ArtistID,
		CoverArt:  al.CoverID,
		SongCount: al.TrackCount,
		Duration:  al.Duration,
		Year:      al.Year,
		Genre:     al.Genre,
		Created:   al.CreatedAt.UTC().Format(time.RFC3339),
	}
}

func toXMLSong(tr model.Track) xmlSong {
	s := xmlSong{
		ID:          tr.ID,
		Parent:      tr.AlbumID,
		Title:       tr.Title,
		Album:       tr.Album,
		Artist:      tr.Artist,
		AlbumID:     tr.AlbumID,
		ArtistID:    tr.ArtistID,
		Track:       tr.TrackNumber,
		DiscNumber:  tr.DiscNumber,
		Year:        tr.Year,
		Genre:       tr.Genre,
		CoverArt:    tr.ID,
		Size:        tr.Size,
		ContentType: tr.ContentType,
		Suffix:      tr.Suffix,
		Duration:    tr.Duration,
		BitRate:     tr.BitRate,
		IsDir:       false,
		Type:        "music",
	}
	if tr.StarredAt != nil {
		s.Starred = tr.StarredAt.UTC().Format(time.RFC3339)
	}
	return s
}

func toXMLPlaylist(pl model.Playlist, defaultOwner string) xmlPlaylist {
	owner := pl.Owner
	if owner == "" {
		owner = defaultOwner
	}
	return xmlPlaylist{
		ID:        pl.ID,
		Name:      pl.Name,
		Comment:   pl.Description,
		Owner:     owner,
		Public:    true,
		SongCount: pl.TrackCount,
		CoverArt:  pl.CoverID,
		Created:   pl.CreatedAt.UTC().Format(time.RFC3339),
		Changed:   pl.UpdatedAt.UTC().Format(time.RFC3339),
	}
}

func artistToMap(ar model.Artist) map[string]any {
	return map[string]any{
		"id":         ar.ID,
		"name":       ar.Name,
		"coverArt":   ar.CoverID,
		"albumCount": ar.AlbumCount,
	}
}

func albumToMap(al model.Album) map[string]any {
	return map[string]any{
		"id":        al.ID,
		"name":      al.Name,
		"artist":    al.Artist,
		"artistId":  al.ArtistID,
		"coverArt":  al.CoverID,
		"songCount": al.TrackCount,
		"duration":  al.Duration,
		"year":      al.Year,
		"genre":     al.Genre,
		"created":   al.CreatedAt.UTC().Format(time.RFC3339),
	}
}

func songToMap(tr model.Track) map[string]any {
	m := map[string]any{
		"id":          tr.ID,
		"parent":      tr.AlbumID,
		"isDir":       false,
		"title":       tr.Title,
		"album":       tr.Album,
		"artist":      tr.Artist,
		"albumId":     tr.AlbumID,
		"artistId":    tr.ArtistID,
		"track":       tr.TrackNumber,
		"discNumber":  tr.DiscNumber,
		"year":        tr.Year,
		"genre":       tr.Genre,
		"coverArt":    tr.ID,
		"size":        tr.Size,
		"contentType": tr.ContentType,
		"suffix":      tr.Suffix,
		"duration":    tr.Duration,
		"bitRate":     tr.BitRate,
		"type":        "music",
	}
	if tr.StarredAt != nil {
		m["starred"] = tr.StarredAt.UTC().Format(time.RFC3339)
	}
	if tr.ReplayGainTrack != 0 || tr.ReplayGainAlbum != 0 {
		m["replayGain"] = map[string]any{
			"trackGain": tr.ReplayGainTrack,
			"albumGain": tr.ReplayGainAlbum,
		}
	}
	return m
}

func playlistToMap(pl model.Playlist, defaultOwner string) map[string]any {
	owner := pl.Owner
	if owner == "" {
		owner = defaultOwner
	}
	return map[string]any{
		"id":        pl.ID,
		"name":      pl.Name,
		"comment":   pl.Description,
		"owner":     owner,
		"public":    true,
		"songCount": pl.TrackCount,
		"coverArt":  pl.CoverID,
		"created":   pl.CreatedAt.UTC().Format(time.RFC3339),
		"changed":   pl.UpdatedAt.UTC().Format(time.RFC3339),
	}
}

func indexBucket(name string) string {
	for _, r := range strings.TrimSpace(name) {
		if unicode.IsLetter(r) && r < 128 {
			return strings.ToUpper(string(r))
		}
		return "#"
	}
	return "#"
}

func parseCount(raw string, fallback int) int {
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 {
		return fallback
	}
	if n > 500 {
		return 500
	}
	return n
}

func parseOffset(raw string) int {
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// --- Additional OpenSubsonic Standard Endpoints ---

func (h *Handler) handleGetUser(w http.ResponseWriter, r *http.Request, caller model.User, format string) {
	targetName := strings.TrimSpace(r.FormValue("username"))
	target := caller
	if targetName != "" && !strings.EqualFold(targetName, caller.Username) {
		if caller.Role != model.RoleAdmin {
			h.writeError(w, format, 50, "User is not authorized for the given operation.")
			return
		}
		if u, ok := h.API.LookupUser(targetName); ok {
			target = u
		} else {
			h.writeError(w, format, 70, "User not found.")
			return
		}
	}
	isAdmin := target.Role == model.RoleAdmin
	sources := h.Store.ListSources()
	folders := make([]int, 0, len(sources))
	for i := range sources {
		folders = append(folders, i+1)
	}
	if format == "json" {
		h.writeJSON(w, map[string]any{
			"user": map[string]any{
				"username":          target.Username,
				"scrobblingEnabled": true,
				"adminRole":         isAdmin,
				"settingsRole":      isAdmin,
				"downloadRole":      true,
				"uploadRole":        isAdmin,
				"playlistRole":      true,
				"coverArtRole":      true,
				"commentRole":       false,
				"podcastRole":       false,
				"streamRole":        true,
				"jukeboxRole":       false,
				"shareRole":         false,
				"folder":            folders,
			},
		})
		return
	}
	type userXML struct {
		Username          string `xml:"username,attr"`
		ScrobblingEnabled bool   `xml:"scrobblingEnabled,attr"`
		AdminRole         bool   `xml:"adminRole,attr"`
		SettingsRole      bool   `xml:"settingsRole,attr"`
		DownloadRole      bool   `xml:"downloadRole,attr"`
		UploadRole        bool   `xml:"uploadRole,attr"`
		PlaylistRole      bool   `xml:"playlistRole,attr"`
		CoverArtRole      bool   `xml:"coverArtRole,attr"`
		CommentRole       bool   `xml:"commentRole,attr"`
		PodcastRole       bool   `xml:"podcastRole,attr"`
		StreamRole        bool   `xml:"streamRole,attr"`
		JukeboxRole       bool   `xml:"jukeboxRole,attr"`
		ShareRole         bool   `xml:"shareRole,attr"`
		Folder            []int  `xml:"folder"`
	}
	h.writeXML(w, struct {
		XMLName       xml.Name `xml:"subsonic-response"`
		Xmlns         string   `xml:"xmlns,attr"`
		Status        string   `xml:"status,attr"`
		Version       string   `xml:"version,attr"`
		Type          string   `xml:"type,attr"`
		ServerVersion string   `xml:"serverVersion,attr"`
		OpenSubsonic  bool     `xml:"openSubsonic,attr"`
		User          userXML  `xml:"user"`
	}{
		Xmlns:         subsonicNS,
		Status:        "ok",
		Version:       subsonicVersion,
		Type:          serverType,
		ServerVersion: h.Cfg.Version,
		OpenSubsonic:  true,
		User: userXML{
			Username:          target.Username,
			ScrobblingEnabled: true,
			AdminRole:         isAdmin,
			SettingsRole:      isAdmin,
			DownloadRole:      true,
			UploadRole:        isAdmin,
			PlaylistRole:      true,
			CoverArtRole:      true,
			StreamRole:        true,
			Folder:            folders,
		},
	})
}

func (h *Handler) handleGetGenres(w http.ResponseWriter, format string) {
	tracks := h.Store.ListTracks(model.TrackQuery{})
	type genreAgg struct {
		name      string
		songCount int
		albums    map[string]bool
	}
	byKey := make(map[string]*genreAgg)
	for _, tr := range tracks {
		g := scanner.NormalizeGenre(tr.Genre)
		if g == "" {
			continue
		}
		key := strings.ToLower(g)
		agg, ok := byKey[key]
		if !ok {
			agg = &genreAgg{name: g, albums: make(map[string]bool)}
			byKey[key] = agg
		}
		agg.songCount++
		if tr.AlbumID != "" {
			agg.albums[tr.AlbumID] = true
		}
	}
	list := make([]*genreAgg, 0, len(byKey))
	for _, a := range byKey {
		list = append(list, a)
	}
	sort.Slice(list, func(i, j int) bool {
		return strings.ToLower(list[i].name) < strings.ToLower(list[j].name)
	})

	if format == "json" {
		genres := make([]map[string]any, 0, len(list))
		for _, g := range list {
			genres = append(genres, map[string]any{
				"value":      g.name,
				"songCount":  g.songCount,
				"albumCount": len(g.albums),
			})
		}
		h.writeJSON(w, map[string]any{
			"genres": map[string]any{"genre": genres},
		})
		return
	}
	type genreXML struct {
		SongCount  int    `xml:"songCount,attr"`
		AlbumCount int    `xml:"albumCount,attr"`
		Value      string `xml:",chardata"`
	}
	type genresXML struct {
		Genre []genreXML `xml:"genre"`
	}
	xGenres := make([]genreXML, 0, len(list))
	for _, g := range list {
		xGenres = append(xGenres, genreXML{SongCount: g.songCount, AlbumCount: len(g.albums), Value: g.name})
	}
	h.writeXML(w, struct {
		XMLName       xml.Name  `xml:"subsonic-response"`
		Xmlns         string    `xml:"xmlns,attr"`
		Status        string    `xml:"status,attr"`
		Version       string    `xml:"version,attr"`
		Type          string    `xml:"type,attr"`
		ServerVersion string    `xml:"serverVersion,attr"`
		OpenSubsonic  bool      `xml:"openSubsonic,attr"`
		Genres        genresXML `xml:"genres"`
	}{
		Xmlns:         subsonicNS,
		Status:        "ok",
		Version:       subsonicVersion,
		Type:          serverType,
		ServerVersion: h.Cfg.Version,
		OpenSubsonic:  true,
		Genres:        genresXML{Genre: xGenres},
	})
}

func (h *Handler) handleGetSongsByGenre(w http.ResponseWriter, r *http.Request, format string) {
	genre := strings.TrimSpace(r.FormValue("genre"))
	if genre == "" {
		h.writeError(w, format, 10, "Required parameter is missing: genre")
		return
	}
	count := parseCount(r.FormValue("count"), 10)
	offset := parseOffset(r.FormValue("offset"))

	wantNorm := scanner.NormalizeGenre(genre)
	all := h.Store.ListTracks(model.TrackQuery{})
	matched := make([]model.Track, 0)
	for _, tr := range all {
		if (wantNorm != "" && strings.EqualFold(scanner.NormalizeGenre(tr.Genre), wantNorm)) ||
			strings.EqualFold(strings.TrimSpace(tr.Genre), genre) {
			matched = append(matched, tr)
		}
	}
	if offset >= len(matched) {
		matched = []model.Track{}
	} else {
		matched = matched[offset:]
		if count < len(matched) {
			matched = matched[:count]
		}
	}
	h.writeSongList(w, format, "songsByGenre", matched)
}

func (h *Handler) handleGetRandomSongs(w http.ResponseWriter, r *http.Request, format string) {
	size := parseCount(r.FormValue("size"), 10)
	genre := strings.TrimSpace(r.FormValue("genre"))
	fromYear, _ := strconv.Atoi(r.FormValue("fromYear"))
	toYear, _ := strconv.Atoi(r.FormValue("toYear"))

	wantNorm := scanner.NormalizeGenre(genre)
	all := h.Store.ListTracks(model.TrackQuery{})
	filtered := make([]model.Track, 0, len(all))
	for _, tr := range all {
		if genre != "" &&
			!(wantNorm != "" && strings.EqualFold(scanner.NormalizeGenre(tr.Genre), wantNorm)) &&
			!strings.EqualFold(strings.TrimSpace(tr.Genre), genre) {
			continue
		}
		if fromYear > 0 && tr.Year < fromYear {
			continue
		}
		if toYear > 0 && (tr.Year == 0 || tr.Year > toYear) {
			continue
		}
		filtered = append(filtered, tr)
	}
	rng := rand.New(rand.NewSource(time.Now().UnixNano()))
	rng.Shuffle(len(filtered), func(i, j int) {
		filtered[i], filtered[j] = filtered[j], filtered[i]
	})
	if size < len(filtered) {
		filtered = filtered[:size]
	}
	h.writeSongList(w, format, "randomSongs", filtered)
}

func (h *Handler) handleGetArtistInfo2(w http.ResponseWriter, r *http.Request, format string) {
	id := r.FormValue("id")
	if id == "" {
		h.writeError(w, format, 10, "Required parameter is missing: id")
		return
	}
	count := parseCount(r.FormValue("count"), 20)
	ar, _, _, err := h.Store.GetArtist(id)
	if err != nil {
		h.writeError(w, format, 70, "Artist not found.")
		return
	}
	allArtists := h.Store.ListArtists("")
	similar := make([]model.Artist, 0)
	for _, cand := range allArtists {
		if cand.ID != ar.ID {
			similar = append(similar, cand)
			if len(similar) >= count {
				break
			}
		}
	}
	if format == "json" {
		simList := make([]map[string]any, 0, len(similar))
		for _, sAr := range similar {
			simList = append(simList, artistToMap(sAr))
		}
		h.writeJSON(w, map[string]any{
			"artistInfo2": map[string]any{
				"biography":      "",
				"musicBrainzId":  "",
				"lastFmUrl":      "",
				"smallImageUrl":  "",
				"mediumImageUrl": "",
				"largeImageUrl":  "",
				"similarArtist":  simList,
			},
		})
		return
	}
	type simArtistXML struct {
		ID         string `xml:"id,attr"`
		Name       string `xml:"name,attr"`
		CoverArt   string `xml:"coverArt,attr,omitempty"`
		AlbumCount int    `xml:"albumCount,attr"`
	}
	type artistInfo2XML struct {
		Biography     string         `xml:"biography,omitempty"`
		SimilarArtist []simArtistXML `xml:"similarArtist"`
	}
	xSim := make([]simArtistXML, 0, len(similar))
	for _, sAr := range similar {
		xSim = append(xSim, simArtistXML{ID: sAr.ID, Name: sAr.Name, CoverArt: sAr.CoverID, AlbumCount: sAr.AlbumCount})
	}
	h.writeXML(w, struct {
		XMLName       xml.Name       `xml:"subsonic-response"`
		Xmlns         string         `xml:"xmlns,attr"`
		Status        string         `xml:"status,attr"`
		Version       string         `xml:"version,attr"`
		Type          string         `xml:"type,attr"`
		ServerVersion string         `xml:"serverVersion,attr"`
		OpenSubsonic  bool           `xml:"openSubsonic,attr"`
		ArtistInfo2   artistInfo2XML `xml:"artistInfo2"`
	}{
		Xmlns:         subsonicNS,
		Status:        "ok",
		Version:       subsonicVersion,
		Type:          serverType,
		ServerVersion: h.Cfg.Version,
		OpenSubsonic:  true,
		ArtistInfo2:   artistInfo2XML{SimilarArtist: xSim},
	})
}

func (h *Handler) handleGetAlbumInfo2(w http.ResponseWriter, r *http.Request, format string) {
	id := r.FormValue("id")
	if id == "" {
		h.writeError(w, format, 10, "Required parameter is missing: id")
		return
	}
	if _, _, err := h.Store.GetAlbum(id); err != nil {
		h.writeError(w, format, 70, "Album not found.")
		return
	}
	if format == "json" {
		h.writeJSON(w, map[string]any{
			"albumInfo": map[string]any{
				"notes":          "",
				"musicBrainzId":  "",
				"lastFmUrl":      "",
				"smallImageUrl":  "",
				"mediumImageUrl": "",
				"largeImageUrl":  "",
			},
		})
		return
	}
	type albumInfoXML struct {
		Notes string `xml:"notes,omitempty"`
	}
	h.writeXML(w, struct {
		XMLName       xml.Name     `xml:"subsonic-response"`
		Xmlns         string       `xml:"xmlns,attr"`
		Status        string       `xml:"status,attr"`
		Version       string       `xml:"version,attr"`
		Type          string       `xml:"type,attr"`
		ServerVersion string       `xml:"serverVersion,attr"`
		OpenSubsonic  bool         `xml:"openSubsonic,attr"`
		AlbumInfo     albumInfoXML `xml:"albumInfo"`
	}{
		Xmlns:         subsonicNS,
		Status:        "ok",
		Version:       subsonicVersion,
		Type:          serverType,
		ServerVersion: h.Cfg.Version,
		OpenSubsonic:  true,
		AlbumInfo:     albumInfoXML{},
	})
}

func (h *Handler) handleGetScanStatus(w http.ResponseWriter, format string) {
	tracks, _, _, _ := h.Store.Counts()
	scanning := h.API != nil && h.API.IsScanning()
	h.writeScanStatus(w, format, scanning, tracks)
}

func (h *Handler) handleStartScan(w http.ResponseWriter, user model.User, format string) {
	if user.Role != model.RoleAdmin {
		h.writeError(w, format, 50, "User is not authorized for the given operation.")
		return
	}
	if h.API != nil && !h.API.IsScanning() {
		go func() {
			_, _ = h.API.ScanAll(context.Background())
		}()
	}
	tracks, _, _, _ := h.Store.Counts()
	h.writeScanStatus(w, format, true, tracks)
}

func (h *Handler) writeScanStatus(w http.ResponseWriter, format string, scanning bool, count int) {
	if format == "json" {
		h.writeJSON(w, map[string]any{
			"scanStatus": map[string]any{
				"scanning": scanning,
				"count":    count,
			},
		})
		return
	}
	type scanStatusXML struct {
		Scanning bool `xml:"scanning,attr"`
		Count    int  `xml:"count,attr"`
	}
	h.writeXML(w, struct {
		XMLName       xml.Name      `xml:"subsonic-response"`
		Xmlns         string        `xml:"xmlns,attr"`
		Status        string        `xml:"status,attr"`
		Version       string        `xml:"version,attr"`
		Type          string        `xml:"type,attr"`
		ServerVersion string        `xml:"serverVersion,attr"`
		OpenSubsonic  bool          `xml:"openSubsonic,attr"`
		ScanStatus    scanStatusXML `xml:"scanStatus"`
	}{
		Xmlns:         subsonicNS,
		Status:        "ok",
		Version:       subsonicVersion,
		Type:          serverType,
		ServerVersion: h.Cfg.Version,
		OpenSubsonic:  true,
		ScanStatus:    scanStatusXML{Scanning: scanning, Count: count},
	})
}

type storedPlayQueue struct {
	Current   string   `json:"current"`
	Position  int64    `json:"position"`
	Username  string   `json:"username"`
	Changed   string   `json:"changed"`
	ChangedBy string   `json:"changedBy"`
	EntryIDs  []string `json:"entryIds"`
}

func playQueueMetaKey(username string) string {
	return "subsonic_playqueue_" + strings.ToLower(strings.TrimSpace(username))
}

func (h *Handler) handleSavePlayQueue(w http.ResponseWriter, r *http.Request, username, format string) {
	ids := r.Form["id"]
	current := strings.TrimSpace(r.FormValue("current"))
	pos, _ := strconv.ParseInt(r.FormValue("position"), 10, 64)
	if pos < 0 {
		pos = 0
	}
	changedBy := strings.TrimSpace(r.FormValue("c"))
	if changedBy == "" {
		changedBy = "auralis"
	}
	pq := storedPlayQueue{
		Current:   current,
		Position:  pos,
		Username:  username,
		Changed:   time.Now().UTC().Format(time.RFC3339),
		ChangedBy: changedBy,
		EntryIDs:  ids,
	}
	raw, err := json.Marshal(pq)
	if err != nil {
		h.writeError(w, format, 0, err.Error())
		return
	}
	if err := h.Store.SetMeta(playQueueMetaKey(username), string(raw)); err != nil {
		h.writeError(w, format, 0, err.Error())
		return
	}
	h.writeOK(w, format, "savePlayQueue", nil)
}

func (h *Handler) handleGetPlayQueue(w http.ResponseWriter, username, format string) {
	raw, ok := h.Store.GetMeta(playQueueMetaKey(username))
	if !ok || strings.TrimSpace(raw) == "" {
		h.writeOK(w, format, "getPlayQueue", nil)
		return
	}
	var pq storedPlayQueue
	if err := json.Unmarshal([]byte(raw), &pq); err != nil {
		h.writeOK(w, format, "getPlayQueue", nil)
		return
	}
	tracks := make([]model.Track, 0, len(pq.EntryIDs))
	for _, tid := range pq.EntryIDs {
		if tr, err := h.Store.GetTrack(tid); err == nil {
			tracks = append(tracks, tr)
		}
	}
	if format == "json" {
		entries := make([]map[string]any, 0, len(tracks))
		for _, tr := range tracks {
			entries = append(entries, songToMap(tr))
		}
		h.writeJSON(w, map[string]any{
			"playQueue": map[string]any{
				"current":   pq.Current,
				"position":  pq.Position,
				"username":  pq.Username,
				"changed":   pq.Changed,
				"changedBy": pq.ChangedBy,
				"entry":     entries,
			},
		})
		return
	}
	xEntries := make([]xmlSong, 0, len(tracks))
	for _, tr := range tracks {
		xEntries = append(xEntries, toXMLSong(tr))
	}
	type playQueueXML struct {
		Current   string    `xml:"current,attr,omitempty"`
		Position  int64     `xml:"position,attr,omitempty"`
		Username  string    `xml:"username,attr"`
		Changed   string    `xml:"changed,attr"`
		ChangedBy string    `xml:"changedBy,attr"`
		Entry     []xmlSong `xml:"entry"`
	}
	h.writeXML(w, struct {
		XMLName       xml.Name     `xml:"subsonic-response"`
		Xmlns         string       `xml:"xmlns,attr"`
		Status        string       `xml:"status,attr"`
		Version       string       `xml:"version,attr"`
		Type          string       `xml:"type,attr"`
		ServerVersion string       `xml:"serverVersion,attr"`
		OpenSubsonic  bool         `xml:"openSubsonic,attr"`
		PlayQueue     playQueueXML `xml:"playQueue"`
	}{
		Xmlns:         subsonicNS,
		Status:        "ok",
		Version:       subsonicVersion,
		Type:          serverType,
		ServerVersion: h.Cfg.Version,
		OpenSubsonic:  true,
		PlayQueue: playQueueXML{
			Current:   pq.Current,
			Position:  pq.Position,
			Username:  pq.Username,
			Changed:   pq.Changed,
			ChangedBy: pq.ChangedBy,
			Entry:     xEntries,
		},
	})
}

func (h *Handler) handleGetSimilarSongs2(w http.ResponseWriter, r *http.Request, username, format string) {
	id := r.FormValue("id")
	if id == "" {
		h.writeError(w, format, 10, "Required parameter is missing: id")
		return
	}
	count := parseCount(r.FormValue("count"), 50)
	seedID := id
	if strings.HasPrefix(id, "ar-") {
		if _, _, tracks, err := h.Store.GetArtist(id); err == nil && len(tracks) > 0 {
			seedID = tracks[0].ID
		}
	} else if strings.HasPrefix(id, "al-") {
		if _, tracks, err := h.Store.GetAlbum(id); err == nil && len(tracks) > 0 {
			seedID = tracks[0].ID
		}
	}
	tracks, err := h.API.SimilarTracks(username, seedID, count, nil)
	if err != nil {
		h.writeError(w, format, 70, "Song not found.")
		return
	}
	h.writeSongList(w, format, "similarSongs2", tracks)
}

func (h *Handler) handleGetTopSongs(w http.ResponseWriter, r *http.Request, format string) {
	artist := strings.TrimSpace(r.FormValue("artist"))
	if artist == "" {
		h.writeError(w, format, 10, "Required parameter is missing: artist")
		return
	}
	count := parseCount(r.FormValue("count"), 50)
	all := h.Store.ListTracks(model.TrackQuery{})
	matched := make([]model.Track, 0)
	for _, tr := range all {
		if strings.EqualFold(strings.TrimSpace(tr.Artist), artist) {
			matched = append(matched, tr)
		}
	}
	sort.Slice(matched, func(i, j int) bool {
		if matched[i].PlayCount != matched[j].PlayCount {
			return matched[i].PlayCount > matched[j].PlayCount
		}
		return matched[i].TrackNumber < matched[j].TrackNumber
	})
	if count < len(matched) {
		matched = matched[:count]
	}
	h.writeSongList(w, format, "topSongs", matched)
}

func (h *Handler) writeSongList(w http.ResponseWriter, format, wrapper string, tracks []model.Track) {
	if format == "json" {
		songs := make([]map[string]any, 0, len(tracks))
		for _, tr := range tracks {
			songs = append(songs, songToMap(tr))
		}
		h.writeJSON(w, map[string]any{
			wrapper: map[string]any{"song": songs},
		})
		return
	}
	xSongs := make([]xmlSong, 0, len(tracks))
	for _, tr := range tracks {
		xSongs = append(xSongs, toXMLSong(tr))
	}
	type songListXML struct {
		XMLName xml.Name
		Song    []xmlSong `xml:"song"`
	}
	h.writeXML(w, struct {
		XMLName       xml.Name    `xml:"subsonic-response"`
		Xmlns         string      `xml:"xmlns,attr"`
		Status        string      `xml:"status,attr"`
		Version       string      `xml:"version,attr"`
		Type          string      `xml:"type,attr"`
		ServerVersion string      `xml:"serverVersion,attr"`
		OpenSubsonic  bool        `xml:"openSubsonic,attr"`
		List          songListXML `xml:",any"`
	}{
		Xmlns:         subsonicNS,
		Status:        "ok",
		Version:       subsonicVersion,
		Type:          serverType,
		ServerVersion: h.Cfg.Version,
		OpenSubsonic:  true,
		List:          songListXML{XMLName: xml.Name{Local: wrapper}, Song: xSongs},
	})
}
