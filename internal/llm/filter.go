package llm

import (
	"sort"
	"strings"
	"time"

	"github.com/EvilIrving/mediabrief/internal/contracts"
)

const minValidCreatedUnix int64 = 1577836800 // 2020-01-01T00:00:00Z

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
	"seed-tts",
	"seed-asr",
	"cogview",
	"cogvideo",
	"qwen-image",
	"qwen-tts",
	"qwen-asr",
	"qwen-mt",
	"pixtral-12b-24",
	"voxtral",
}

var currentGenPrefixes = []string{
	"gpt-5",
	"gpt-6",
	"claude-sonnet-5",
	"claude-opus-5",
	"claude-haiku-5",
	"claude-fable-5",
	"claude-mythos-5",
	"gemini-3",
	"gemini-4",
	"grok-4",
	"deepseek-v4",
	"deepseek-flash",
	"qwen3",
	"qwen4",
	"qwen-plus",
	"qwen-max",
	"doubao-seed-2",
	"doubao-seed-evolving",
	"glm-5",
	"kimi-k3",
	"minimax-m3",
	"minimax-m4",
	"mistral-large-latest",
	"mistral-medium-latest",
	"mistral-small-latest",
	"codestral-latest",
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

// FilterLatestGenerationModels removes non-chat modalities, retired/legacy model families,
// date-stamped models from 2024 or earlier, and models older than 2 years relative to now.
func FilterLatestGenerationModels(providerID string, models []contracts.LLMModelInfo, now time.Time) []contracts.LLMModelInfo {
	providerID = strings.ToLower(strings.TrimSpace(providerID))
	refNow := effectiveNow(now)
	cutoff := refNow.AddDate(-2, 0, 0)

	// Step 1: Deduplicate by trimmed ID while preserving the first non-empty metadata fields.
	deduped := make([]contracts.LLMModelInfo, 0, len(models))
	indexByID := make(map[string]int, len(models))
	for _, raw := range models {
		id := strings.TrimSpace(raw.ID)
		if id == "" {
			continue
		}
		created := normalizeUnixSeconds(raw.CreatedAt)
		if idx, exists := indexByID[id]; exists {
			cur := &deduped[idx]
			if cur.Name == "" && strings.TrimSpace(raw.Name) != "" {
				cur.Name = strings.TrimSpace(raw.Name)
			}
			if cur.Provider == "" && strings.TrimSpace(raw.Provider) != "" {
				cur.Provider = strings.TrimSpace(raw.Provider)
			}
			if cur.ContextWindow <= 0 && raw.ContextWindow > 0 {
				cur.ContextWindow = raw.ContextWindow
			}
			if cur.CreatedAt <= 0 && created > 0 {
				cur.CreatedAt = created
			}
			continue
		}
		indexByID[id] = len(deduped)
		deduped = append(deduped, contracts.LLMModelInfo{
			ID:            id,
			Name:          strings.TrimSpace(raw.Name),
			Provider:      strings.TrimSpace(raw.Provider),
			ContextWindow: raw.ContextWindow,
			CreatedAt:     created,
		})
	}

	// Step 2: Filter out non-chat modalities and legacy (2+ years old / <=2024) models.
	kept := make([]contracts.LLMModelInfo, 0, len(deduped))
	for _, m := range deduped {
		lower := strings.ToLower(m.ID)
		baseID := lower
		if slash := strings.LastIndexByte(baseID, '/'); slash >= 0 {
			baseID = baseID[slash+1:]
		}

		if isNonChatModality(lower, baseID) {
			continue
		}
		if isLegacyModelFamily(baseID) {
			continue
		}
		if hasLegacyDateSlug(baseID) {
			continue
		}
		if m.CreatedAt >= minValidCreatedUnix &&
			time.Unix(m.CreatedAt, 0).UTC().Before(cutoff) &&
			!hasCurrentGenPrefix(baseID) {
			continue
		}

		if m.Provider == "" && providerID != "" {
			m.Provider = providerID
		}
		kept = append(kept, m)
	}

	// Step 3: Sort curated preset models first (in preset order), then by CreatedAt desc, then ID desc.
	var curatedRank map[string]int
	if spec, ok := ProviderByID(providerID); ok && len(spec.Models) > 0 {
		curatedRank = make(map[string]int, len(spec.Models))
		for i, cm := range spec.Models {
			curatedRank[strings.ToLower(strings.TrimSpace(cm))] = i
		}
	}

	sort.SliceStable(kept, func(i, j int) bool {
		if len(curatedRank) > 0 {
			ri, oki := curatedRank[strings.ToLower(kept[i].ID)]
			rj, okj := curatedRank[strings.ToLower(kept[j].ID)]
			if oki && okj {
				return ri < rj
			}
			if oki != okj {
				return oki
			}
		}
		if kept[i].CreatedAt != kept[j].CreatedAt {
			return kept[i].CreatedAt > kept[j].CreatedAt
		}
		return kept[i].ID > kept[j].ID
	})

	return kept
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

func hasCurrentGenPrefix(baseID string) bool {
	for _, p := range currentGenPrefixes {
		if strings.HasPrefix(baseID, p) {
			return true
		}
	}
	return false
}

func isLegacyModelFamily(baseID string) bool {
	// OpenAI legacy & retired families
	if strings.HasPrefix(baseID, "gpt-3.5") ||
		strings.HasPrefix(baseID, "gpt-35") ||
		baseID == "gpt-4" ||
		strings.HasPrefix(baseID, "gpt-4-") ||
		strings.HasPrefix(baseID, "gpt-4.") ||
		strings.HasPrefix(baseID, "gpt-4_") ||
		strings.HasPrefix(baseID, "gpt-4o") ||
		strings.HasPrefix(baseID, "chatgpt-4o") ||
		matchExactOrSeparated(baseID, "o1") ||
		matchExactOrSeparated(baseID, "o3") ||
		matchExactOrSeparated(baseID, "o4-mini") {
		return true
	}

	// Anthropic legacy families
	if strings.HasPrefix(baseID, "claude-instant") ||
		matchExactOrSeparated(baseID, "claude-1") ||
		matchExactOrSeparated(baseID, "claude-2") ||
		matchExactOrSeparated(baseID, "claude-3") {
		return true
	}

	// Google Gemini & PaLM/Gemma legacy families
	if strings.HasPrefix(baseID, "gemini-1.0") ||
		strings.HasPrefix(baseID, "gemini-1-0") ||
		strings.HasPrefix(baseID, "gemini-1.5") ||
		strings.HasPrefix(baseID, "gemini-1-5") ||
		strings.HasPrefix(baseID, "gemini-2.0") ||
		strings.HasPrefix(baseID, "gemini-2-0") ||
		matchExactOrSeparated(baseID, "gemini-pro") ||
		matchExactOrSeparated(baseID, "gemini-ultra") ||
		strings.HasPrefix(baseID, "chat-bison") ||
		strings.HasPrefix(baseID, "text-bison") ||
		strings.HasPrefix(baseID, "codechat-bison") ||
		matchExactOrSeparated(baseID, "gemma-2") ||
		strings.HasPrefix(baseID, "gemma-7b") ||
		strings.HasPrefix(baseID, "gemma-2b") {
		return true
	}

	// xAI legacy families
	if matchExactOrSeparated(baseID, "grok-1") ||
		matchExactOrSeparated(baseID, "grok-2") ||
		matchExactOrSeparated(baseID, "grok-3") ||
		matchExactOrSeparated(baseID, "grok-beta") ||
		matchExactOrSeparated(baseID, "grok-vision-beta") {
		return true
	}

	// Mistral legacy families
	if strings.HasPrefix(baseID, "mistral-tiny") ||
		strings.HasPrefix(baseID, "mistral-7b") ||
		strings.HasPrefix(baseID, "mixtral-8x7b") ||
		strings.HasPrefix(baseID, "mixtral-8x22b") ||
		strings.HasPrefix(baseID, "open-mistral-") ||
		strings.HasPrefix(baseID, "open-mixtral-") ||
		strings.HasPrefix(baseID, "open-codestral-mamba") {
		return true
	}

	// DeepSeek legacy families
	if strings.HasPrefix(baseID, "deepseek-coder") ||
		strings.HasPrefix(baseID, "deepseek-v2") ||
		strings.HasPrefix(baseID, "deepseek-llm") ||
		matchExactOrSeparated(baseID, "deepseek-chat") ||
		matchExactOrSeparated(baseID, "deepseek-reasoner") {
		return true
	}

	// Qwen legacy families
	if matchExactOrSeparated(baseID, "qwen-1") ||
		strings.HasPrefix(baseID, "qwen1-") ||
		strings.HasPrefix(baseID, "qwen1.5") ||
		matchExactOrSeparated(baseID, "qwen-2") ||
		matchExactOrSeparated(baseID, "qwen2") ||
		strings.HasPrefix(baseID, "qwen2-") ||
		strings.HasPrefix(baseID, "qwen2.5") ||
		strings.HasPrefix(baseID, "qwen-7b") ||
		strings.HasPrefix(baseID, "qwen-14b") ||
		strings.HasPrefix(baseID, "qwen-72b") ||
		strings.HasPrefix(baseID, "qwen-1.8b") ||
		matchExactOrSeparated(baseID, "qwen-turbo") ||
		matchExactOrSeparated(baseID, "qwen-long") {
		return true
	}

	// Doubao legacy families
	if strings.HasPrefix(baseID, "doubao-pro-") ||
		strings.HasPrefix(baseID, "doubao-lite-") ||
		strings.HasPrefix(baseID, "doubao-1-5-") ||
		strings.HasPrefix(baseID, "doubao-1.5-") ||
		strings.HasPrefix(baseID, "skylark") {
		return true
	}

	// Zhipu legacy families (keep glm-5*)
	if strings.HasPrefix(baseID, "chatglm") ||
		matchExactOrSeparated(baseID, "glm-3") ||
		matchExactOrSeparated(baseID, "glm-4") ||
		strings.HasPrefix(baseID, "glm-4v") {
		return true
	}

	// Kimi legacy families (retired for K3 / K3.1)
	if strings.HasPrefix(baseID, "moonshot-v1") ||
		matchExactOrSeparated(baseID, "kimi-k1") ||
		matchExactOrSeparated(baseID, "kimi-k2") {
		return true
	}

	// MiniMax legacy families (keep MiniMax-M3.1 / M4)
	if strings.HasPrefix(baseID, "abab") ||
		matchExactOrSeparated(baseID, "minimax-text-01") ||
		matchExactOrSeparated(baseID, "minimax-m1") ||
		matchExactOrSeparated(baseID, "minimax-m2") {
		return true
	}

	return false
}

func matchExactOrSeparated(s, prefix string) bool {
	if s == prefix {
		return true
	}
	if !strings.HasPrefix(s, prefix) || len(s) <= len(prefix) {
		return false
	}
	switch s[len(prefix)] {
	case '-', '.', '_', ':':
		return true
	default:
		return false
	}
}

func hasLegacyDateSlug(baseID string) bool {
	for _, year := range []string{"2020", "2021", "2022", "2023", "2024"} {
		if strings.Contains(baseID, year) {
			return true
		}
	}

	tokens := strings.FieldsFunc(baseID, func(r rune) bool {
		return r == '-' || r == '_' || r == ':' || r == '/'
	})
	for _, tok := range tokens {
		if (len(tok) == 4 || len(tok) == 6) && isAllDigits(tok) {
			yy := tok[:2]
			mm := tok[2:4]
			if (yy == "21" || yy == "22" || yy == "23" || yy == "24") && mm >= "01" && mm <= "12" {
				if len(tok) == 4 {
					return true
				}
				dd := tok[4:6]
				if dd >= "01" && dd <= "31" {
					return true
				}
			}
		}
	}
	return false
}

func isAllDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return len(s) > 0
}
