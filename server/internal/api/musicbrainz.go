package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const musicBrainzUserAgent = "Auralis/1.5.0 (https://github.com/fanhuadesenlinnn/Auralis)"

var (
	musicBrainzAPIBase  = "https://musicbrainz.org"
	coverArtArchiveBase = "https://coverartarchive.org"
	mbMinInterval       = time.Second

	mbRateMu      sync.Mutex
	mbLastRequest time.Time
)

func waitMusicBrainzRateLimit(ctx context.Context) error {
	mbRateMu.Lock()
	minGap := mbMinInterval
	if minGap <= 0 {
		mbLastRequest = time.Now()
		mbRateMu.Unlock()
		return nil
	}
	now := time.Now()
	waitDur := time.Duration(0)
	if !mbLastRequest.IsZero() {
		elapsed := now.Sub(mbLastRequest)
		if elapsed < minGap {
			waitDur = minGap - elapsed
		}
	}
	mbLastRequest = now.Add(waitDur)
	mbRateMu.Unlock()

	if waitDur <= 0 {
		return nil
	}
	timer := time.NewTimer(waitDur)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

type mbRecordingSearchResponse struct {
	Recordings []mbRecording `json:"recordings"`
}

type mbRecording struct {
	ID           string `json:"id"`
	Score        int    `json:"score"`
	Title        string `json:"title"`
	ArtistCredit []struct {
		Name   string `json:"name"`
		Artist struct {
			Name string `json:"name"`
		} `json:"artist"`
	} `json:"artist-credit"`
	Releases []mbRelease `json:"releases"`
}

type mbRelease struct {
	ID           string `json:"id"`
	Title        string `json:"title"`
	Status       string `json:"status"`
	ReleaseGroup struct {
		PrimaryType    string   `json:"primary-type"`
		SecondaryTypes []string `json:"secondary-types"`
	} `json:"release-group"`
}

var mbLuceneEscaper = strings.NewReplacer(
	`\`, `\\`,
	`"`, `\"`,
	`+`, `\+`,
	`-`, `\-`,
	`&`, `\&`,
	`|`, `\|`,
	`!`, `\!`,
	`(`, `\(`,
	`)`, `\)`,
	`{`, `\{`,
	`}`, `\}`,
	`[`, `\[`,
	`]`, `\]`,
	`^`, `\^`,
	`~`, `\~`,
	`*`, `\*`,
	`?`, `\?`,
	`:`, `\:`,
	`/`, `\/`,
)

func buildMusicBrainzRecordingQuery(title, artist string) string {
	title = strings.TrimSpace(title)
	artist = strings.TrimSpace(artist)
	if title == "" {
		return ""
	}
	q := fmt.Sprintf(`recording:"%s"`, mbLuceneEscaper.Replace(title))
	if artist != "" && !strings.EqualFold(artist, "unknown artist") {
		q += fmt.Sprintf(` AND artist:"%s"`, mbLuceneEscaper.Replace(artist))
	}
	return q
}

// lookupMusicBrainzCover queries MusicBrainz recordings and returns a 500px Cover Art Archive
// front cover URL for the highest-scoring matching release.
func lookupMusicBrainzCover(ctx context.Context, client *http.Client, title, artist, album string) (coverURL string, albumName string, ok bool) {
	lucene := buildMusicBrainzRecordingQuery(title, artist)
	if lucene == "" {
		return "", "", false
	}
	if err := waitMusicBrainzRateLimit(ctx); err != nil {
		return "", "", false
	}
	if client == nil {
		client = &http.Client{Timeout: 8 * time.Second}
	}

	endpoint := fmt.Sprintf("%s/ws/2/recording/?query=%s&fmt=json&limit=5",
		strings.TrimRight(musicBrainzAPIBase, "/"), url.QueryEscape(lucene))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", "", false
	}
	req.Header.Set("User-Agent", musicBrainzUserAgent)
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return "", "", false
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", "", false
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1*1024*1024))
	if err != nil {
		return "", "", false
	}
	var parsed mbRecordingSearchResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return "", "", false
	}
	releaseID, releaseTitle, found := pickBestMusicBrainzRelease(parsed.Recordings, title, artist, album)
	if !found {
		return "", "", false
	}
	return fmt.Sprintf("%s/release/%s/front-500", strings.TrimRight(coverArtArchiveBase, "/"), url.PathEscape(releaseID)), releaseTitle, true
}

func pickBestMusicBrainzRelease(recordings []mbRecording, wantTitle, wantArtist, wantAlbum string) (releaseID, releaseTitle string, ok bool) {
	wantAlbumClean := strings.TrimSpace(wantAlbum)
	bestScore := -1.0

	for _, rec := range recordings {
		if rec.Score < 70 || len(rec.Releases) == 0 {
			continue
		}
		var artists []string
		for _, ac := range rec.ArtistCredit {
			name := strings.TrimSpace(ac.Name)
			if name == "" {
				name = strings.TrimSpace(ac.Artist.Name)
			}
			if name != "" {
				artists = append(artists, name)
			}
		}
		candArtist := strings.Join(artists, " / ")

		for _, rel := range rec.Releases {
			id := strings.TrimSpace(rel.ID)
			if id == "" {
				continue
			}
			sc := float64(rec.Score) / 100.0
			if wantTitle != "" && rec.Title != "" {
				tSim := lxTextSim(splitTitleAndIntent(wantTitle).CoreTitle, splitTitleAndIntent(rec.Title).CoreTitle)
				if tSim < 0.50 {
					continue
				}
				sc += tSim * 0.4
			}
			if strings.TrimSpace(wantArtist) != "" && !strings.EqualFold(strings.TrimSpace(wantArtist), "unknown artist") && candArtist != "" {
				aSim := artistListSimV2(wantArtist, candArtist)
				if aSim < 0.40 {
					continue
				}
				sc += aSim * 0.3
			}
			if strings.EqualFold(rel.Status, "Official") {
				sc += 0.15
			}
			switch strings.ToLower(rel.ReleaseGroup.PrimaryType) {
			case "album":
				sc += 0.12
			case "single", "ep":
				sc += 0.08
			}
			isCompilation := false
			for _, st := range rel.ReleaseGroup.SecondaryTypes {
				if strings.EqualFold(st, "Compilation") || strings.EqualFold(st, "DJ-mix") {
					isCompilation = true
					break
				}
			}
			if isCompilation {
				sc -= 0.18
			}
			if wantAlbumClean != "" && strings.TrimSpace(rel.Title) != "" {
				alSim := lxTextSim(wantAlbumClean, rel.Title)
				if alSim >= 0.70 {
					sc += 0.25
				} else if alSim >= 0.45 {
					sc += 0.10
				}
			}
			if sc > bestScore {
				bestScore = sc
				releaseID = id
				releaseTitle = strings.TrimSpace(rel.Title)
			}
		}
	}
	return releaseID, releaseTitle, releaseID != ""
}
