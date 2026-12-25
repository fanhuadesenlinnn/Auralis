package scanner

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

// Standard Chinese genre canonical labels (~18 clean categories).
const (
	GenreMandopop    = "华语流行"
	GenreCantopop    = "粤语流行"
	GenrePop         = "流行"
	GenreKPop        = "韩语流行"
	GenreJPop        = "日语流行"
	GenreRock        = "摇滚"
	GenreAlternative = "另类 / 独立"
	GenreElectronic  = "电子"
	GenreDance       = "舞曲"
	GenreHipHop      = "说唱"
	GenreRnBSoul     = "R&B / 灵魂"
	GenreFolk        = "民谣"
	GenreSoundtrack  = "影视原声"
	GenreAnime       = "动漫 / ACG"
	GenreClassical   = "古典 / 纯音乐"
	GenreJazzBlues   = "爵士 / 蓝调"
	GenreCountry     = "乡村"
	GenreWorld       = "传统 / 世界音乐"
)

var genreSubLabels = map[string]string{
	GenreMandopop:    "MANDOPOP",
	GenreCantopop:    "CANTOPOP",
	GenrePop:         "POP",
	GenreKPop:        "K-POP",
	GenreJPop:        "J-POP",
	GenreRock:        "ROCK",
	GenreAlternative: "ALTERNATIVE",
	GenreElectronic:  "ELECTRONIC",
	GenreDance:       "DANCE",
	GenreHipHop:      "HIP-HOP",
	GenreRnBSoul:     "R&B / SOUL",
	GenreFolk:        "FOLK",
	GenreSoundtrack:  "SOUNDTRACK",
	GenreAnime:       "ANIME / ACG",
	GenreClassical:   "CLASSICAL",
	GenreJazzBlues:   "JAZZ / BLUES",
	GenreCountry:     "COUNTRY",
	GenreWorld:       "WORLD",
}

// GenreSubLabel returns the uppercase English display subtitle for a canonical Chinese genre.
func GenreSubLabel(zhGenre string) string {
	zhGenre = strings.TrimSpace(zhGenre)
	if sub, ok := genreSubLabels[zhGenre]; ok {
		return sub
	}
	if norm := NormalizeGenre(zhGenre); norm != "" {
		if sub, ok := genreSubLabels[norm]; ok {
			return sub
		}
	}
	return ""
}

