package modelcatalog

import (
	"bytes"
	"compress/gzip"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/EvilIrving/mediabrief/internal/contracts"
	"github.com/nsgo-dev/nsgo-agio/agent"
)

//go:embed catalog_seed.json
var embeddedCatalogSeed []byte

const (
	MaxModelAgeYears     = 1
	MaxModelsPerVendor   = 3
	DefaultModelsDevURL  = "https://models.dev/api.json"
	catalogCacheFilename = "models_dev_cache.json"
	catalogUserAgent     = "MediaBrief/2.0"
)

var (
	minValidCreatedUnix = time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC).Unix()
	referenceFloorDate  = time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)

	reTrailingEightDate = regexp.MustCompile(`-20\d{6}$`)
	reTrailingSixDate   = regexp.MustCompile(`-2\d(0[1-9]|1[0-2])(0[1-9]|[12]\d|3[01])$`)
	reTrailingFourMMDD  = regexp.MustCompile(`-(0[1-9]|1[0-2])(0[1-9]|[12]\d|3[01])$`)
)

var vendorOrder = []string{
	"deepseek",
	"qwen",
	"doubao",
	"zhipu",
	"kimi",
	"minimax",
	"openai",
	"anthropic",
	"gemini",
	"xai",
	"mistral",
	"meta",
}

var mainstreamVendors = map[string]bool{
	"deepseek":  true,
	"qwen":      true,
	"doubao":    true,
	"zhipu":     true,
	"kimi":      true,
	"minimax":   true,
	"openai":    true,
	"anthropic": true,
	"gemini":    true,
	"xai":       true,
	"mistral":   true,
}

var vendorNamesEN = map[string]string{
	"deepseek":  "DeepSeek",
	"qwen":      "Qwen",
	"doubao":    "Doubao Ark",
	"zhipu":     "Zhipu GLM",
	"kimi":      "Kimi",
	"minimax":   "MiniMax",
	"openai":    "OpenAI",
	"anthropic": "Anthropic",
	"gemini":    "Google Gemini",
	"xai":       "xAI Grok",
	"mistral":   "Mistral",
	"meta":      "Meta",
}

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
	"live-preview",
	"-live",
	"audio-preview",
	"-audio",
	"cosyvoice",
	"paraformer",
	"sensevoice",
	"sambert",
	"dall-e",
	"gpt-image",
	"-image",
	"image-",
	"nano-banana",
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
	"qwen-mt",
	"voxtral",
	"llama-guard",
	"orchestrator",
	"-uncensored",
	"-abliterated",
	"-heretic",
	"-gguf",
	"-awq",
	"-gptq",
}

type CatalogSnapshot struct {
	ETag           string                              `json:"etag,omitempty"`
	FetchedAt      time.Time                           `json:"fetched_at,omitempty"`
	ProviderModels map[string][]contracts.LLMModelInfo `json:"provider_models"`
	ByModelID      map[string]contracts.LLMModelInfo   `json:"by_model_id"`
	ExcludedIDs    map[string]bool                     `json:"excluded_ids,omitempty"`
}

type Options struct {
	Endpoint   string
	CacheDir   string
	ProxyURL   string
	HTTPClient *http.Client
	Now        func() time.Time
}

type Catalog struct {
	endpoint     string
	cacheDir     string
	customClient bool
	proxyURL     string
	httpClient   *http.Client
	nowFn        func() time.Time

	syncMu sync.Mutex
	mu     sync.RWMutex
	snap   CatalogSnapshot
}

var (
	defaultOnce sync.Once
	defaultInst *Catalog

	seedOnce     sync.Once
	seedSnapshot CatalogSnapshot
)

func Default() *Catalog {
	defaultOnce.Do(func() {
		defaultInst = New(Options{})
	})
	return defaultInst
}

func New(opts Options) *Catalog {
	endpoint := strings.TrimSpace(opts.Endpoint)
	if endpoint == "" {
		endpoint = DefaultModelsDevURL
	}
	normProxy := strings.TrimSpace(opts.ProxyURL)
	hc := opts.HTTPClient
	if hc == nil {
		hc = buildHTTPClient(normProxy)
	}
	c := &Catalog{
		endpoint:     endpoint,
		cacheDir:     strings.TrimSpace(opts.CacheDir),
		customClient: opts.HTTPClient != nil,
		proxyURL:     normProxy,
		httpClient:   hc,
		nowFn:        opts.Now,
		snap:         loadEmbeddedSeed(),
	}
	if c.cacheDir != "" {
		if diskSnap, err := readCacheFile(filepath.Join(c.cacheDir, catalogCacheFilename)); err == nil {
			if len(diskSnap.ByModelID) > 0 || len(diskSnap.ProviderModels) > 0 {
				c.snap = diskSnap
			}
		}
	}
	return c
}

func CleanModelID(raw string) string {
	s := strings.TrimSpace(raw)
	if len(s) >= len("models/") && strings.EqualFold(s[:len("models/")], "models/") {
		s = strings.TrimSpace(s[len("models/"):])
	}
	return s
}

func VendorDisplayName(vendorID string) string {
	vid := strings.ToLower(strings.TrimSpace(vendorID))
	if name, ok := vendorNamesEN[vid]; ok {
		return name
	}
	if spec, ok := contracts.BuiltinPresetByID(vid); ok && spec.NameEN != "" {
		return spec.NameEN
	}
	if vid == "" {
		return "Custom"
	}
	return strings.ToUpper(vid[:1]) + vid[1:]
}

