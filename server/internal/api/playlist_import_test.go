package api

import "testing"

func TestParseCSVPlaylistEntries(t *testing.T) {
	spotifyCSV := "Track URI,Track Name,Artist Name(s),Album Name,Duration (ms)\n" +
		"spotify:track:1,晴天,周杰伦,叶惠美,269000\n" +
		"spotify:track:2,Burn it Down,AWOLNATION,Megalithic Symphony,208000\n"
	got := parseCSVPlaylistEntries(spotifyCSV)
	if len(got) != 2 {
		t.Fatalf("expected 2 CSV tracks, got %d", len(got))
	}
	if got[0].Title != "晴天" || got[0].Artist != "周杰伦" || got[0].Album != "叶惠美" || got[0].Duration != 269 {
		t.Fatalf("unexpected row 0: %+v", got[0])
	}

	appleTSV := "名称\t艺人\t专辑\t时长\n成都\t赵雷\t无法长大\t328\n"
	gotApple := parseCSVPlaylistEntries(appleTSV)
	if len(gotApple) != 1 || gotApple[0].Title != "成都" || gotApple[0].Artist != "赵雷" {
		t.Fatalf("unexpected Apple TSV: %+v", gotApple)
	}
}

func TestParsePlainTextPlaylistEntries(t *testing.T) {
	txt := "1. 晴天 - 周杰伦\n2. 灰色轨迹 - BEYOND\n仅歌名\n"
	got := parsePlainTextPlaylistEntries(txt, false)
	if len(got) != 3 {
		t.Fatalf("expected 3 tracks, got %d", len(got))
	}
	if got[0].Title != "晴天" || got[0].Artist != "周杰伦" {
		t.Fatalf("unexpected row 0: %+v", got[0])
	}
	if got[2].Title != "仅歌名" || got[2].Artist != "" {
		t.Fatalf("unexpected row 2: %+v", got[2])
	}
}

func TestParseSpotifyEmbedHTML(t *testing.T) {
	html := `<html><body><script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"state":{"data":{"entity":{"name":"My Mix","subtitle":"Spotify","trackList":[{"title":"Numb","subtitle":"Linkin Park","duration":185000}]}}}}}}</script></body></html>`
	pl, err := parseSpotifyEmbedHTML(html)
	if err != nil {
		t.Fatalf("parseSpotifyEmbedHTML error: %v", err)
	}
	if pl.Name != "My Mix" || len(pl.Tracks) != 1 || pl.Tracks[0].Title != "Numb" || pl.Tracks[0].Duration != 185 {
		t.Fatalf("unexpected Spotify playlist: %+v", pl)
	}
}

func TestParseAppleMusicHTML(t *testing.T) {
	html := `<html><head><title>华语精选 - Apple Music</title><script id="serialized-server-data" type="application/json">[{"data":{"items":[{"title":"山丘","artistName":"李宗盛","duration":410000,"tertiaryLinks":[{"title":"山丘"}]}]}}]</script></head></html>`
	pl, err := parseAppleMusicHTML(html)
	if err != nil {
		t.Fatalf("parseAppleMusicHTML error: %v", err)
	}
	if pl.Name != "华语精选" || len(pl.Tracks) != 1 || pl.Tracks[0].Title != "山丘" || pl.Tracks[0].Album != "山丘" || pl.Tracks[0].Duration != 410 {
		t.Fatalf("unexpected Apple playlist: %+v", pl)
	}
}