// Standard ID3v1 + Winamp numeric genre table (0..191).
var id3v1Genres = map[int]string{
	0:   "Blues",
	1:   "Classic Rock",
	2:   "Country",
	3:   "Dance",
	4:   "Disco",
	5:   "Funk",
	6:   "Grunge",
	7:   "Hip-Hop",
	8:   "Jazz",
	9:   "Metal",
	10:  "New Age",
	11:  "Oldies",
	12:  "Other",
	13:  "Pop",
	14:  "R&B",
	15:  "Rap",
	16:  "Reggae",
	17:  "Rock",
	18:  "Techno",
	19:  "Industrial",
	20:  "Alternative",
	21:  "Ska",
	22:  "Death Metal",
	23:  "Pranks",
	24:  "Soundtrack",
	25:  "Euro-Techno",
	26:  "Ambient",
	27:  "Trip-Hop",
	28:  "Vocal",
	29:  "Jazz+Funk",
	30:  "Fusion",
	31:  "Trance",
	32:  "Classical",
	33:  "Instrumental",
	34:  "Acid",
	35:  "House",
	36:  "Game",
	37:  "Sound Clip",
	38:  "Gospel",
	39:  "Noise",
	40:  "Alternative Rock",
	41:  "Bass",
	42:  "Soul",
	43:  "Punk",
	44:  "Space",
	45:  "Meditative",
	46:  "Instrumental Pop",
	47:  "Instrumental Rock",
	48:  "Ethnic",
	49:  "Gothic",
	50:  "Darkwave",
	51:  "Techno-Industrial",
	52:  "Electronic",
	53:  "Pop-Folk",
	54:  "Eurodance",
	55:  "Dream",
	56:  "Southern Rock",
	57:  "Comedy",
	58:  "Cult",
	59:  "Gangsta",
	60:  "Top 40",
	61:  "Christian Rap",
	62:  "Pop/Funk",
	63:  "Jungle",
	64:  "Native American",
	65:  "Cabaret",
	66:  "New Wave",
	67:  "Psychedelic",
	68:  "Rave",
	69:  "Showtunes",
	70:  "Trailer",
	71:  "Lo-Fi",
	72:  "Tribal",
	73:  "Acid Punk",
	74:  "Acid Jazz",
	75:  "Polka",
	76:  "Retro",
	77:  "Musical",
	78:  "Rock & Roll",
	79:  "Hard Rock",
	80:  "Folk",
	81:  "Folk-Rock",
	82:  "National Folk",
	83:  "Swing",
	84:  "Fast Fusion",
	85:  "Bebop",
	86:  "Latin",
	87:  "Revival",
	88:  "Celtic",
	89:  "Bluegrass",
	90:  "Avantgarde",
	91:  "Gothic Rock",
	92:  "Progressive Rock",
	93:  "Psychedelic Rock",
	94:  "Symphonic Rock",
	95:  "Slow Rock",
	96:  "Big Band",
	97:  "Chorus",
	98:  "Easy Listening",
	99:  "Acoustic",
	100: "Humour",
	101: "Speech",
	102: "Chanson",
	103: "Opera",
	104: "Chamber Music",
	105: "Sonata",
	106: "Symphony",
	107: "Booty Bass",
	108: "Primus",
	109: "Porn Groove",
	110: "Satire",
	111: "Slow Jam",
	112: "Club",
	113: "Tango",
	114: "Samba",
	115: "Folklore",
	116: "Ballad",
	117: "Power Ballad",
	118: "Rhythmic Soul",
	119: "Freestyle",
	120: "Duet",
	121: "Punk Rock",
	122: "Drum Solo",
	123: "A Cappella",
	124: "Euro-House",
	125: "Dance Hall",
	126: "Goa",
	127: "Drum & Bass",
	128: "Club-House",
	129: "Hardcore",
	130: "Terror",
	131: "Indie",
	132: "BritPop",
	133: "Negerpunk",
	134: "Polsk Punk",
	135: "Beat",
	136: "Christian Gangsta Rap",
	137: "Heavy Metal",
	138: "Black Metal",
	139: "Crossover",
	140: "Contemporary Christian",
	141: "Christian Rock",
	142: "Merengue",
	143: "Salsa",
	144: "Thrash Metal",
	145: "Anime",
	146: "JPop",
	147: "Synthpop",
	148: "Abstract",
	149: "Art Rock",
	150: "Baroque",
	151: "Bhangra",
	152: "Big Beat",
	153: "Breakbeat",
	154: "Chillout",
	155: "Downtempo",
	156: "Dub",
	157: "EBM",
	158: "Eclectic",
	159: "Electro",
	160: "Electroclash",
	161: "Emo",
	162: "Experimental",
	163: "Garage",
	164: "Global",
	165: "IDM",
	166: "Illbient",
	167: "Industro-Goth",
	168: "Jam Band",
	169: "Krautrock",
	170: "Leftfield",
	171: "Lounge",
	172: "Math Rock",
	173: "New Romantic",
	174: "Nu-Breakz",
	175: "Post-Punk",
	176: "Post-Rock",
	177: "Psytrance",
	178: "Shoegaze",
	179: "Space Rock",
	180: "Trop Rock",
	181: "World Music",
	182: "Neoclassical",
	183: "Audiobook",
	184: "Audio Theatre",
	185: "Neue Deutsche Welle",
	186: "Podcast",
	187: "Indie Rock",
	188: "G-Funk",
	189: "Dubstep",
	190: "Garage Rock",
	191: "Psybient",
}

var id3v1ParenRe = regexp.MustCompile(`^\((\d{1,3})\)\s*(.*)$`)

// DecodeID3v1Genre resolves ID3v1 numeric genre tags such as "(17)", "17", or "(13)Pop".
// Returns the decoded genre name and true if an ID3v1 numeric code was matched.
func DecodeID3v1Genre(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", false
	}
	if m := id3v1ParenRe.FindStringSubmatch(s); m != nil {
		code, err := strconv.Atoi(m[1])
		if err != nil {
			return "", false
		}
		tail := strings.TrimSpace(m[2])
		if tail != "" && !strings.HasPrefix(tail, "(") {
			return tail, true
		}
		if name, ok := id3v1Genres[code]; ok {
			return name, true
		}
		return "", false
	}
	// Bare numeric ID3v1 code (e.g. "17", "13")
	allDigits := true
	for _, r := range s {
		if r < '0' || r > '9' {
			allDigits = false
			break
		}
	}
	if allDigits && len(s) <= 3 {
		if code, err := strconv.Atoi(s); err == nil {
			if name, ok := id3v1Genres[code]; ok {
				return name, true
			}
		}
	}
	return "", false
}