func CanonicalVendor(modelID, family, hintProvider string) string {
	base := normalizeBaseSlug(modelID)
	fam := strings.ToLower(strings.TrimSpace(family))

	for _, candidate := range []string{base, fam} {
		if candidate == "" {
			continue
		}
		switch {
		case strings.HasPrefix(candidate, "gpt-") ||
			strings.HasPrefix(candidate, "chatgpt-") ||
			isOpenAIReasoningSlug(candidate):
			return "openai"
		case strings.HasPrefix(candidate, "claude-") ||
			candidate == "sonnet" || candidate == "opus" || candidate == "haiku":
			return "anthropic"
		case strings.HasPrefix(candidate, "gemini-") ||
			strings.HasPrefix(candidate, "gemma-") ||
			strings.HasPrefix(candidate, "deep-research-"):
			return "gemini"
		case strings.HasPrefix(candidate, "deepseek-"):
			return "deepseek"
		case strings.HasPrefix(candidate, "qwen") || strings.HasPrefix(candidate, "qwq"):
			return "qwen"
		case strings.HasPrefix(candidate, "doubao-") ||
			strings.HasPrefix(candidate, "seed-") ||
			candidate == "seed" ||
			strings.HasPrefix(candidate, "skylark-"):
			return "doubao"
		case strings.HasPrefix(candidate, "glm-") ||
			strings.HasPrefix(candidate, "glmv") ||
			strings.HasPrefix(candidate, "chatglm") ||
			strings.HasPrefix(candidate, "zai-glm-"):
			return "zhipu"
		case strings.HasPrefix(candidate, "kimi-") ||
			strings.HasPrefix(candidate, "kimi") ||
			strings.HasPrefix(candidate, "moonshot-"):
			return "kimi"
		case strings.HasPrefix(candidate, "minimax-") ||
			strings.HasPrefix(candidate, "abab"):
			return "minimax"
		case strings.HasPrefix(candidate, "grok-"):
			return "xai"
		case strings.HasPrefix(candidate, "mistral-") ||
			strings.HasPrefix(candidate, "ministral") ||
			strings.HasPrefix(candidate, "codestral") ||
			strings.HasPrefix(candidate, "pixtral") ||
			strings.HasPrefix(candidate, "mixtral") ||
			strings.HasPrefix(candidate, "voxtral"):
			return "mistral"
		case strings.HasPrefix(candidate, "muse-") ||
			strings.HasPrefix(candidate, "llama-"):
			return "meta"
		}
	}

	lowerFull := strings.ToLower(strings.TrimSpace(modelID))
	switch {
	case strings.Contains(lowerFull, "/minimax/"):
		return "minimax"
	case strings.Contains(lowerFull, "/openai/"):
		return "openai"
	case strings.Contains(lowerFull, "/anthropic/"):
		return "anthropic"
	case strings.Contains(lowerFull, "/google/"):
		return "gemini"
	case strings.Contains(lowerFull, "/deepseek"):
		return "deepseek"
	case strings.Contains(lowerFull, "/alibaba/") || strings.Contains(lowerFull, "/qwen/"):
		return "qwen"
	case strings.Contains(lowerFull, "/zai-org/") || strings.Contains(lowerFull, "zhipu/"):
		return "zhipu"
	case strings.Contains(lowerFull, "/moonshot"):
		return "kimi"
	case strings.Contains(lowerFull, "/xai/"):
		return "xai"
	case strings.Contains(lowerFull, "/mistral"):
		return "mistral"
	case strings.Contains(lowerFull, "/meta/"):
		return "meta"
	}

	hint := strings.ToLower(strings.TrimSpace(hintProvider))
	switch hint {
	case "google", "gemini", "google gemini":
		return "gemini"
	case "xai", "xai grok", "grok":
		return "xai"
	case "zhipu", "zhipuai", "zhipu glm":
		return "zhipu"
	case "doubao", "doubao ark", "volcengine":
		return "doubao"
	case "moonshot", "moonshotai", "kimi":
		return "kimi"
	case "alibaba", "alibaba-cn", "qwen":
		return "qwen"
	case "openai", "anthropic", "deepseek", "minimax", "mistral", "meta":
		return hint
	}
	return ""
}

func (c *Catalog) SetProxyURL(proxyURL string) {
	if c == nil || c.customClient {
		return
	}
	norm := strings.TrimSpace(proxyURL)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.proxyURL == norm {
		return
	}
	c.proxyURL = norm
	c.httpClient = buildHTTPClient(norm)
}

func (c *Catalog) Sync(ctx context.Context) error {
	if c == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	c.syncMu.Lock()
	defer c.syncMu.Unlock()

	c.mu.RLock()
	etag := c.snap.ETag
	hc := c.httpClient
	c.mu.RUnlock()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.endpoint, nil)
	if err != nil {
		return fmt.Errorf("build models.dev request: %w", err)
	}
	req.Header.Set("User-Agent", catalogUserAgent)
	req.Header.Set("Accept", "application/json")
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}

	resp, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("fetch models.dev catalog: %w", err)
	}
	defer resp.Body.Close()

	now := c.effectiveTime(time.Time{})
	if resp.StatusCode == http.StatusNotModified {
		c.mu.Lock()
		c.snap.FetchedAt = now
		snapCopy := cloneSnapshot(c.snap)
		c.mu.Unlock()
		if c.cacheDir != "" {
			_ = writeCacheFile(filepath.Join(c.cacheDir, catalogCacheFilename), snapCopy)
		}
		return nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("models.dev HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	rawBody, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return fmt.Errorf("read models.dev body: %w", err)
	}
	rawBody, err = maybeGunzip(rawBody)
	if err != nil {
		return err
	}
	parsed, err := parseModelsDevPayload(rawBody, now)
	if err != nil {
		return err
	}
	parsed.ETag = strings.TrimSpace(resp.Header.Get("ETag"))
	parsed.FetchedAt = now

	c.mu.Lock()
	c.snap = *parsed
	snapCopy := cloneSnapshot(c.snap)
	c.mu.Unlock()

	if c.cacheDir != "" {
		_ = writeCacheFile(filepath.Join(c.cacheDir, catalogCacheFilename), snapCopy)
	}
	return nil
}

func (c *Catalog) ProviderTopModels(providerID string, now time.Time) []contracts.LLMModelInfo {
	pid := strings.ToLower(strings.TrimSpace(providerID))
	if pid == "" || pid == "custom" {
		return nil
	}
	c.mu.RLock()
	raw := slices.Clone(c.snap.ProviderModels[pid])
	c.mu.RUnlock()
	return c.FilterVendorModels(pid, raw, now)
}

