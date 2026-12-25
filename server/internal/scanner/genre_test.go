package scanner

import "testing"

func TestNormalizeGenreStandardMappings(t *testing.T) {
	cases := []struct {
		in   string
		want string
		sub  string
	}{
		{"Mandopop", "华语流行", "MANDOPOP"},
		{"C-Pop", "华语流行", "MANDOPOP"},
		{"Chinese", "华语流行", "MANDOPOP"},
		{"华语", "华语流行", "MANDOPOP"},
		{"Cantopop", "粤语流行", "CANTOPOP"},
		{"粤语", "粤语流行", "CANTOPOP"},
		{"Pop", "流行", "POP"},
		{"Indie Pop", "流行", "POP"},
		{"Synthpop", "流行", "POP"},
		{"K-Pop", "韩语流行", "K-POP"},
		{"Korean Pop", "韩语流行", "K-POP"},
		{"J-Pop", "日语流行", "J-POP"},
		{"Rock", "摇滚", "ROCK"},
		{"Hard Rock", "摇滚", "ROCK"},
		{"Classic Rock", "摇滚", "ROCK"},
		{"Punk", "摇滚", "ROCK"},
		{"Metal", "摇滚", "ROCK"},
		{"Alternative", "另类 / 独立", "ALTERNATIVE"},
		{"Indie Rock", "另类 / 独立", "ALTERNATIVE"},
		{"Electronic", "电子", "ELECTRONIC"},
		{"Ambient", "电子", "ELECTRONIC"},
		{"Synthwave", "电子", "ELECTRONIC"},
		{"Dance", "舞曲", "DANCE"},
		{"Disco", "舞曲", "DANCE"},
		{"Hip-Hop/Rap", "说唱", "HIP-HOP"},
		{"Rap", "说唱", "HIP-HOP"},
		{"R&B/Soul", "R&B / 灵魂", "R&B / SOUL"},
		{"Funk", "R&B / 灵魂", "R&B / SOUL"},
		{"Folk", "民谣", "FOLK"},
		{"Singer/Songwriter", "民谣", "FOLK"},
		{"Acoustic", "民谣", "FOLK"},
		{"Soundtrack", "影视原声", "SOUNDTRACK"},
		{"Original Score", "影视原声", "SOUNDTRACK"},
		{"OST", "影视原声", "SOUNDTRACK"},
		{"Anime", "动漫 / ACG", "ANIME / ACG"},
		{"ACG", "动漫 / ACG", "ANIME / ACG"},
		{"Classical", "古典 / 纯音乐", "CLASSICAL"},
		{"Instrumental", "古典 / 纯音乐", "CLASSICAL"},
		{"Jazz", "爵士 / 蓝调", "JAZZ / BLUES"},
		{"Blues", "爵士 / 蓝调", "JAZZ / BLUES"},
		{"Country", "乡村", "COUNTRY"},
		{"World", "传统 / 世界音乐", "WORLD"},
		{"昆曲", "传统 / 世界音乐", "WORLD"},
		{"国风", "传统 / 世界音乐", "WORLD"},
		// ID3v1 numeric codes
		{"(17)", "摇滚", "ROCK"},
		{"17", "摇滚", "ROCK"},
		{"(13)", "流行", "POP"},
		{"13", "流行", "POP"},
		{"(17)Rock", "摇滚", "ROCK"},
		{"(32)", "古典 / 纯音乐", "CLASSICAL"},
		{"(145)", "动漫 / ACG", "ANIME / ACG"},
		// Multi-valued tags
		{"Pop; Mandopop", "华语流行", "MANDOPOP"},
		{"Rock/Alternative", "摇滚", "ROCK"},
	}

	for _, tc := range cases {
		got := NormalizeGenre(tc.in)
		if got != tc.want {
			t.Errorf("NormalizeGenre(%q) = %q, want %q", tc.in, got, tc.want)
		}
		if IsDirtyGenre(tc.in) {
			t.Errorf("IsDirtyGenre(%q) = true, want false", tc.in)
		}
		if sub := GenreSubLabel(got); sub != tc.sub {
			t.Errorf("GenreSubLabel(%q) = %q, want %q", got, sub, tc.sub)
		}
	}
}

func TestIsDirtyGenreAndRejection(t *testing.T) {
	dirty := []string{
		"",
		"   ",
		"kuwo",
		"KUWO",
		"kugou",
		"qqmusic",
		"qq音乐",
		"netease",
		"网易云音乐",
		"migu",
		"咪咕",
		"spotify",
		"Apple Music",
		"bilibili",
		"youtube",
		"flac",
		"mp3",
		"unknown",
		"Other",
		"(12)",
		"12",
		"none",
		"default",
		"music",
		"audio",
		"track",
		"123456",
		"---",
		"???",
		"https://www.kuwo.cn/play",
		"www.example.com",
		"免费试听音乐下载",
		"这是一个超级超级超级超级超级超级超级超级超级超级超级超级超级超级超级超级超级超级超级长且无效的流派标签文本",
	}

	for _, raw := range dirty {
		if !IsDirtyGenre(raw) {
			t.Errorf("IsDirtyGenre(%q) = false, want true", raw)
		}
		if got := NormalizeGenre(raw); got != "" {
			t.Errorf("NormalizeGenre(%q) = %q, want empty", raw, got)
		}
	}
}

func TestID3v2TCONDecodesNumericGenre(t *testing.T) {
	// Build a minimal ID3v2.3 TCON frame payload: encoding=3 (UTF-8) + "(17)"
	payload := append([]byte{3}, []byte("(17)")...)
	frame := make([]byte, 0, 10+len(payload))
	frame = append(frame, []byte("TCON")...)
	frame = append(frame, 0, 0, 0, byte(len(payload)))
	frame = append(frame, 0, 0) // flags
	frame = append(frame, payload...)

	meta := parseID3v2Frames(frame, 3)
	if meta.Genre != "Rock" {
		t.Fatalf("parseID3v2Frames TCON (17) = %q, want Rock", meta.Genre)
	}
	if norm := NormalizeGenre(meta.Genre); norm != "摇滚" {
		t.Fatalf("NormalizeGenre(%q) = %q, want 摇滚", meta.Genre, norm)
	}
}