var dirtyExactSet = map[string]struct{}{
	"kuwo":           {},
	"酷我":             {},
	"酷我音乐":           {},
	"kugou":          {},
	"酷狗":             {},
	"酷狗音乐":           {},
	"qqmusic":        {},
	"qq music":       {},
	"qq音乐":           {},
	"netease":        {},
	"cloudmusic":     {},
	"网易云":            {},
	"网易云音乐":          {},
	"migu":           {},
	"咪咕":             {},
	"咪咕音乐":           {},
	"spotify":        {},
	"apple music":    {},
	"applemusic":     {},
	"itunes":         {},
	"bilibili":       {},
	"b站":             {},
	"youtube":        {},
	"youtube music":  {},
	"yt-dlp":         {},
	"ytdlp":          {},
	"soundcloud":     {},
	"tidal":          {},
	"deezer":         {},
	"amazon music":   {},
	"joox":           {},
	"kkbox":          {},
	"xiami":          {},
	"虾米":             {},
	"虾米音乐":           {},
	"千千静听":           {},
	"千千音乐":           {},
	"百度音乐":           {},
	"flac":           {},
	"mp3":            {},
	"m4a":            {},
	"aac":            {},
	"wav":            {},
	"ogg":            {},
	"opus":           {},
	"ape":            {},
	"alac":           {},
	"dsd":            {},
	"lossless":       {},
	"hi-res":         {},
	"hires":          {},
	"sq":             {},
	"hq":             {},
	"320k":           {},
	"unknown":        {},
	"unknown genre":  {},
	"other":          {},
	"others":         {},
	"none":           {},
	"nil":            {},
	"null":           {},
	"n/a":            {},
	"na":             {},
	"default":        {},
	"music":          {},
	"audio":          {},
	"track":          {},
	"song":           {},
	"songs":          {},
	"misc":           {},
	"miscellaneous":  {},
	"general":        {},
	"various":        {},
	"undefined":      {},
	"untitled":       {},
	"unclassified":   {},
	"test":           {},
	"无":              {},
	"未知":             {},
	"其他":             {},
	"其它":             {},
	"默认":             {},
	"音乐":             {},
	"音频":             {},
	"歌曲":             {},
	"未分类":            {},
	"杂项":             {},
	"音乐盒":            {},
}

var dirtySubstrings = []string{
	"http://",
	"https://",
	"www.",
	".com",
	".cn",
	".net",
	".org",
	".io",
	".cc",
	".tv",
	".xyz",
	".top",
	"@",
	"kuwo",
	"kugou",
	"qqmusic",
	"qq音乐",
	"netease",
	"cloudmusic",
	"网易云音乐",
	"咪咕音乐",
	"酷我音乐",
	"酷狗音乐",
	"spotify",
	"apple music",
	"bilibili",
	"youtube",
	"下载",
	"免费试听",
	"官网",
	"公众号",
	"微信",
	"qq群",
	"encoded by",
	"ripped by",
	"converted by",
	"powered by",
	"free mp3",
}