func (c *Catalog) ResolveContextWindow(providerID, modelID string) int64 {
	if c == nil {
		return 0
	}
	clean := CleanModelID(modelID)
	if clean == "" {
		return 0
	}
	vendor := CanonicalVendor(clean, "", providerID)
	base := normalizeBaseSlug(clean)
	dedupe := canonicalDedupeKey(vendor, base)
	c.mu.RLock()
	spec, ok := lookupCatalogSpec(c.snap, vendor, strings.ToLower(clean), base, dedupe)
	c.mu.RUnlock()
	if ok && spec.ContextWindow > 0 {
		return int64(spec.ContextWindow)
	}
	return 0
}

func (c *Catalog) FilterModelIDs(providerID string, ids []string, now time.Time) []string {
	if len(ids) == 0 {
		return nil
	}
	raw := make([]contracts.LLMModelInfo, 0, len(ids))
	for _, id := range ids {
		if clean := CleanModelID(id); clean != "" {
			raw = append(raw, contracts.LLMModelInfo{ID: clean})
		}
	}
	filtered := c.FilterVendorModels(providerID, raw, now)
	out := make([]string, 0, len(filtered))
	for _, m := range filtered {
		out = append(out, m.ID)
	}
	return out
}

func (c *Catalog) FilterVendorModels(providerID string, raw []contracts.LLMModelInfo, now time.Time) []contracts.LLMModelInfo {
	pid := strings.ToLower(strings.TrimSpace(providerID))
	refNow := c.effectiveTime(now)
	cutoff := refNow.AddDate(-MaxModelAgeYears, 0, 0)
	cutoffUnix := cutoff.Unix()

	type candidate struct {
		info      contracts.LLMModelInfo
		vendor    string
		dedupeKey string
		routeRank int
	}

	c.mu.RLock()
	snap := c.snap
	c.mu.RUnlock()

	byVendorDedupe := map[string]map[string]candidate{}
	var privateCandidates []contracts.LLMModelInfo

	for _, item := range raw {
		cleanID := CleanModelID(item.ID)
		if cleanID == "" {
			continue
		}
		item.ID = cleanID
		item.Name = strings.TrimSpace(item.Name)
		item.CreatedAt = normalizeUnixSeconds(item.CreatedAt)

		fullLower := strings.ToLower(cleanID)
		baseSlug := normalizeBaseSlug(cleanID)
		if isNonChatOrInternal(fullLower, baseSlug) {
			continue
		}

		vendor := CanonicalVendor(cleanID, item.Family, "")
		if pid != "" && pid != "custom" {
			if strings.Contains(cleanID, "/") {
				continue
			}
			if vendor != "" && vendor != pid {
				continue
			}
			if vendor == "" {
				vendor = pid
			}
		}

		if vendor != "" && isLegacyGeneration(vendor, baseSlug) {
			continue
		}
		if hasDateSlugBefore(baseSlug, cutoff) {
			continue
		}

		dedupeKey := canonicalDedupeKey(vendor, baseSlug)
		spec, known := lookupCatalogSpec(snap, vendor, fullLower, baseSlug, dedupeKey)
		if known {
			if !spec.ToolCall {
				continue
			}
			if spec.CreatedAt >= minValidCreatedUnix && spec.CreatedAt < cutoffUnix {
				continue
			}
			item = enrichModelInfo(item, spec)
			if vendor == "" {
				vendor = CanonicalVendor(cleanID, item.Family, spec.Provider)
			}
		} else {
			if snap.ExcludedIDs[fullLower] || snap.ExcludedIDs[baseSlug] || snap.ExcludedIDs[dedupeKey] {
				continue
			}
			if item.CreatedAt >= minValidCreatedUnix {
				if item.CreatedAt < cutoffUnix {
					continue
				}
			} else if synthTs, ok := currentYearSyntheticTimestamp(vendor, baseSlug, refNow); ok {
				item.CreatedAt = synthTs
			} else {
				continue
			}
		}

		if pid != "" && pid != "custom" && vendor != pid {
			continue
		}

		if vendor == "" {
			if pid == "custom" {
				privateCandidates = append(privateCandidates, item)
			}
			continue
		}

		item.Provider = vendor
		cand := candidate{
			info:      item,
			vendor:    vendor,
			dedupeKey: dedupeKey,
			routeRank: routeScore(cleanID),
		}
		if byVendorDedupe[vendor] == nil {
			byVendorDedupe[vendor] = map[string]candidate{}
		}
		if prev, exists := byVendorDedupe[vendor][dedupeKey]; exists {
			if preferCandidate(cand.routeRank, cand.info.CreatedAt, cand.info.ID, prev.routeRank, prev.info.CreatedAt, prev.info.ID) {
				mergeModelFields(&cand.info, prev.info)
				byVendorDedupe[vendor][dedupeKey] = cand
			} else {
				mergeModelFields(&prev.info, cand.info)
				byVendorDedupe[vendor][dedupeKey] = prev
			}
			continue
		}
		byVendorDedupe[vendor][dedupeKey] = cand
	}

	var out []contracts.LLMModelInfo
	orderedVendors := orderedVendorKeys(byVendorDedupe, pid)
	for _, v := range orderedVendors {
		m := byVendorDedupe[v]
		if len(m) == 0 {
			continue
		}
		bucket := make([]contracts.LLMModelInfo, 0, len(m))
		for _, cand := range m {
			bucket = append(bucket, cand.info)
		}
		sortVendorBucket(v, bucket)
		if len(bucket) > MaxModelsPerVendor {
			bucket = bucket[:MaxModelsPerVendor]
		}
		out = append(out, bucket...)
	}

	if len(out) == 0 && pid == "custom" && len(privateCandidates) > 0 {
		dedup := make([]contracts.LLMModelInfo, 0, len(privateCandidates))
		seen := map[string]bool{}
		for _, item := range privateCandidates {
			k := strings.ToLower(item.ID)
			if seen[k] {
				continue
			}
			seen[k] = true
			item.Provider = "custom"
			dedup = append(dedup, item)
		}
		sortVendorBucket("custom", dedup)
		if len(dedup) > MaxModelsPerVendor {
			dedup = dedup[:MaxModelsPerVendor]
		}
		return dedup
	}

	return out
}

