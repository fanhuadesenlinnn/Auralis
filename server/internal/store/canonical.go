package store

import (
	"crypto/sha1"
	"encoding/hex"
	"strings"

	"openmusic/server/internal/model"
)

// CanonicalTrackKey computes a source-agnostic identity key from normalized
// artist and title so user favorites, playlists, and history can automatically
// rebind across local/WebDAV/online source changes.
func CanonicalTrackKey(artist, title string) string {
	nt := NormalizeSearchText(title)
	if nt == "" {
		return ""
	}
	na := NormalizeSearchText(artist)
	if na == "unknown artist" {
		na = ""
	}
	return na + "|" + nt
}

// SnapshotFromTrack captures a lightweight metadata snapshot from an indexed track.
func SnapshotFromTrack(tr model.Track) model.TrackSnapshot {
	key := tr.CanonicalKey
	if key == "" {
		key = CanonicalTrackKey(tr.Artist, tr.Title)
	}
	return model.TrackSnapshot{
		TrackID:      tr.ID,
		CanonicalKey: key,
		Title:        strings.TrimSpace(tr.Title),
		Artist:       strings.TrimSpace(tr.Artist),
		Album:        strings.TrimSpace(tr.Album),
		Duration:     tr.Duration,
		CoverURL:     strings.TrimSpace(tr.CoverURL),
		SourceType:   string(tr.SourceType),
	}
}

// NormalizeSnapshot ensures CanonicalKey and TrackID are populated consistently.
func NormalizeSnapshot(snap model.TrackSnapshot) model.TrackSnapshot {
	snap.TrackID = strings.TrimSpace(snap.TrackID)
	snap.Title = strings.TrimSpace(snap.Title)
	snap.Artist = strings.TrimSpace(snap.Artist)
	snap.Album = strings.TrimSpace(snap.Album)
	snap.CoverURL = strings.TrimSpace(snap.CoverURL)
	if snap.CanonicalKey == "" {
		snap.CanonicalKey = CanonicalTrackKey(snap.Artist, snap.Title)
	}
	if snap.TrackID == "" && snap.CanonicalKey != "" {
		sum := sha1.Sum([]byte("snap:" + snap.CanonicalKey))
		snap.TrackID = "snap-" + hex.EncodeToString(sum[:8])
	}
	return snap
}

// PickBestTrack chooses the highest-quality active track among canonical-key matches,
// preferring lossless codecs, then higher bitrate, then closer duration.
func PickBestTrack(candidates []model.Track, targetDuration int) (model.Track, bool) {
	if len(candidates) == 0 {
		return model.Track{}, false
	}
	best := candidates[0]
	for _, cand := range candidates[1:] {
		if isBetterTrackCandidate(cand, best, targetDuration) {
			best = cand
		}
	}
	return best, true
}

func isBetterTrackCandidate(a, b model.Track, targetDuration int) bool {
	aLossless := IsLosslessTrack(a)
	bLossless := IsLosslessTrack(b)
	if aLossless != bLossless {
		return aLossless
	}
	if a.BitRate != b.BitRate {
		return a.BitRate > b.BitRate
	}
	if targetDuration > 0 && a.Duration > 0 && b.Duration > 0 {
		da := absInt(a.Duration - targetDuration)
		db := absInt(b.Duration - targetDuration)
		if da != db {
			return da < db
		}
	}
	return a.ID < b.ID
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// SyntheticTrackFromSnapshot constructs a read-only placeholder Track when the
// original source/file is gone and no active local/WebDAV track matches yet.
func SyntheticTrackFromSnapshot(snap model.TrackSnapshot) model.Track {
	snap = NormalizeSnapshot(snap)
	title := snap.Title
	if title == "" {
		title = "离线曲目"
	}
	artist := snap.Artist
	if artist == "" {
		artist = "未知艺人"
	}
	album := snap.Album
	if album == "" {
		album = "已移除音源"
	}
	return model.Track{
		ID:           snap.TrackID,
		Title:        title,
		Artist:       artist,
		Album:        album,
		Duration:     snap.Duration,
		SourceType:   model.SourceOnline,
		CoverURL:     snap.CoverURL,
		HasCover:     snap.CoverURL != "",
		CanonicalKey: snap.CanonicalKey,
		Unavailable:  true,
	}
}