// genreAliasMap maps lowercased, whitespace-normalized genre strings to canonical Chinese genres.
var genreAliasMap = map[string]string{
	// 华语流行
	"华语流行":          GenreMandopop,
	"华语":            GenreMandopop,
	"mandopop":      GenreMandopop,
	"mando-pop":     GenreMandopop,
	"c-pop":         GenreMandopop,
	"cpop":          GenreMandopop,
	"chinese":       GenreMandopop,
	"chinese pop":   GenreMandopop,
	"taiwanese pop": GenreMandopop,
	"国语":            GenreMandopop,
	"国语流行":          GenreMandopop,
	"中文流行":          GenreMandopop,
	"港台流行":          GenreMandopop,
	"内地流行":          GenreMandopop,
	"华语音乐":          GenreMandopop,

	// 粤语流行
	"粤语流行":          GenreCantopop,
	"粤语":            GenreCantopop,
	"cantopop":      GenreCantopop,
	"canto-pop":     GenreCantopop,
	"hk-pop":        GenreCantopop,
	"hong kong pop": GenreCantopop,
	"广东歌":           GenreCantopop,

	// 流行
	"流行":                 GenrePop,
	"流行音乐":               GenrePop,
	"欧美流行":               GenrePop,
	"欧美":                 GenrePop,
	"pop":                GenrePop,
	"indie pop":          GenrePop,
	"teen pop":           GenrePop,
	"synthpop":           GenrePop,
	"synth-pop":          GenrePop,
	"synth pop":          GenrePop,
	"electropop":         GenrePop,
	"electro pop":        GenrePop,
	"dream pop":          GenrePop,
	"art pop":            GenrePop,
	"chamber pop":        GenrePop,
	"baroque pop":        GenrePop,
	"britpop":            GenrePop,
	"europop":            GenrePop,
	"euro-pop":           GenrePop,
	"pop/rock":           GenrePop,
	"pop rock":           GenrePop,
	"pop-rock":           GenrePop,
	"power pop":          GenrePop,
	"adult contemporary": GenrePop,
	"mainstream pop":     GenrePop,
	"vocal":              GenrePop,
	"vocal pop":          GenrePop,
	"ballad":             GenrePop,
	"power ballad":       GenrePop,
	"top 40":             GenrePop,
	"oldies":             GenrePop,
	"instrumental pop":   GenrePop,
	"pop/funk":           GenrePop,
	"a cappella":         GenrePop,

	// 韩语流行
	"韩语流行":       GenreKPop,
	"韩语":         GenreKPop,
	"韩国流行":       GenreKPop,
	"韩流":         GenreKPop,
	"k-pop":      GenreKPop,
	"kpop":       GenreKPop,
	"korean pop": GenreKPop,
	"korean":     GenreKPop,

	// 日语流行
	"日语流行":         GenreJPop,
	"日语":           GenreJPop,
	"日本流行":         GenreJPop,
	"日系流行":         GenreJPop,
	"j-pop":        GenreJPop,
	"jpop":         GenreJPop,
	"japanese pop": GenreJPop,
	"japanese":     GenreJPop,
	"city pop":     GenreJPop,
	"citypop":      GenreJPop,
	"kayokyoku":    GenreJPop,

	// 摇滚
	"摇滚":                GenreRock,
	"摇滚乐":               GenreRock,
	"重金属":               GenreRock,
	"金属":                GenreRock,
	"朋克":                GenreRock,
	"英伦摇滚":              GenreRock,
	"rock":              GenreRock,
	"rock & roll":       GenreRock,
	"rock and roll":     GenreRock,
	"rock 'n' roll":     GenreRock,
	"hard rock":         GenreRock,
	"classic rock":      GenreRock,
	"punk":              GenreRock,
	"punk rock":         GenreRock,
	"pop punk":          GenreRock,
	"metal":             GenreRock,
	"heavy metal":       GenreRock,
	"death metal":       GenreRock,
	"black metal":       GenreRock,
	"thrash metal":      GenreRock,
	"nu metal":          GenreRock,
	"nu-metal":          GenreRock,
	"metalcore":         GenreRock,
	"progressive rock":  GenreRock,
	"prog rock":         GenreRock,
	"psychedelic rock":  GenreRock,
	"psychedelic":       GenreRock,
	"symphonic rock":    GenreRock,
	"gothic rock":       GenreRock,
	"grunge":            GenreRock,
	"garage rock":       GenreRock,
	"garage":            GenreRock,
	"post-rock":         GenreRock,
	"post rock":         GenreRock,
	"post-punk":         GenreRock,
	"post punk":         GenreRock,
	"soft rock":         GenreRock,
	"slow rock":         GenreRock,
	"folk rock":         GenreRock,
	"folk-rock":         GenreRock,
	"blues rock":        GenreRock,
	"glam rock":         GenreRock,
	"arena rock":        GenreRock,
	"southern rock":     GenreRock,
	"stoner rock":       GenreRock,
	"math rock":         GenreRock,
	"space rock":        GenreRock,
	"art rock":          GenreRock,
	"instrumental rock": GenreRock,
	"christian rock":    GenreRock,
	"shoegaze":          GenreRock,
	"emo":               GenreRock,
	"hardcore":          GenreRock,
	"j-rock":            GenreRock,
	"jrock":             GenreRock,
	"c-rock":            GenreRock,

	// 另类 / 独立
	"另类 / 独立":          GenreAlternative,
	"另类/独立":            GenreAlternative,
	"另类":               GenreAlternative,
	"独立":               GenreAlternative,
	"独立音乐":             GenreAlternative,
	"另类摇滚":             GenreAlternative,
	"独立摇滚":             GenreAlternative,
	"alternative":      GenreAlternative,
	"alternative rock": GenreAlternative,
	"alt-rock":         GenreAlternative,
	"alt rock":         GenreAlternative,
	"indie":            GenreAlternative,
	"indie rock":       GenreAlternative,
	"indie folk":       GenreAlternative,
	"college rock":     GenreAlternative,
	"new wave":         GenreAlternative,
	"darkwave":         GenreAlternative,
	"gothic":           GenreAlternative,
	"experimental":     GenreAlternative,

	// 电子
	"电子":                GenreElectronic,
	"电子音乐":              GenreElectronic,
	"电音":                GenreElectronic,
	"氛围":                GenreElectronic,
	"氛围音乐":              GenreElectronic,
	"electronic":        GenreElectronic,
	"electronica":       GenreElectronic,
	"edm":               GenreElectronic,
	"house":             GenreElectronic,
	"deep house":        GenreElectronic,
	"tech house":        GenreElectronic,
	"progressive house": GenreElectronic,
	"electro house":     GenreElectronic,
	"trance":            GenreElectronic,
	"psytrance":         GenreElectronic,
	"techno":            GenreElectronic,
	"euro-techno":       GenreElectronic,
	"ambient":           GenreElectronic,
	"psybient":          GenreElectronic,
	"synthwave":         GenreElectronic,
	"retrowave":         GenreElectronic,
	"vaporwave":         GenreElectronic,
	"chillwave":         GenreElectronic,
	"chillout":          GenreElectronic,
	"chill":             GenreElectronic,
	"downtempo":         GenreElectronic,
	"trip-hop":          GenreElectronic,
	"trip hop":          GenreElectronic,
	"dubstep":           GenreElectronic,
	"drum & bass":       GenreElectronic,
	"drum and bass":     GenreElectronic,
	"dnb":               GenreElectronic,
	"d&b":               GenreElectronic,
	"jungle":            GenreElectronic,
	"idm":               GenreElectronic,
	"electro":           GenreElectronic,
	"electroclash":      GenreElectronic,
	"breakbeat":         GenreElectronic,
	"big beat":          GenreElectronic,
	"future bass":       GenreElectronic,
	"lo-fi":             GenreElectronic,
	"lofi":              GenreElectronic,
	"industrial":        GenreElectronic,
	"techno-industrial": GenreElectronic,
	"minimal":           GenreElectronic,
	"lounge":            GenreElectronic,
	"acid":              GenreElectronic,
	"ebm":               GenreElectronic,
	"goa":               GenreElectronic,

	// 舞曲
	"舞曲":         GenreDance,
	"迪斯科":        GenreDance,
	"dance":      GenreDance,
	"disco":      GenreDance,
	"nu-disco":   GenreDance,
	"club":       GenreDance,
	"club-house": GenreDance,
	"eurodance":  GenreDance,
	"euro-house": GenreDance,
	"dance-pop":  GenreDance,
	"dance pop":  GenreDance,
	"rave":       GenreDance,
	"dance hall": GenreDance,
	"dancehall":  GenreDance,

	// 说唱
	"说唱":                    GenreHipHop,
	"嘻哈":                    GenreHipHop,
	"饶舌":                    GenreHipHop,
	"中文说唱":                  GenreHipHop,
	"hip-hop":               GenreHipHop,
	"hip hop":               GenreHipHop,
	"hiphop":                GenreHipHop,
	"hip-hop/rap":           GenreHipHop,
	"hip hop/rap":           GenreHipHop,
	"hip-hop / rap":         GenreHipHop,
	"rap":                   GenreHipHop,
	"trap":                  GenreHipHop,
	"gangsta":               GenreHipHop,
	"gangsta rap":           GenreHipHop,
	"christian rap":         GenreHipHop,
	"christian gangsta rap": GenreHipHop,
	"boom bap":              GenreHipHop,
	"drill":                 GenreHipHop,
	"grime":                 GenreHipHop,
	"g-funk":                GenreHipHop,

	// R&B / 灵魂
	"r&b / 灵魂":         GenreRnBSoul,
	"r&b/灵魂":           GenreRnBSoul,
	"r&b":              GenreRnBSoul,
	"rnb":              GenreRnBSoul,
	"r&b/soul":         GenreRnBSoul,
	"r&b / soul":       GenreRnBSoul,
	"rhythm & blues":   GenreRnBSoul,
	"rhythm and blues": GenreRnBSoul,
	"soul":             GenreRnBSoul,
	"neo-soul":         GenreRnBSoul,
	"neo soul":         GenreRnBSoul,
	"rhythmic soul":    GenreRnBSoul,
	"funk":             GenreRnBSoul,
	"contemporary r&b": GenreRnBSoul,
	"motown":           GenreRnBSoul,
	"quiet storm":      GenreRnBSoul,
	"gospel":           GenreRnBSoul,
	"slow jam":         GenreRnBSoul,
	"节奏布鲁斯":            GenreRnBSoul,
	"灵魂":               GenreRnBSoul,
	"灵魂乐":              GenreRnBSoul,
	"放克":               GenreRnBSoul,

	// 民谣
	"民谣":                GenreFolk,
	"城市民谣":              GenreFolk,
	"校园民谣":              GenreFolk,
	"独立民谣":              GenreFolk,
	"原声":                GenreFolk,
	"folk":              GenreFolk,
	"singer/songwriter": GenreFolk,
	"singer-songwriter": GenreFolk,
	"singer songwriter": GenreFolk,
	"acoustic":          GenreFolk,
	"contemporary folk": GenreFolk,
	"folk-pop":          GenreFolk,
	"folk pop":          GenreFolk,
	"pop-folk":          GenreFolk,
	"national folk":     GenreFolk,
	"americana":         GenreFolk,
	"chanson":           GenreFolk,

	// 影视原声
	"影视原声":            GenreSoundtrack,
	"电影原声":            GenreSoundtrack,
	"原声带":             GenreSoundtrack,
	"配乐":              GenreSoundtrack,
	"游戏原声":            GenreSoundtrack,
	"音乐剧":             GenreSoundtrack,
	"soundtrack":      GenreSoundtrack,
	"tv soundtrack":   GenreSoundtrack,
	"original score":  GenreSoundtrack,
	"ost":             GenreSoundtrack,
	"film score":      GenreSoundtrack,
	"movie soundtrack": GenreSoundtrack,
	"score":           GenreSoundtrack,
	"musical":         GenreSoundtrack,
	"showtunes":       GenreSoundtrack,
	"stage & screen":  GenreSoundtrack,
	"video game":      GenreSoundtrack,
	"game":            GenreSoundtrack,
	"game soundtrack": GenreSoundtrack,
	"vgm":             GenreSoundtrack,

	// 动漫 / ACG
	"动漫 / acg": GenreAnime,
	"动漫/acg":   GenreAnime,
	"动漫":       GenreAnime,
	"动画":       GenreAnime,
	"二次元":      GenreAnime,
	"动漫原声":     GenreAnime,
	"anime":    GenreAnime,
	"acg":      GenreAnime,
	"vocaloid": GenreAnime,
	"anison":   GenreAnime,
	"anisong":  GenreAnime,
	"doujin":   GenreAnime,

	// 古典 / 纯音乐
	"古典 / 纯音乐":            GenreClassical,
	"古典/纯音乐":              GenreClassical,
	"古典":                  GenreClassical,
	"古典音乐":                GenreClassical,
	"纯音乐":                 GenreClassical,
	"轻音乐":                 GenreClassical,
	"器乐":                  GenreClassical,
	"钢琴":                  GenreClassical,
	"钢琴曲":                 GenreClassical,
	"交响乐":                 GenreClassical,
	"歌剧":                  GenreClassical,
	"新世纪":                 GenreClassical,
	"classical":           GenreClassical,
	"classical crossover": GenreClassical,
	"modern classical":    GenreClassical,
	"neoclassical":        GenreClassical,
	"opera":               GenreClassical,
	"instrumental":        GenreClassical,
	"symphony":            GenreClassical,
	"chamber music":       GenreClassical,
	"baroque":             GenreClassical,
	"orchestral":          GenreClassical,
	"sonata":              GenreClassical,
	"piano":               GenreClassical,
	"solo piano":          GenreClassical,
	"violin":              GenreClassical,
	"cello":               GenreClassical,
	"new age":             GenreClassical,
	"easy listening":      GenreClassical,
	"meditative":          GenreClassical,
	"choral":              GenreClassical,

	// 爵士 / 蓝调
	"爵士 / 蓝调":        GenreJazzBlues,
	"爵士/蓝调":          GenreJazzBlues,
	"爵士":             GenreJazzBlues,
	"爵士乐":            GenreJazzBlues,
	"蓝调":             GenreJazzBlues,
	"布鲁斯":            GenreJazzBlues,
	"波萨诺瓦":           GenreJazzBlues,
	"jazz":           GenreJazzBlues,
	"blues":          GenreJazzBlues,
	"smooth jazz":    GenreJazzBlues,
	"acid jazz":      GenreJazzBlues,
	"bebop":          GenreJazzBlues,
	"hard bop":       GenreJazzBlues,
	"swing":          GenreJazzBlues,
	"big band":       GenreJazzBlues,
	"bossa nova":     GenreJazzBlues,
	"bossanova":      GenreJazzBlues,
	"fusion":         GenreJazzBlues,
	"fast fusion":    GenreJazzBlues,
	"jazz fusion":    GenreJazzBlues,
	"jazz+funk":      GenreJazzBlues,
	"vocal jazz":     GenreJazzBlues,
	"cool jazz":      GenreJazzBlues,
	"electric blues": GenreJazzBlues,
	"delta blues":    GenreJazzBlues,
	"ragtime":        GenreJazzBlues,

	// 乡村
	"乡村":             GenreCountry,
	"乡村音乐":           GenreCountry,
	"country":        GenreCountry,
	"country pop":    GenreCountry,
	"country rock":   GenreCountry,
	"alt-country":    GenreCountry,
	"bluegrass":      GenreCountry,
	"honky tonk":     GenreCountry,
	"outlaw country": GenreCountry,

	// 传统 / 世界音乐
	"传统 / 世界音乐":   GenreWorld,
	"传统/世界音乐":     GenreWorld,
	"世界音乐":        GenreWorld,
	"传统":          GenreWorld,
	"传统音乐":        GenreWorld,
	"国风":          GenreWorld,
	"古风":          GenreWorld,
	"中国风":         GenreWorld,
	"昆曲":          GenreWorld,
	"戏曲":          GenreWorld,
	"京剧":          GenreWorld,
	"越剧":          GenreWorld,
	"黄梅戏":         GenreWorld,
	"评弹":          GenreWorld,
	"民乐":          GenreWorld,
	"民族":          GenreWorld,
	"民族音乐":        GenreWorld,
	"雷鬼":          GenreWorld,
	"拉丁":          GenreWorld,
	"world":       GenreWorld,
	"world music": GenreWorld,
	"traditional": GenreWorld,
	"ethnic":      GenreWorld,
	"folklore":    GenreWorld,
	"global":      GenreWorld,
	"reggae":      GenreWorld,
	"ska":         GenreWorld,
	"dub":         GenreWorld,
	"latin":       GenreWorld,
	"salsa":       GenreWorld,
	"samba":       GenreWorld,
	"merengue":    GenreWorld,
	"tango":       GenreWorld,
	"flamenco":    GenreWorld,
	"celtic":      GenreWorld,
	"afrobeat":    GenreWorld,
	"enka":        GenreWorld,
	"bhangra":     GenreWorld,
}