func (c *Catalog) FilterAgentCatalog(tool agent.Tool, cat agent.Catalog, now time.Time) (agent.Catalog, []string) {
	if tool == agent.Builtin || len(cat.Models) == 0 {
		return cat, nil
	}
	refNow := c.effectiveTime(now)
	cutoff := refNow.AddDate(-MaxModelAgeYears, 0, 0)
	cutoffUnix := cutoff.Unix()

	c.mu.RLock()
	snap := c.snap
	c.mu.RUnlock()

	type agentCandidate struct {
		model     agent.Model
		vendor    string
		createdAt int64
		routeRank int
		subfamily int
		tierRank  int
	}

	byVendorDedupe := map[string]map[string]agentCandidate{}

	for _, m := range cat.Models {
		probeID := strings.TrimSpace(m.ID)
		if probeID == "" {
			continue
		}
		detailProbe := strings.TrimSpace(m.Detail)
		lookupRaw := probeID
		if (tool == agent.Claude || tool == agent.Codex) && detailProbe != "" && !strings.Contains(detailProbe, " ") {
			lookupRaw = detailProbe
		}

		fullLower := strings.ToLower(lookupRaw)
		baseSlug := normalizeBaseSlug(lookupRaw)
		nameLower := strings.ToLower(strings.TrimSpace(m.Name))
		if isNonChatOrInternal(fullLower, baseSlug) || isNonChatOrInternal(nameLower, nameLower) {
			continue
		}

		hint := m.Provider
		if tool == agent.Claude && hint == "" {
			hint = "anthropic"
		} else if tool == agent.Grok && hint == "" {
			hint = "xai"
		} else if tool == agent.Muse && hint == "" {
			hint = "meta"
		}
		vendor := CanonicalVendor(lookupRaw, "", hint)
		if vendor == "" && m.Name != "" {
			vendor = CanonicalVendor(m.Name, "", "")
		}
		if vendor == "" {
			continue
		}
		if !mainstreamVendors[vendor] && !(tool == agent.Muse && vendor == "meta") {
			continue
		}
		if isLegacyGeneration(vendor, baseSlug) {
			continue
		}
		if hasDateSlugBefore(baseSlug, cutoff) {
			continue
		}

		dedupeKey := canonicalDedupeKey(vendor, baseSlug)
		var createdAt int64
		spec, known := lookupCatalogSpec(snap, vendor, fullLower, baseSlug, dedupeKey)
		if known {
			if !spec.ToolCall {
				continue
			}
			if spec.CreatedAt >= minValidCreatedUnix && spec.CreatedAt < cutoffUnix {
				continue
			}
			createdAt = spec.CreatedAt
			if m.ContextWindow <= 0 && spec.ContextWindow > 0 {
				m.ContextWindow = int64(spec.ContextWindow)
			}
		} else {
			if snap.ExcludedIDs[fullLower] || snap.ExcludedIDs[baseSlug] || snap.ExcludedIDs[dedupeKey] {
				continue
			}
			if synthTs, ok := currentYearSyntheticTimestamp(vendor, baseSlug, refNow); ok {
				createdAt = synthTs
			} else {
				continue
			}
		}

		enriched := m
		enriched.Provider = VendorDisplayName(vendor)
		if strings.TrimSpace(enriched.Name) == "" || enriched.Name == enriched.ID {
			if known && spec.Name != "" {
				enriched.Name = spec.Name
			} else if strings.Contains(enriched.ID, "/") {
				enriched.Name = cleanDisplaySlug(enriched.ID)
			}
		}
		if enriched.Detail == "" && strings.Contains(enriched.ID, "/") {
			enriched.Detail = enriched.ID
		}

		cand := agentCandidate{
			model:     enriched,
			vendor:    vendor,
			createdAt: createdAt,
			routeRank: routeScore(enriched.ID),
			subfamily: subfamilyTier(vendor, baseSlug),
			tierRank:  flagshipTierScore(baseSlug),
		}
		if byVendorDedupe[vendor] == nil {
			byVendorDedupe[vendor] = map[string]agentCandidate{}
		}
		if prev, exists := byVendorDedupe[vendor][dedupeKey]; exists {
			if preferCandidate(cand.routeRank, cand.createdAt, cand.model.ID, prev.routeRank, prev.createdAt, prev.model.ID) {
				if cand.model.ContextWindow <= 0 && prev.model.ContextWindow > 0 {
					cand.model.ContextWindow = prev.model.ContextWindow
				}
				if len(cand.model.Efforts) == 0 && len(prev.model.Efforts) > 0 {
					cand.model.Efforts = prev.model.Efforts
					cand.model.DefaultEffort = prev.model.DefaultEffort
				}
				byVendorDedupe[vendor][dedupeKey] = cand
			}
			continue
		}
		byVendorDedupe[vendor][dedupeKey] = cand
	}

	var kept []agent.Model
	for _, v := range orderedVendorKeysAgent(byVendorDedupe) {
		m := byVendorDedupe[v]
		bucket := make([]agentCandidate, 0, len(m))
		for _, cand := range m {
			bucket = append(bucket, cand)
		}
		sort.SliceStable(bucket, func(i, j int) bool {
			if bucket[i].subfamily != bucket[j].subfamily {
				return bucket[i].subfamily < bucket[j].subfamily
			}
			if bucket[i].createdAt != bucket[j].createdAt {
				return bucket[i].createdAt > bucket[j].createdAt
			}
			if bucket[i].tierRank != bucket[j].tierRank {
				return bucket[i].tierRank > bucket[j].tierRank
			}
			return bucket[i].model.ID > bucket[j].model.ID
		})
		if len(bucket) > MaxModelsPerVendor {
			bucket = bucket[:MaxModelsPerVendor]
		}
		for _, cand := range bucket {
			kept = append(kept, cand.model)
		}
	}

	// Preserve dedicated single-vendor CLIs reporting opaque aliases such as "default".
	if len(kept) == 0 && isDedicatedSingleVendorTool(tool) {
		for _, m := range cat.Models {
			low := strings.ToLower(m.ID + " " + m.Name)
			if isNonChatOrInternal(low, low) {
				continue
			}
			kept = append(kept, m)
			if len(kept) >= MaxModelsPerVendor {
				break
			}
		}
	}

	keptIDs := make(map[string]bool, len(kept))
	for _, m := range kept {
		keptIDs[m.ID] = true
	}
	var droppedKeys []string
	for _, m := range cat.Models {
		if !keptIDs[m.ID] {
			droppedKeys = append(droppedKeys, m.Key())
		}
	}

	out := cat
	out.Models = kept
	if len(kept) > 0 && !keptIDs[out.Model] {
		out.Model = kept[0].ID
		if kept[0].DefaultEffort != "" {
			out.Effort = kept[0].DefaultEffort
		}
		out.Models[0].Default = true
	}
	return out, droppedKeys
}

