package scanner

import (
	"net/url"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"openmusic/server/internal/model"
)

var discSubdirRe = regexp.MustCompile(`(?i)^(?:cd|disc|disk)[\s._-]*\d+$`)

func isCompilationAlbumArtist(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", "various artists", "various", "va", "v.a.", "群星", "合辑", "合集", "原声带", "soundtrack", "ost":
		return true
	default:
		return false
	}
}

func trackParentDirKey(loc string) string {
	loc = strings.TrimSpace(loc)
	if loc == "" {
		return ""
	}
	var dir string
	if strings.HasPrefix(loc, "http://") || strings.HasPrefix(loc, "https://") {
		if u, err := url.Parse(loc); err == nil {
			p := path.Dir(u.Path)
			if discSubdirRe.MatchString(path.Base(p)) {
				p = path.Dir(p)
			}
			dir = strings.ToLower(u.Host) + "|" + p
		}
	}
	if dir == "" {
		p := filepath.ToSlash(filepath.Dir(loc))
		if discSubdirRe.MatchString(path.Base(p)) {
			p = path.Dir(p)
		}
		dir = p
	}
	return strings.ToLower(strings.TrimRight(dir, "/"))
}

// ConsolidateCompilationAlbums unifies multi-artist albums (such as OSTs and
// compilations that omit ALBUMARTIST) within the same directory so they appear
// as a single album under "Various Artists" instead of N one-track albums.
func ConsolidateCompilationAlbums(tracks []model.Track) {
	if len(tracks) < 2 {
		return
	}
	type group struct {
		albumKey string
		indices  []int
	}
	groups := make(map[string]*group)
	for i := range tracks {
		album := strings.TrimSpace(tracks[i].Album)
		if album == "" {
			continue
		}
		albumKey := strings.ToLower(album)
		dirKey := trackParentDirKey(tracks[i].Location)
		gKey := dirKey + "\x00" + albumKey
		g, ok := groups[gKey]
		if !ok {
			g = &group{albumKey: albumKey}
			groups[gKey] = g
		}
		g.indices = append(g.indices, i)
	}

	for _, g := range groups {
		if len(g.indices) < 2 {
			continue
		}
		artists := make(map[string]struct{})
		explicitNonComp := false
		for _, idx := range g.indices {
			tr := tracks[idx]
			if !isCompilationAlbumArtist(tr.AlbumArtist) {
				explicitNonComp = true
				break
			}
			a := strings.ToLower(strings.TrimSpace(tr.Artist))
			if a != "" && a != "unknown artist" {
				artists[a] = struct{}{}
			}
		}
		if explicitNonComp || len(artists) < 2 {
			continue
		}
		unifiedID := StableID("al", "various|"+g.albumKey)
		for _, idx := range g.indices {
			tracks[idx].AlbumID = unifiedID
			if strings.TrimSpace(tracks[idx].AlbumArtist) == "" {
				tracks[idx].AlbumArtist = "Various Artists"
			}
		}
	}
}