var multiSpaceRe = regexp.MustCompile(`\s+`)

func cleanGenreKey(s string) string {
	s = strings.TrimSpace(s)
	s = strings.ReplaceAll(s, "\x00", "")
	s = multiSpaceRe.ReplaceAllString(s, " ")
	return strings.ToLower(s)
}

func hasLetterRune(s string) bool {
	for _, r := range s {
		if unicode.IsLetter(r) {
			return true
		}
	}
	return false
}

func isRawJunk(s string) bool {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\x00", ""))
	if s == "" {
		return true
	}
	if len([]rune(s)) > 40 {
		return true
	}
	if !hasLetterRune(s) {
		return true
	}
	low := cleanGenreKey(s)
	if _, ok := dirtyExactSet[low]; ok {
		return true
	}
	for _, sub := range dirtySubstrings {
		if strings.Contains(low, sub) {
			return true
		}
	}
	return false
}

// IsDirtyGenre reports whether raw is empty, garbage, platform spam, or otherwise unusable as a genre.
// Valid ID3v1 numeric codes that decode to a real genre (e.g. "(17)" -> Rock) are NOT dirty.
func IsDirtyGenre(raw string) bool {
	s := strings.TrimSpace(strings.ReplaceAll(raw, "\x00", ""))
	if s == "" {
		return true
	}
	if decoded, ok := DecodeID3v1Genre(s); ok {
		return isRawJunk(decoded)
	}
	return isRawJunk(s)
}