func isDedicatedSingleVendorTool(t agent.Tool) bool {
	switch t {
	case agent.Claude, agent.Codex, agent.Grok, agent.CodeBuddy, agent.Kiro, agent.Muse, agent.Fx:
		return true
	default:
		return false
	}
}

func (c *Catalog) effectiveTime(now time.Time) time.Time {
	if !now.IsZero() {
		return now.UTC()
	}
	if c != nil && c.nowFn != nil {
		if t := c.nowFn(); !t.IsZero() {
			return t.UTC()
		}
	}
	realNow := time.Now().UTC()
	if realNow.After(referenceFloorDate) {
		return realNow
	}
	return referenceFloorDate
}

func normalizeBaseSlug(raw string) string {
	s := strings.ToLower(CleanModelID(raw))
	if slash := strings.LastIndexByte(s, '/'); slash >= 0 {
		s = s[slash+1:]
	}
	if at := strings.IndexByte(s, '@'); at > 0 {
		s = s[:at]
	}
	if colon := strings.IndexByte(s, ':'); colon > 0 {
		s = s[:colon]
	}
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "claude-") && strings.Contains(s, ".") {
		s = strings.ReplaceAll(s, ".", "-")
	}
	s = strings.ReplaceAll(s, "deepseek-v4-1-", "deepseek-v4.1-")
	s = strings.ReplaceAll(s, "glm-5-4", "glm-5.4")
	s = strings.ReplaceAll(s, "glm-5-3", "glm-5.3")
	s = strings.ReplaceAll(s, "kimi-k3-1", "kimi-k3.1")
	if strings.HasPrefix(s, "m3.1-") || strings.HasPrefix(s, "m4-") || s == "m4" {
		s = "minimax-" + s
	}
	return s
}

func cleanDisplaySlug(rawID string) string {
	s := CleanModelID(rawID)
	if slash := strings.LastIndexByte(s, '/'); slash >= 0 {
		s = s[slash+1:]
	}
	if at := strings.IndexByte(s, '@'); at > 0 {
		s = s[:at]
	}
	return s
}

func canonicalDedupeKey(vendor, baseSlug string) string {
	k := baseSlug
	if vendor == "gemini" && (k == "gemini-4-helium" || strings.HasPrefix(k, "gemini-4-helium-")) {
		k = strings.Replace(k, "gemini-4-helium", "gemini-helium", 1)
	}
	for _, suf := range []string{"-contributor-free", "-contributor", "-economy", "-free", "-fast", "-maas", "-prime"} {
		k = strings.TrimSuffix(k, suf)
	}
	k = reTrailingEightDate.ReplaceAllString(k, "")
	if vendor != "doubao" {
		k = reTrailingSixDate.ReplaceAllString(k, "")
	}
	if strings.Count(k, "-") >= 2 && reTrailingFourMMDD.MatchString(k) && !strings.HasPrefix(k, "grok-4.20-") {
		k = reTrailingFourMMDD.ReplaceAllString(k, "")
	}
	return k
}

func routeScore(rawID string) int {
	low := strings.ToLower(strings.TrimSpace(rawID))
	score := 100
	switch {
	case strings.HasPrefix(low, "google-vertex/") || strings.HasPrefix(low, "google-vertex-anthropic/"):
		score = 80
	case strings.HasPrefix(low, "cloudflare-ai-gateway/"):
		score = 70
	case strings.HasPrefix(low, "opencode-go/"):
		score = 65
	case strings.HasPrefix(low, "opencode/"):
		score = 55
	case strings.HasPrefix(low, "cloudflare-workers-ai/"):
		score = 45
	}
	if strings.HasSuffix(low, "-free") || strings.Contains(low, "-contributor") {
		score -= 20
	}
	if strings.HasSuffix(low, "-fast") {
		score -= 5
	}
	return score
}

func preferCandidate(rankA int, tsA int64, idA string, rankB int, tsB int64, idB string) bool {
	if rankA != rankB {
		return rankA > rankB
	}
	if tsA != tsB {
		return tsA > tsB
	}
	return len(idA) < len(idB)
}

func isOpenAIReasoningSlug(s string) bool {
	for _, p := range []string{"o1", "o3", "o4"} {
		if s == p || strings.HasPrefix(s, p+"-") {
			return true
		}
	}
	return false
}

func isNonChatOrInternal(fullLower, baseSlug string) bool {
	for _, tok := range nonChatModalityTokens {
		if strings.Contains(fullLower, tok) || strings.Contains(baseSlug, tok) {
			return true
		}
	}
	for _, suf := range []string{"-healthcare", "-legal", "-character"} {
		if strings.HasSuffix(baseSlug, suf) {
			return true
		}
	}
	return false
}

