package podcast

import (
	"html"
	"regexp"
	"strconv"
	"strings"
)

var (
	reTranscriptArrow = regexp.MustCompile(`^(\d{1,2}:)?\d{1,2}:\d{2}(?:[.,]\d{1,3})?\s*-->\s*(\d{1,2}:)?\d{1,2}:\d{2}(?:[.,]\d{1,3})?`)
	reCueTag          = regexp.MustCompile(`<[^>]+>`)
)

// ParseTranscript parses WebVTT or SRT subtitle/transcript text into timestamped cues.
func ParseTranscript(raw string) []TranscriptCue {
	raw = strings.TrimPrefix(raw, "\ufeff")
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	raw = strings.ReplaceAll(raw, "\r", "\n")

	lines := strings.Split(raw, "\n")
	cues := make([]TranscriptCue, 0, 64)

	i := 0
	for i < len(lines) {
		line := strings.TrimSpace(lines[i])
		if line == "" || strings.HasPrefix(line, "WEBVTT") {
			i++
			continue
		}
		// Skip WebVTT NOTE / STYLE / REGION blocks.
		if strings.HasPrefix(line, "NOTE") || strings.HasPrefix(line, "STYLE") || strings.HasPrefix(line, "REGION") {
			i++
			for i < len(lines) && strings.TrimSpace(lines[i]) != "" {
				i++
			}
			continue
		}

		// Optional numeric/string cue identifier before timestamp line.
		if !reTranscriptArrow.MatchString(line) && i+1 < len(lines) && reTranscriptArrow.MatchString(strings.TrimSpace(lines[i+1])) {
			i++
			line = strings.TrimSpace(lines[i])
		}

		if !reTranscriptArrow.MatchString(line) {
			i++
			continue
		}

		arrowIdx := strings.Index(line, "-->")
		startStr := strings.TrimSpace(line[:arrowIdx])
		timeSec, ok := parseTimestampSec(startStr)
		i++

		var textParts []string
		for i < len(lines) {
			tline := strings.TrimSpace(lines[i])
			if tline == "" {
				break
			}
			// Guard against malformed transcripts missing blank lines between cues.
			if reTranscriptArrow.MatchString(tline) {
				break
			}
			cleaned := cleanCueText(tline)
			if cleaned != "" {
				textParts = append(textParts, cleaned)
			}
			i++
		}

		if ok && len(textParts) > 0 {
			cues = append(cues, TranscriptCue{
				TimeSec: timeSec,
				Text:    strings.Join(textParts, " "),
			})
		}
	}
	return cues
}

func cleanCueText(s string) string {
	// Convert <v Speaker>text into "Speaker: text" if present.
	if strings.HasPrefix(s, "<v ") || strings.HasPrefix(s, "<v.") {
		if end := strings.IndexByte(s, '>'); end > 0 {
			tag := s[2:end]
			if sp := strings.IndexByte(tag, ' '); sp >= 0 {
				speaker := strings.TrimSpace(tag[sp+1:])
				rest := strings.TrimSpace(reCueTag.ReplaceAllString(s[end+1:], ""))
				rest = html.UnescapeString(rest)
				if speaker != "" && rest != "" {
					return speaker + ": " + rest
				}
			}
		}
	}
	stripped := reCueTag.ReplaceAllString(s, "")
	return strings.TrimSpace(html.UnescapeString(stripped))
}

func parseTimestampSec(s string) (float64, bool) {
	s = strings.TrimSpace(s)
	s = strings.ReplaceAll(s, ",", ".")
	parts := strings.Split(s, ":")
	switch len(parts) {
	case 2:
		m, err1 := strconv.ParseFloat(parts[0], 64)
		sec, err2 := strconv.ParseFloat(parts[1], 64)
		if err1 != nil || err2 != nil || m < 0 || sec < 0 {
			return 0, false
		}
		return m*60 + sec, true
	case 3:
		h, err1 := strconv.ParseFloat(parts[0], 64)
		m, err2 := strconv.ParseFloat(parts[1], 64)
		sec, err3 := strconv.ParseFloat(parts[2], 64)
		if err1 != nil || err2 != nil || err3 != nil || h < 0 || m < 0 || sec < 0 {
			return 0, false
		}
		return h*3600 + m*60 + sec, true
	default:
		return 0, false
	}
}