// NormalizeGenre sanitizes raw genre tags, decodes ID3v1 numeric codes, rejects dirty/spam values,
// and maps known English/Chinese variants into canonical Chinese genre labels.
func NormalizeGenre(raw string) string {
	s := strings.TrimSpace(strings.ReplaceAll(raw, "\x00", ";"))
	if s == "" {
		return ""
	}
	if decoded, ok := DecodeID3v1Genre(s); ok {
		s = decoded
	}
	if isRawJunk(s) {
		return ""
	}
	key := cleanGenreKey(s)
	if mapped, ok := genreAliasMap[key]; ok {
		return mapped
	}

	// Handle compound / multi-valued tags like "Pop; Mandopop", "Chinese, Pop", "Rock / Alternative".
	parts := splitGenreParts(s)
	if len(parts) > 1 {
		best := ""
		for _, p := range parts {
			p = strings.TrimSpace(p)
			if p == "" {
				continue
			}
			if decoded, ok := DecodeID3v1Genre(p); ok {
				p = decoded
			}
			if isRawJunk(p) {
				continue
			}
			if mapped, ok := genreAliasMap[cleanGenreKey(p)]; ok {
				// Prefer a more specific genre over generic "流行" when both are present.
				if best == "" || (best == GenrePop && mapped != GenrePop) {
					best = mapped
				}
			}
		}
		if best != "" {
			return best
		}
	}

	// Keyword fallback for common compound phrases (e.g., "Mandopop Ballad", "Indie Electronic", "Symphonic Metal").
	if mapped := matchGenreKeyword(key); mapped != "" {
		return mapped
	}

	// Preserve clean, unrecognized non-dirty genre names as trimmed text.
	return strings.TrimSpace(multiSpaceRe.ReplaceAllString(s, " "))
}

