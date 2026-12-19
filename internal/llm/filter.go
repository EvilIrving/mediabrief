package llm

import (
	"strconv"
	"strings"
	"time"

	"github.com/EvilIrving/mediabrief/internal/contracts"
)

var minValidCreatedUnix = time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC).Unix()

var referenceFloorDate = time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC)

var nonChatModalityTokens = []string{
	"embed",
	"rerank",
	"moderation",
	"babbage",
	"davinci",
	"curie",
	"text-ada",
	"ada-0",
	"aqa",
	"whisper",
	"tts",
	"asr",
	"transcribe",
	"realtime",
	"audio-preview",
	"cosyvoice",
	"paraformer",
	"sensevoice",
	"sambert",
	"dall-e",
	"gpt-image",
	"sora",
	"imagen",
	"veo",
	"grok-imagine",
	"grok-voice",
	"wan2",
	"wanx",
	"seedance",
	"seedream",
	"cogview",
	"cogvideo",
	"qwen-image",
	"qwen-mt",
	"pixtral-12b-24",
}

func effectiveNow(now time.Time) time.Time {
	if now.IsZero() {
		realNow := time.Now().UTC()
		if realNow.After(referenceFloorDate) {
			return realNow
		}
		return referenceFloorDate
	}
	return now.UTC()
}

func FilterLatestGenerationModels(providerID string, models []contracts.LLMModelInfo, now time.Time) []contracts.LLMModelInfo {
	return DefaultCatalog().FilterAndEnrichModels(providerID, models, now)
}

func normalizeUnixSeconds(ts int64) int64 {
	if ts > 1e11 {
		return ts / 1000
	}
	return ts
}

func isNonChatModality(fullLower, baseID string) bool {
	for _, tok := range nonChatModalityTokens {
		if strings.Contains(fullLower, tok) || strings.Contains(baseID, tok) {
			return true
		}
	}
	return false
}

func hasDateSlugBefore(baseID string, cutoff time.Time) bool {
	tokens := strings.FieldsFunc(baseID, func(r rune) bool {
		return r == '-' || r == '_' || r == ':' || r == '/' || r == '.'
	})

	for i, tok := range tokens {
		if !isAllDigits(tok) {
			continue
		}
		switch len(tok) {
		case 4:
			if isFourDigitDateBefore(tokens, i, cutoff) {
				return true
			}
		case 6:
			if isSixDigitYYMMDDBefore(tok, cutoff) {
				return true
			}
		case 8:
			if isEightDigitYYYYMMDDBefore(tok, cutoff) {
				return true
			}
		}
	}
	return false
}

func isFourDigitDateBefore(tokens []string, idx int, cutoff time.Time) bool {
	val, err := strconv.Atoi(tokens[idx])
	if err != nil {
		return false
	}
	if val >= 2020 && val <= 2099 {
		if idx+2 < len(tokens) && len(tokens[idx+1]) == 2 && len(tokens[idx+2]) == 2 &&
			isAllDigits(tokens[idx+1]) && isAllDigits(tokens[idx+2]) {
			mm, _ := strconv.Atoi(tokens[idx+1])
			dd, _ := strconv.Atoi(tokens[idx+2])
			d, ok := validUTCDate(val, mm, dd)
			return ok && d.Before(cutoff)
		}
		cutoffYear := cutoff.Year()
		return val < cutoffYear || (val == cutoffYear && cutoff.Month() == time.December && cutoff.Day() >= 15)
	}
	yy := val / 100
	mm := val % 100
	if yy < 21 || yy > 99 {
		return false
	}
	d, ok := validUTCDate(2000+yy, mm, 1)
	return ok && d.Before(cutoff)
}

func isSixDigitYYMMDDBefore(tok string, cutoff time.Time) bool {
	val, err := strconv.Atoi(tok)
	if err != nil {
		return false
	}
	yy := val / 10000
	if yy < 21 || yy > 99 {
		return false
	}
	d, ok := validUTCDate(2000+yy, (val/100)%100, val%100)
	return ok && d.Before(cutoff)
}

func isEightDigitYYYYMMDDBefore(tok string, cutoff time.Time) bool {
	val, err := strconv.Atoi(tok)
	if err != nil {
		return false
	}
	yyyy := val / 10000
	if yyyy < 2020 || yyyy > 2099 {
		return false
	}
	d, ok := validUTCDate(yyyy, (val/100)%100, val%100)
	return ok && d.Before(cutoff)
}

func validUTCDate(year, month, day int) (time.Time, bool) {
	if month < 1 || month > 12 || day < 1 || day > 31 {
		return time.Time{}, false
	}
	d := time.Date(year, time.Month(month), day, 0, 0, 0, 0, time.UTC)
	if d.Year() != year || int(d.Month()) != month || d.Day() != day {
		return time.Time{}, false
	}
	return d, true
}

func isAllDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return len(s) > 0
}