func isLegacyGeneration(vendor, base string) bool {
	switch vendor {
	case "openai":
		if strings.HasPrefix(base, "gpt-3") ||
			strings.HasPrefix(base, "gpt-4") ||
			strings.HasPrefix(base, "chatgpt-4") ||
			strings.HasPrefix(base, "gpt-oss") ||
			isOpenAIReasoningSlug(base) ||
			base == "gpt-5" ||
			strings.HasPrefix(base, "gpt-5-mini") ||
			strings.HasPrefix(base, "gpt-5-nano") ||
			strings.HasPrefix(base, "gpt-5-pro") ||
			strings.HasPrefix(base, "gpt-5.1") ||
			strings.HasPrefix(base, "gpt-5.2") ||
			strings.HasPrefix(base, "gpt-5.3") {
			return true
		}
	case "anthropic":
		if strings.HasPrefix(base, "claude-instant") ||
			strings.HasPrefix(base, "claude-1") ||
			strings.HasPrefix(base, "claude-2") ||
			strings.HasPrefix(base, "claude-3") ||
			strings.Contains(base, "-4-5") ||
			strings.Contains(base, "-4-1") ||
			strings.Contains(base, "-4-0") ||
			base == "claude-opus-4" ||
			base == "claude-sonnet-4" ||
			base == "claude-haiku-4" {
			return true
		}
	case "gemini":
		if strings.HasPrefix(base, "gemini-1") ||
			strings.HasPrefix(base, "gemini-2") ||
			base == "gemini-3-flash-preview" ||
			base == "gemini-pro" ||
			base == "gemini-ultra" ||
			strings.Contains(base, "bison") ||
			strings.HasPrefix(base, "gemma-1") ||
			strings.HasPrefix(base, "gemma-2") ||
			strings.HasPrefix(base, "gemma-3") ||
			strings.HasPrefix(base, "gemma-7b") ||
			strings.HasPrefix(base, "gemma-2b") {
			return true
		}
	case "deepseek":
		if base == "deepseek-chat" ||
			base == "deepseek-reasoner" ||
			strings.HasPrefix(base, "deepseek-coder") ||
			strings.HasPrefix(base, "deepseek-llm") ||
			strings.HasPrefix(base, "deepseek-v2") ||
			strings.HasPrefix(base, "deepseek-v3") ||
			strings.HasPrefix(base, "deepseek-r1") {
			return true
		}
	case "qwen":
		if strings.HasPrefix(base, "qwen-1") ||
			strings.HasPrefix(base, "qwen1") ||
			strings.HasPrefix(base, "qwen-2") ||
			strings.HasPrefix(base, "qwen2") ||
			strings.HasPrefix(base, "qwen-7b") ||
			strings.HasPrefix(base, "qwen-14b") ||
			strings.HasPrefix(base, "qwen-72b") ||
			strings.HasPrefix(base, "qwen-turbo") ||
			strings.HasPrefix(base, "qwen-plus") ||
			strings.HasPrefix(base, "qwen-max") ||
			strings.HasPrefix(base, "qwen-long") ||
			strings.HasPrefix(base, "qwq") ||
			strings.HasPrefix(base, "qwen3-") ||
			strings.HasPrefix(base, "qwen3.5") {
			return true
		}
	case "doubao":
		if strings.HasPrefix(base, "doubao-pro") ||
			strings.HasPrefix(base, "doubao-lite") ||
			strings.HasPrefix(base, "doubao-1") ||
			strings.HasPrefix(base, "doubao-seed-1") ||
			strings.HasPrefix(base, "skylark") {
			return true
		}
	case "zhipu":
		if strings.HasPrefix(base, "chatglm") ||
			strings.HasPrefix(base, "glm-3") ||
			strings.HasPrefix(base, "glm-4") {
			return true
		}
	case "kimi":
		if strings.HasPrefix(base, "moonshot-v1") ||
			strings.HasPrefix(base, "kimi-k1") ||
			strings.HasPrefix(base, "kimi-k2") {
			return true
		}
	case "minimax":
		if strings.HasPrefix(base, "abab") ||
			strings.HasPrefix(base, "minimax-text") ||
			strings.HasPrefix(base, "minimax-m1") ||
			strings.HasPrefix(base, "minimax-m2") {
			return true
		}
	case "xai":
		if strings.HasPrefix(base, "grok-1") ||
			strings.HasPrefix(base, "grok-2") ||
			strings.HasPrefix(base, "grok-3") ||
			strings.HasPrefix(base, "grok-beta") ||
			strings.HasPrefix(base, "grok-vision") {
			return true
		}
	case "mistral":
		if strings.HasPrefix(base, "mistral-tiny") ||
			strings.HasPrefix(base, "mistral-7b") ||
			strings.HasPrefix(base, "mixtral") ||
			strings.HasPrefix(base, "open-mistral") ||
			strings.HasPrefix(base, "open-mixtral") ||
			strings.HasPrefix(base, "open-codestral") ||
			strings.HasPrefix(base, "mistral-medium") ||
			strings.HasPrefix(base, "mistral-small-24") ||
			strings.HasPrefix(base, "mistral-small-25") ||
			strings.HasPrefix(base, "mistral-small-3") ||
			strings.HasPrefix(base, "codestral-2") ||
			strings.Contains(base, "-2512") ||
			strings.Contains(base, "-2507") {
			return true
		}
	case "meta":
		if strings.HasPrefix(base, "llama-2") || strings.HasPrefix(base, "llama-3") {
			return true
		}
	}
	return false
}

func currentYearSyntheticTimestamp(vendor, base string, refNow time.Time) (int64, bool) {
	approx := refNow.AddDate(0, -2, 0).Unix()
	switch vendor {
	case "openai":
		if strings.HasPrefix(base, "gpt-6") {
			return approx, true
		}
	case "anthropic":
		if strings.HasPrefix(base, "claude-") && strings.Contains(base, "-5") {
			return approx, true
		}
	case "gemini":
		if strings.HasPrefix(base, "gemini-4") || strings.HasPrefix(base, "gemini-helium") || strings.HasPrefix(base, "gemini-3.7") || strings.HasPrefix(base, "gemini-3.8") {
			return approx, true
		}
	case "deepseek":
		if strings.HasPrefix(base, "deepseek-v4") || strings.HasPrefix(base, "deepseek-flash") {
			return approx, true
		}
	case "qwen":
		if strings.HasPrefix(base, "qwen4") || strings.HasPrefix(base, "qwen3.8") {
			return approx, true
		}
	case "doubao":
		if strings.HasPrefix(base, "doubao-seed-2") || strings.HasPrefix(base, "doubao-seed-evolving") {
			return approx, true
		}
	case "zhipu":
		if strings.HasPrefix(base, "glm-5") {
			return approx, true
		}
	case "kimi":
		if strings.HasPrefix(base, "kimi-k3") {
			return approx, true
		}
	case "minimax":
		if strings.HasPrefix(base, "minimax-m4") || strings.HasPrefix(base, "minimax-m3.1") {
			return approx, true
		}
	case "xai":
		if strings.HasPrefix(base, "grok-4.") || base == "grok-4" || strings.HasPrefix(base, "grok-5") {
			return approx, true
		}
	case "mistral":
		if strings.HasPrefix(base, "mistral-5") {
			return approx, true
		}
	case "meta":
		if strings.HasPrefix(base, "muse-ember-1") || strings.HasPrefix(base, "muse-spark-1") {
			return approx, true
		}
	}
	return 0, false
}