func splitGenreParts(s string) []string {
	// Split on common multi-tag delimiters: ; , | 、 /
	return strings.FieldsFunc(s, func(r rune) bool {
		return r == ';' || r == ',' || r == '|' || r == '、' || r == '/' || r == '；' || r == '，'
	})
}

func matchGenreKeyword(low string) string {
	switch {
	case strings.Contains(low, "cantopop") || strings.Contains(low, "粤语"):
		return GenreCantopop
	case strings.Contains(low, "mandopop") || strings.Contains(low, "c-pop") || strings.Contains(low, "华语") || strings.Contains(low, "国语"):
		return GenreMandopop
	case strings.Contains(low, "k-pop") || strings.Contains(low, "kpop") || strings.Contains(low, "韩语"):
		return GenreKPop
	case strings.Contains(low, "j-pop") || strings.Contains(low, "jpop") || strings.Contains(low, "日语"):
		return GenreJPop
	case strings.Contains(low, "anime") || strings.Contains(low, "acg") || strings.Contains(low, "动漫") || strings.Contains(low, "二次元"):
		return GenreAnime
	case strings.Contains(low, "soundtrack") || strings.Contains(low, "film score") || strings.Contains(low, "original score") || strings.Contains(low, "原声") || strings.Contains(low, "配乐"):
		return GenreSoundtrack
	case strings.Contains(low, "hip-hop") || strings.Contains(low, "hip hop") || strings.Contains(low, "rap") || strings.Contains(low, "说唱") || strings.Contains(low, "嘻哈"):
		return GenreHipHop
	case strings.Contains(low, "r&b") || strings.Contains(low, "rnb") || strings.Contains(low, "soul") || strings.Contains(low, "funk") || strings.Contains(low, "灵魂"):
		return GenreRnBSoul
	case strings.Contains(low, "jazz") || strings.Contains(low, "blues") || strings.Contains(low, "爵士") || strings.Contains(low, "蓝调"):
		return GenreJazzBlues
	case strings.Contains(low, "classical") || strings.Contains(low, "opera") || strings.Contains(low, "instrumental") || strings.Contains(low, "symphon") || strings.Contains(low, "古典") || strings.Contains(low, "纯音乐") || strings.Contains(low, "轻音乐"):
		return GenreClassical
	case strings.Contains(low, "country") || strings.Contains(low, "bluegrass") || strings.Contains(low, "乡村"):
		return GenreCountry
	case strings.Contains(low, "folk") || strings.Contains(low, "songwriter") || strings.Contains(low, "acoustic") || strings.Contains(low, "民谣"):
		return GenreFolk
	case strings.Contains(low, "electronic") || strings.Contains(low, "techno") || strings.Contains(low, "trance") || strings.Contains(low, "house") || strings.Contains(low, "ambient") || strings.Contains(low, "synthwave") || strings.Contains(low, "电子") || strings.Contains(low, "电音"):
		return GenreElectronic
	case strings.Contains(low, "dance") || strings.Contains(low, "disco") || strings.Contains(low, "舞曲"):
		return GenreDance
	case strings.Contains(low, "alternative") || strings.Contains(low, "indie") || strings.Contains(low, "另类") || strings.Contains(low, "独立"):
		return GenreAlternative
	case strings.Contains(low, "rock") || strings.Contains(low, "metal") || strings.Contains(low, "punk") || strings.Contains(low, "摇滚") || strings.Contains(low, "金属") || strings.Contains(low, "朋克"):
		return GenreRock
	case strings.Contains(low, "world") || strings.Contains(low, "traditional") || strings.Contains(low, "戏曲") || strings.Contains(low, "昆曲") || strings.Contains(low, "国风") || strings.Contains(low, "古风"):
		return GenreWorld
	case strings.Contains(low, "pop") || strings.Contains(low, "流行"):
		return GenrePop
	default:
		return ""
	}
}
