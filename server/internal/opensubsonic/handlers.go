package opensubsonic

import (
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
	case "getArtists":
		h.handleGetArtists(w, format)
	case "getArtist":
		h.handleGetArtist(w, r, format)
	case "getAlbumList2":
		h.handleGetAlbumList2(w, r, format)
	case "getAlbum":
		h.handleGetAlbum(w, r, format)
	case "getSong":
		h.handleGetSong(w, r, format)
	case "stream":
		id := r.FormValue("id")
		if id == "" {
			h.writeError(w, format, 10, "Required parameter is missing: id")
			return
		}
		// StreamTrack automatically honors format & maxBitRate query/form params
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
	case "getStarred2":
		h.handleGetStarred2(w, user.Username, format)
	case "getPlaylists":
		h.handleGetPlaylists(w, user.Username, format)
	case "getPlaylist":
		h.handleGetPlaylist(w, r, format)
	case "createPlaylist":
		h.handleCreatePlaylist(w, r, format)
	case "updatePlaylist":
		h.handleUpdatePlaylist(w, r, format)
	case "deletePlaylist":
		h.handleDeletePlaylist(w, r, format)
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

func (h *Handler) handleGetAlbumList2(w http.ResponseWriter, r *http.Request, format string) {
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
	}
	if offset >= len(albums) {
		albums = []model.Album{}
	} else {
		albums = albums[offset:]
		if size < len(albums) {
			albums = albums[:size]
		}
	}

	if format == "json" {
		list := make([]map[string]any, 0, len(albums))
		for _, al := range albums {
			list = append(list, albumToMap(al))
		}
		h.writeJSON(w, map[string]any{
			"albumList2": map[string]any{"album": list},
		})
		return
	}
	xAlbums := make([]xmlAlbum, 0, len(albums))
	for _, al := range albums {
		xAlbums = append(xAlbums, toXMLAlbum(al))
	}
	type albumList2XML struct {
		Album []xmlAlbum `xml:"album"`
	}
	h.writeXML(w, struct {
		XMLName       xml.Name      `xml:"subsonic-response"`
		Xmlns         string        `xml:"xmlns,attr"`
		Status        string        `xml:"status,attr"`
		Version       string        `xml:"version,attr"`
		Type          string        `xml:"type,attr"`
		ServerVersion string        `xml:"serverVersion,attr"`
		OpenSubsonic  bool          `xml:"openSubsonic,attr"`
		AlbumList2    albumList2XML `xml:"albumList2"`
	}{
		Xmlns:         subsonicNS,
		Status:        "ok",
		Version:       subsonicVersion,
		Type:          serverType,
		ServerVersion: h.Cfg.Version,
		OpenSubsonic:  true,
		AlbumList2:    albumList2XML{Album: xAlbums},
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
	artistCount := parseCount(r.FormValue("artistCount"), 20)
	albumCount := parseCount(r.FormValue("albumCount"), 20)
	songCount := parseCount(r.FormValue("songCount"), 20)

	artists := h.Store.ListArtists(query)
	if len(artists) > artistCount {
		artists = artists[:artistCount]
	}
	albums := h.Store.ListAlbums(query, "", "name")
	if len(albums) > albumCount {
		albums = albums[:albumCount]
	}
	tracks := h.Store.ListTracks(model.TrackQuery{
		Query: query,
		Limit: songCount,
	})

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

func (h *Handler) handleGetStarred2(w http.ResponseWriter, username, format string) {
	tracks := h.Store.ListStarredTracks(username)
	if format == "json" {
		songs := make([]map[string]any, 0, len(tracks))
		for _, tr := range tracks {
			songs = append(songs, songToMap(tr))
		}
		h.writeJSON(w, map[string]any{
			"starred2": map[string]any{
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
	type starred2XML struct {
		Song []xmlSong `xml:"song"`
	}
	h.writeXML(w, struct {
		XMLName       xml.Name    `xml:"subsonic-response"`
		Xmlns         string      `xml:"xmlns,attr"`
		Status        string      `xml:"status,attr"`
		Version       string      `xml:"version,attr"`
		Type          string      `xml:"type,attr"`
		ServerVersion string      `xml:"serverVersion,attr"`
		OpenSubsonic  bool        `xml:"openSubsonic,attr"`
		Starred2      starred2XML `xml:"starred2"`
	}{
		Xmlns:         subsonicNS,
		Status:        "ok",
		Version:       subsonicVersion,
		Type:          serverType,
		ServerVersion: h.Cfg.Version,
		OpenSubsonic:  true,
		Starred2:      starred2XML{Song: xSongs},
	})
}

// --- Playlists ---

func (h *Handler) handleGetPlaylists(w http.ResponseWriter, username, format string) {
	pls := h.Store.ListPlaylists()
	if format == "json" {
		list := make([]map[string]any, 0, len(pls))
		for _, pl := range pls {
			list = append(list, playlistToMap(pl, username))
		}
		h.writeJSON(w, map[string]any{
			"playlists": map[string]any{"playlist": list},
		})
		return
	}
	xPls := make([]xmlPlaylist, 0, len(pls))
	for _, pl := range pls {
		xPls = append(xPls, toXMLPlaylist(pl, username))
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

func (h *Handler) handleGetPlaylist(w http.ResponseWriter, r *http.Request, format string) {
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
		m := playlistToMap(pl, h.Cfg.AdminUser)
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
			xmlPlaylist: toXMLPlaylist(pl, h.Cfg.AdminUser),
			Entry:       xEntries,
		},
	})
}

func (h *Handler) handleCreatePlaylist(w http.ResponseWriter, r *http.Request, format string) {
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
		h.writeJSON(w, map[string]any{"playlist": playlistToMap(pl, h.Cfg.AdminUser)})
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
		Playlist:      toXMLPlaylist(pl, h.Cfg.AdminUser),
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