func lookupCatalogSpec(snap CatalogSnapshot, vendor string, keys ...string) (contracts.LLMModelInfo, bool) {
	if vendor != "" {
		if list := snap.ProviderModels[vendor]; len(list) > 0 {
			for _, key := range keys {
				if key == "" {
					continue
				}
				for _, m := range list {
					if strings.EqualFold(m.ID, key) {
						return cloneModelInfo(m), true
					}
				}
			}
		}
	}
	for _, key := range keys {
		if key == "" {
			continue
		}
		if m, ok := snap.ByModelID[key]; ok {
			return cloneModelInfo(m), true
		}
	}
	return contracts.LLMModelInfo{}, false
}

func subfamilyTier(vendor, baseSlug string) int {
	if vendor == "gemini" {
		if strings.HasPrefix(baseSlug, "gemma-") || strings.HasPrefix(baseSlug, "deep-research-") {
			return 1
		}
	}
	return 0
}

func flagshipTierScore(baseSlug string) int {
	switch {
	case strings.Contains(baseSlug, "sonnet") || strings.Contains(baseSlug, "opus") || strings.Contains(baseSlug, "-sol") || strings.Contains(baseSlug, "-max") || strings.Contains(baseSlug, "large"):
		return 3
	case strings.Contains(baseSlug, "-highspeed") || strings.Contains(baseSlug, "-nano") || strings.Contains(baseSlug, "-lite"):
		return 1
	default:
		return 2
	}
}

func sortVendorBucket(vendor string, models []contracts.LLMModelInfo) {
	sort.SliceStable(models, func(i, j int) bool {
		bi := normalizeBaseSlug(models[i].ID)
		bj := normalizeBaseSlug(models[j].ID)
		si := subfamilyTier(vendor, bi)
		sj := subfamilyTier(vendor, bj)
		if si != sj {
			return si < sj
		}
		if models[i].CreatedAt != models[j].CreatedAt {
			return models[i].CreatedAt > models[j].CreatedAt
		}
		ti := flagshipTierScore(bi)
		tj := flagshipTierScore(bj)
		if ti != tj {
			return ti > tj
		}
		return models[i].ID > models[j].ID
	})
}

func orderedVendorKeys[T any](byVendor map[string]T, preferred string) []string {
	var out []string
	seen := map[string]bool{}
	if preferred != "" && preferred != "custom" {
		if _, ok := byVendor[preferred]; ok {
			out = append(out, preferred)
			seen[preferred] = true
		}
	}
	for _, v := range vendorOrder {
		if !seen[v] {
			if _, ok := byVendor[v]; ok {
				out = append(out, v)
				seen[v] = true
			}
		}
	}
	var rest []string
	for v := range byVendor {
		if !seen[v] {
			rest = append(rest, v)
		}
	}
	sort.Strings(rest)
	return append(out, rest...)
}

func orderedVendorKeysAgent[T any](byVendor map[string]T) []string {
	return orderedVendorKeys(byVendor, "")
}

func enrichModelInfo(raw, spec contracts.LLMModelInfo) contracts.LLMModelInfo {
	out := cloneModelInfo(spec)
	out.ID = raw.ID
	if raw.Name != "" {
		out.Name = raw.Name
	}
	if raw.ContextWindow > 0 {
		out.ContextWindow = raw.ContextWindow
	}
	if raw.MaxInputTokens > 0 {
		out.MaxInputTokens = raw.MaxInputTokens
	}
	if raw.MaxOutputTokens > 0 {
		out.MaxOutputTokens = raw.MaxOutputTokens
	}
	if raw.CreatedAt >= minValidCreatedUnix {
		out.CreatedAt = raw.CreatedAt
	}
	return out
}

func mergeModelFields(dst *contracts.LLMModelInfo, src contracts.LLMModelInfo) {
	if dst.Name == "" && src.Name != "" {
		dst.Name = src.Name
	}
	if dst.ContextWindow <= 0 && src.ContextWindow > 0 {
		dst.ContextWindow = src.ContextWindow
	}
	if dst.MaxOutputTokens <= 0 && src.MaxOutputTokens > 0 {
		dst.MaxOutputTokens = src.MaxOutputTokens
	}
	if dst.CreatedAt <= 0 && src.CreatedAt > 0 {
		dst.CreatedAt = src.CreatedAt
	}
}

func normalizeUnixSeconds(ts int64) int64 {
	if ts > 1e11 {
		return ts / 1000
	}
	return ts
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
		return val < cutoff.Year()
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

func loadEmbeddedSeed() CatalogSnapshot {
	seedOnce.Do(func() {
		var parsed CatalogSnapshot
		if len(bytes.TrimSpace(embeddedCatalogSeed)) > 0 {
			_ = json.Unmarshal(embeddedCatalogSeed, &parsed)
		}
		ensureSnapshotMaps(&parsed)
		seedSnapshot = parsed
	})
	return cloneSnapshot(seedSnapshot)
}

func ensureSnapshotMaps(s *CatalogSnapshot) {
	if s.ProviderModels == nil {
		s.ProviderModels = make(map[string][]contracts.LLMModelInfo)
	}
	if s.ByModelID == nil {
		s.ByModelID = make(map[string]contracts.LLMModelInfo)
	}
	if s.ExcludedIDs == nil {
		s.ExcludedIDs = make(map[string]bool)
	}
}

func cloneModelInfo(m contracts.LLMModelInfo) contracts.LLMModelInfo {
	if len(m.ReasoningEfforts) > 0 {
		m.ReasoningEfforts = slices.Clone(m.ReasoningEfforts)
	}
	return m
}

func cloneSnapshot(s CatalogSnapshot) CatalogSnapshot {
	out := CatalogSnapshot{
		ETag:           s.ETag,
		FetchedAt:      s.FetchedAt,
		ProviderModels: make(map[string][]contracts.LLMModelInfo, len(s.ProviderModels)),
		ByModelID:      make(map[string]contracts.LLMModelInfo, len(s.ByModelID)),
		ExcludedIDs:    make(map[string]bool, len(s.ExcludedIDs)),
	}
	for k, list := range s.ProviderModels {
		cloned := make([]contracts.LLMModelInfo, len(list))
		for i, m := range list {
			cloned[i] = cloneModelInfo(m)
		}
		out.ProviderModels[k] = cloned
	}
	for k, m := range s.ByModelID {
		out.ByModelID[k] = cloneModelInfo(m)
	}
	for k, v := range s.ExcludedIDs {
		if v {
			out.ExcludedIDs[k] = true
		}
	}
	return out
}

func buildHTTPClient(proxyURL string) *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if raw := strings.TrimSpace(proxyURL); raw != "" {
		if u, err := url.Parse(raw); err == nil && u.Scheme != "" && u.Host != "" {
			transport.Proxy = http.ProxyURL(u)
		}
	}
	return &http.Client{
		Transport: transport,
		Timeout:   20 * time.Second,
	}
}

func maybeGunzip(raw []byte) ([]byte, error) {
	if len(raw) >= 2 && raw[0] == 0x1f && raw[1] == 0x8b {
		zr, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			return nil, fmt.Errorf("gunzip models.dev payload: %w", err)
		}
		defer zr.Close()
		return io.ReadAll(zr)
	}
	return raw, nil
}

func readCacheFile(path string) (CatalogSnapshot, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return CatalogSnapshot{}, err
	}
	var snap CatalogSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return CatalogSnapshot{}, err
	}
	ensureSnapshotMaps(&snap)
	return snap, nil
}

func writeCacheFile(path string, snap CatalogSnapshot) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	encoded, err := json.Marshal(snap)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, encoded, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

type rawModelsDevProvider struct {
	Models map[string]rawModelsDevModel `json:"models"`
}

type rawModelsDevModel struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Family      string `json:"family"`
	Reasoning   *bool  `json:"reasoning"`
	ToolCall    *bool  `json:"tool_call"`
	ReleaseDate string `json:"release_date"`
	LastUpdated string `json:"last_updated"`
	Status      string `json:"status"`
	Modalities  struct {
		Input  []string `json:"input"`
		Output []string `json:"output"`
	} `json:"modalities"`
	Limit struct {
		Context int `json:"context"`
		Input   int `json:"input"`
		Output  int `json:"output"`
	} `json:"limit"`
}

func parseModelsDevPayload(raw []byte, now time.Time) (*CatalogSnapshot, error) {
	var providersMap map[string]rawModelsDevProvider
	if err := json.Unmarshal(bytes.TrimSpace(raw), &providersMap); err != nil {
		return nil, fmt.Errorf("decode models.dev JSON: %w", err)
	}
	cutoff := now.AddDate(-MaxModelAgeYears, 0, 0)
	snap := &CatalogSnapshot{
		ProviderModels: make(map[string][]contracts.LLMModelInfo),
		ByModelID:      make(map[string]contracts.LLMModelInfo),
		ExcludedIDs:    make(map[string]bool),
	}
	for pk, prov := range providersMap {
		pkLower := strings.ToLower(strings.TrimSpace(pk))
		for mk, rm := range prov.Models {
			id := CleanModelID(rm.ID)
			if id == "" {
				id = CleanModelID(mk)
			}
			if id == "" {
				continue
			}
			status := strings.ToLower(strings.TrimSpace(rm.Status))
			deprecated := status == "deprecated" || status == "retired"
			nonText := (len(rm.Modalities.Input) > 0 && !slices.ContainsFunc(rm.Modalities.Input, func(s string) bool { return strings.EqualFold(s, "text") })) ||
				(len(rm.Modalities.Output) > 0 && !slices.ContainsFunc(rm.Modalities.Output, func(s string) bool { return strings.EqualFold(s, "text") }))
			toolCall := rm.ToolCall != nil && *rm.ToolCall
			relStr, relTime, hasRel := parseReleaseTime(rm.ReleaseDate, rm.LastUpdated)
			tooOld := hasRel && relTime.Before(cutoff)

			base := normalizeBaseSlug(id)
			vendor := CanonicalVendor(id, rm.Family, pkLower)
			if deprecated || nonText || tooOld || !toolCall {
				snap.ExcludedIDs[strings.ToLower(id)] = true
				if base != "" {
					snap.ExcludedIDs[base] = true
				}
				continue
			}
			var created int64
			if hasRel {
				created = relTime.Unix()
			}
			info := contracts.LLMModelInfo{
				ID:              id,
				Name:            strings.TrimSpace(rm.Name),
				Provider:        vendor,
				Family:          strings.TrimSpace(rm.Family),
				ReleaseDate:     relStr,
				ContextWindow:   rm.Limit.Context,
				MaxInputTokens:  rm.Limit.Input,
				MaxOutputTokens: rm.Limit.Output,
				ToolCall:        toolCall,
				Reasoning:       rm.Reasoning != nil && *rm.Reasoning,
				CreatedAt:       created,
			}
			snap.ByModelID[strings.ToLower(id)] = info
			if base != "" {
				if prev, ok := snap.ByModelID[base]; !ok || info.CreatedAt >= prev.CreatedAt {
					snap.ByModelID[base] = info
				}
			}
			if vendor != "" {
				snap.ProviderModels[vendor] = append(snap.ProviderModels[vendor], info)
			}
		}
	}
	for id := range snap.ByModelID {
		delete(snap.ExcludedIDs, id)
	}
	return snap, nil
}

func parseReleaseTime(releaseDate, lastUpdated string) (string, time.Time, bool) {
	for _, cand := range []string{strings.TrimSpace(releaseDate), strings.TrimSpace(lastUpdated)} {
		if cand == "" {
			continue
		}
		for _, layout := range []string{"2006-01-02", time.RFC3339, "2006-01"} {
			if t, err := time.Parse(layout, cand); err == nil {
				return cand, t.UTC(), true
			}
		}
	}
	return "", time.Time{}, false
}
