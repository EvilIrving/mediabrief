package llm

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
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/EvilIrving/mediabrief/internal/contracts"
)

//go:generate go run ./cmd/gen_catalog_seed

//go:embed catalog_seed.json
var embeddedCatalogSeed []byte

const (
	DefaultModelsDevURL  = "https://models.dev/api.json"
	catalogCacheFilename = "models_dev_cache.json"
	catalogUserAgent     = "MediaBrief/2.0"
)

type CatalogSnapshot struct {
	ETag           string                              `json:"etag,omitempty"`
	FetchedAt      time.Time                           `json:"fetched_at,omitempty"`
	ProviderModels map[string][]contracts.LLMModelInfo `json:"provider_models"`
	ByModelID      map[string]contracts.LLMModelInfo   `json:"by_model_id"`
	ExcludedIDs    map[string]bool                     `json:"excluded_ids,omitempty"`
}

type CatalogOptions struct {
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
	defaultCatalogOnce sync.Once
	defaultCatalogInst *Catalog

	seedOnce     sync.Once
	seedSnapshot CatalogSnapshot
)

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

func DefaultCatalog() *Catalog {
	defaultCatalogOnce.Do(func() {
		defaultCatalogInst = NewCatalog(CatalogOptions{})
	})
	return defaultCatalogInst
}

func NewCatalog(opts CatalogOptions) *Catalog {
	endpoint := strings.TrimSpace(opts.Endpoint)
	if endpoint == "" {
		endpoint = DefaultModelsDevURL
	}
	customClient := opts.HTTPClient != nil
	normProxy := strings.TrimSpace(opts.ProxyURL)
	hc := opts.HTTPClient
	if hc == nil {
		hc = buildCatalogHTTPClient(normProxy)
	}
	c := &Catalog{
		endpoint:     endpoint,
		cacheDir:     strings.TrimSpace(opts.CacheDir),
		customClient: customClient,
		proxyURL:     normProxy,
		httpClient:   hc,
		nowFn:        opts.Now,
		snap:         loadEmbeddedSeed(),
	}
	if c.cacheDir != "" {
		if diskSnap, err := readCatalogCacheFile(filepath.Join(c.cacheDir, catalogCacheFilename)); err == nil {
			if len(diskSnap.ByModelID) > 0 || len(diskSnap.ProviderModels) > 0 {
				c.snap = diskSnap
			}
		}
	}
	return c
}

func buildCatalogHTTPClient(proxyURL string) *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if raw := strings.TrimSpace(proxyURL); raw != "" {
		if u, err := url.Parse(raw); err == nil && u.Scheme != "" && u.Host != "" {
			transport.Proxy = http.ProxyURL(u)
		}
	}
	return &http.Client{
		Transport: transport,
		Timeout:   30 * time.Second,
	}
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
	c.httpClient = buildCatalogHTTPClient(norm)
}

func (c *Catalog) nowTime() time.Time {
	if c != nil && c.nowFn != nil {
		return c.nowFn()
	}
	return time.Time{}
}

func (c *Catalog) nowUTC() time.Time {
	if t := c.nowTime(); !t.IsZero() {
		return t.UTC()
	}
	return time.Now().UTC()
}

func (c *Catalog) ETag() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.snap.ETag
}

func (c *Catalog) FetchedAt() time.Time {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.snap.FetchedAt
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

	fetchedAt := c.nowUTC()
	if resp.StatusCode == http.StatusNotModified {
		c.mu.Lock()
		c.snap.FetchedAt = fetchedAt
		if newETag := strings.TrimSpace(resp.Header.Get("ETag")); newETag != "" {
			c.snap.ETag = newETag
		}
		snapToSave := cloneSnapshot(c.snap)
		c.mu.Unlock()

		if c.cacheDir != "" {
			_ = writeCatalogCacheFile(filepath.Join(c.cacheDir, catalogCacheFilename), snapToSave)
		}
		return nil
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("models.dev returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	rawBody, err := io.ReadAll(io.LimitReader(resp.Body, 32*1024*1024))
	if err != nil {
		return fmt.Errorf("read models.dev response: %w", err)
	}
	rawBody, err = maybeGunzipBytes(rawBody)
	if err != nil {
		return fmt.Errorf("gunzip models.dev response: %w", err)
	}

	parsed, err := ParseModelsDevJSON(rawBody, c.nowTime())
	if err != nil {
		return err
	}
	parsed.ETag = strings.TrimSpace(resp.Header.Get("ETag"))
	parsed.FetchedAt = fetchedAt

	c.mu.Lock()
	c.snap = *parsed
	snapToSave := cloneSnapshot(c.snap)
	c.mu.Unlock()

	if c.cacheDir != "" {
		if err := writeCatalogCacheFile(filepath.Join(c.cacheDir, catalogCacheFilename), snapToSave); err != nil {
			return err
		}
	}
	return nil
}

func (c *Catalog) ProviderModels(providerID string) []contracts.LLMModelInfo {
	if c == nil {
		return nil
	}
	pid := strings.ToLower(strings.TrimSpace(providerID))
	c.mu.RLock()
	list := c.snap.ProviderModels[pid]
	if len(list) == 0 {
		c.mu.RUnlock()
		return nil
	}
	out := make([]contracts.LLMModelInfo, len(list))
	for i, m := range list {
		out[i] = cloneModelInfo(m)
	}
	c.mu.RUnlock()
	return out
}

func (c *Catalog) ResolveModel(providerID, modelID string) (contracts.LLMModelInfo, bool) {
	if c == nil {
		return contracts.LLMModelInfo{}, false
	}
	rawID := strings.TrimSpace(modelID)
	if rawID == "" {
		return contracts.LLMModelInfo{}, false
	}
	pid := strings.ToLower(strings.TrimSpace(providerID))
	stripped := strings.TrimPrefix(rawID, "models/")
	lowerRaw := strings.ToLower(rawID)
	lowerStripped := strings.ToLower(stripped)
	baseLower := baseModelSlug(lowerStripped)

	c.mu.RLock()
	defer c.mu.RUnlock()

	if pid != "" {
		for _, m := range c.snap.ProviderModels[pid] {
			if strings.EqualFold(m.ID, rawID) || strings.EqualFold(m.ID, stripped) {
				return cloneModelInfo(m), true
			}
		}
	}
	for _, key := range []string{lowerRaw, lowerStripped, baseLower} {
		if key == "" {
			continue
		}
		if m, ok := c.snap.ByModelID[key]; ok {
			out := cloneModelInfo(m)
			if pid != "" && out.Provider == "" {
				out.Provider = pid
			}
			return out, true
		}
	}
	return contracts.LLMModelInfo{}, false
}

func (c *Catalog) FilterAndEnrichModels(providerID string, raw []contracts.LLMModelInfo, now time.Time) []contracts.LLMModelInfo {
	pid := strings.ToLower(strings.TrimSpace(providerID))
	refNow := effectiveNow(now)
	cutoff := refNow.AddDate(-2, 0, 0)

	deduped := make([]contracts.LLMModelInfo, 0, len(raw))
	indexByID := make(map[string]int, len(raw))
	for _, item := range raw {
		id := strings.TrimSpace(item.ID)
		if id == "" {
			continue
		}
		item.ID = id
		item.Name = strings.TrimSpace(item.Name)
		item.Provider = strings.TrimSpace(item.Provider)
		item.CreatedAt = normalizeUnixSeconds(item.CreatedAt)
		if idx, exists := indexByID[id]; exists {
			mergeExplicitModelFields(&deduped[idx], item)
			continue
		}
		indexByID[id] = len(deduped)
		deduped = append(deduped, cloneModelInfo(item))
	}

	c.mu.RLock()
	snap := c.snap
	providerList := snap.ProviderModels[pid]
	providerHasCatalog := len(providerList) > 0
	providerMap := make(map[string]contracts.LLMModelInfo, len(providerList))
	for _, pm := range providerList {
		providerMap[strings.ToLower(pm.ID)] = pm
	}

	kept := make([]contracts.LLMModelInfo, 0, len(deduped))
	for _, m := range deduped {
		stripped := strings.TrimPrefix(m.ID, "models/")
		fullLower := strings.ToLower(m.ID)
		lower := strings.ToLower(stripped)
		baseID := baseModelSlug(lower)

		if snap.ExcludedIDs[fullLower] || snap.ExcludedIDs[lower] || snap.ExcludedIDs[baseID] {
			continue
		}

		catSpec, known := lookupInSnapshotMaps(providerMap, snap.ByModelID, fullLower, lower, baseID)
		if known {
			if !catSpec.ToolCall {
				continue
			}
			m = enrichModelFromCatalog(m, catSpec)
		} else {
			if isNonChatModality(fullLower, baseID) {
				continue
			}
			if hasDateSlugBefore(baseID, cutoff) {
				continue
			}
			if m.CreatedAt >= minValidCreatedUnix {
				if time.Unix(m.CreatedAt, 0).UTC().Before(cutoff) {
					continue
				}
			} else if providerHasCatalog && !IsPresetModel(m.ID) {
				continue
			}
		}

		if m.Provider == "" && pid != "" {
			m.Provider = pid
		}
		kept = append(kept, m)
	}
	c.mu.RUnlock()

	rankProviderModels(pid, kept, nil)
	return kept
}

func lookupInSnapshotMaps(
	providerMap map[string]contracts.LLMModelInfo,
	byModelID map[string]contracts.LLMModelInfo,
	keys ...string,
) (contracts.LLMModelInfo, bool) {
	for _, k := range keys {
		if k == "" {
			continue
		}
		if m, ok := providerMap[k]; ok {
			return m, true
		}
	}
	for _, k := range keys {
		if k == "" {
			continue
		}
		if m, ok := byModelID[k]; ok {
			return m, true
		}
	}
	return contracts.LLMModelInfo{}, false
}

func mergeExplicitModelFields(dst *contracts.LLMModelInfo, src contracts.LLMModelInfo) {
	if dst.Name == "" && src.Name != "" {
		dst.Name = src.Name
	}
	if dst.Provider == "" && src.Provider != "" {
		dst.Provider = src.Provider
	}
	if dst.ContextWindow <= 0 && src.ContextWindow > 0 {
		dst.ContextWindow = src.ContextWindow
	}
	if dst.MaxInputTokens <= 0 && src.MaxInputTokens > 0 {
		dst.MaxInputTokens = src.MaxInputTokens
	}
	if dst.MaxOutputTokens <= 0 && src.MaxOutputTokens > 0 {
		dst.MaxOutputTokens = src.MaxOutputTokens
	}
	if dst.CreatedAt <= 0 && src.CreatedAt > 0 {
		dst.CreatedAt = src.CreatedAt
	}
}

func enrichModelFromCatalog(raw, spec contracts.LLMModelInfo) contracts.LLMModelInfo {
	out := cloneModelInfo(spec)
	out.ID = raw.ID
	if raw.Name != "" {
		out.Name = raw.Name
	}
	if raw.Provider != "" {
		out.Provider = raw.Provider
	} else {
		out.Provider = ""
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
	if raw.CreatedAt > 0 {
		out.CreatedAt = raw.CreatedAt
	}
	return out
}

type rawModelsDevProvider struct {
	ID     string                       `json:"id"`
	Name   string                       `json:"name"`
	Models map[string]rawModelsDevModel `json:"models"`
}

type rawModelsDevModel struct {
	ID               string          `json:"id"`
	Name             string          `json:"name"`
	Family           string          `json:"family"`
	Attachment       *bool           `json:"attachment"`
	Reasoning        *bool           `json:"reasoning"`
	ReasoningOptions []struct {
		Type   string   `json:"type"`
		Values []string `json:"values"`
		Min    int      `json:"min"`
		Max    int      `json:"max"`
	} `json:"reasoning_options"`
	ToolCall         *bool           `json:"tool_call"`
	Interleaved      json.RawMessage `json:"interleaved"`
	StructuredOutput *bool           `json:"structured_output"`
	Temperature      *bool           `json:"temperature"`
	ReleaseDate      string          `json:"release_date"`
	LastUpdated      string          `json:"last_updated"`
	Status           string          `json:"status"`
	CanonicalModelID string          `json:"canonical_model_id"`
	Modalities       struct {
		Input  []string `json:"input"`
		Output []string `json:"output"`
	} `json:"modalities"`
	Limit struct {
		Context int `json:"context"`
		Input   int `json:"input"`
		Output  int `json:"output"`
	} `json:"limit"`
}

func ParseModelsDevJSON(raw []byte, now time.Time) (*CatalogSnapshot, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("empty models.dev JSON payload")
	}

	var providersMap map[string]rawModelsDevProvider
	if err := json.Unmarshal(trimmed, &providersMap); err != nil {
		return nil, fmt.Errorf("decode models.dev JSON: %w", err)
	}

	refNow := effectiveNow(now)
	cutoff := refNow.AddDate(-2, 0, 0)

	builtInSpecs := Providers()
	ourKeyToSpec := make(map[string]contracts.LLMProviderSpec)
	for _, spec := range builtInSpecs {
		for _, k := range spec.ModelsDevKeys {
			ourKeyToSpec[strings.ToLower(strings.TrimSpace(k))] = spec
		}
	}

	snap := &CatalogSnapshot{
		ProviderModels: make(map[string][]contracts.LLMModelInfo, len(builtInSpecs)),
		ByModelID:      make(map[string]contracts.LLMModelInfo),
		ExcludedIDs:    make(map[string]bool),
	}

	firstPartyActive := make(map[string]bool)
	firstPartyExcluded := make(map[string]bool)
	firstPartyLifecycleDead := make(map[string]bool)

	providerKeys := make([]string, 0, len(providersMap))
	for pk := range providersMap {
		providerKeys = append(providerKeys, pk)
	}
	sort.Strings(providerKeys)

	for _, spec := range builtInSpecs {
		var collected []contracts.LLMModelInfo
		seenInProvider := make(map[string]int)
		nativeFlags := make(map[string]bool)

		for _, mdKey := range spec.ModelsDevKeys {
			rawProv, ok := providersMap[mdKey]
			if !ok {
				rawProv, ok = providersMap[strings.ToLower(mdKey)]
			}
			if !ok {
				continue
			}

			modelKeys := make([]string, 0, len(rawProv.Models))
			for mk := range rawProv.Models {
				modelKeys = append(modelKeys, mk)
			}
			sort.Strings(modelKeys)

			for _, mk := range modelKeys {
				rm := rawProv.Models[mk]
				info, deprecated, nonText, tooOld := convertRawModelsDevEntry(mk, rm, spec.ID, cutoff)
				if info.ID == "" {
					continue
				}
				lowerID := strings.ToLower(info.ID)
				baseID := baseModelSlug(lowerID)
				isNative := isNativeToSpec(spec, rm, info)

				if deprecated || nonText || tooOld {
					if isNative {
						firstPartyExcluded[lowerID] = true
						firstPartyExcluded[baseID] = true
						firstPartyLifecycleDead[lowerID] = true
						firstPartyLifecycleDead[baseID] = true
					}
					continue
				}

				if !info.ToolCall {
					if isNative {
						firstPartyExcluded[lowerID] = true
						firstPartyExcluded[baseID] = true
					}
				} else if isNative {
					firstPartyActive[lowerID] = true
					firstPartyActive[baseID] = true
				}

				upsertByModelID(snap.ByModelID, lowerID, info, true)
				if baseID != lowerID && isNative {
					upsertByModelID(snap.ByModelID, baseID, info, true)
				}

				if !info.ToolCall {
					continue
				}

				if isNative {
					nativeFlags[lowerID] = true
				}
				if idx, exists := seenInProvider[lowerID]; exists {
					if modelRichnessScore(info) > modelRichnessScore(collected[idx]) {
						collected[idx] = info
					}
					continue
				}
				seenInProvider[lowerID] = len(collected)
				collected = append(collected, info)
			}
		}

		filteredCollected := make([]contracts.LLMModelInfo, 0, len(collected))
		for _, m := range collected {
			lowerID := strings.ToLower(m.ID)
			baseID := baseModelSlug(lowerID)
			if (firstPartyExcluded[lowerID] && !firstPartyActive[lowerID]) ||
				(firstPartyExcluded[baseID] && !firstPartyActive[baseID]) {
				continue
			}
			filteredCollected = append(filteredCollected, m)
		}

		rankProviderModels(spec.ID, filteredCollected, nativeFlags)
		if len(filteredCollected) > 0 {
			snap.ProviderModels[spec.ID] = filteredCollected
		}
	}

	for _, pk := range providerKeys {
		pkLower := strings.ToLower(strings.TrimSpace(pk))
		_, isBuiltInKey := ourKeyToSpec[pkLower]
		rawProv := providersMap[pk]

		modelKeys := make([]string, 0, len(rawProv.Models))
		for mk := range rawProv.Models {
			modelKeys = append(modelKeys, mk)
		}
		sort.Strings(modelKeys)

		for _, mk := range modelKeys {
			rm := rawProv.Models[mk]
			info, deprecated, nonText, tooOld := convertRawModelsDevEntry(mk, rm, pkLower, cutoff)
			if info.ID == "" {
				continue
			}
			lowerID := strings.ToLower(info.ID)
			baseID := baseModelSlug(lowerID)

			if deprecated || nonText || tooOld || !info.ToolCall {
				if !firstPartyActive[lowerID] {
					snap.ExcludedIDs[lowerID] = true
				}
				if baseID != "" && !firstPartyActive[baseID] {
					snap.ExcludedIDs[baseID] = true
				}
			}

			if deprecated || nonText || tooOld || isBuiltInKey {
				continue
			}

			canonOrg := canonicalOrg(rm.CanonicalModelID)
			if canonOrg == "" || canonOrg == pkLower || strings.HasPrefix(pkLower, canonOrg+"-") {
				upsertByModelID(snap.ByModelID, lowerID, info, false)
				if baseID != lowerID {
					upsertByModelID(snap.ByModelID, baseID, info, false)
				}
			}
		}
	}

	for id := range firstPartyExcluded {
		if !firstPartyActive[id] {
			snap.ExcludedIDs[id] = true
		}
	}
	for id := range firstPartyLifecycleDead {
		if !firstPartyActive[id] {
			delete(snap.ByModelID, id)
		}
	}
	for id := range firstPartyActive {
		delete(snap.ExcludedIDs, id)
	}

	return snap, nil
}

func convertRawModelsDevEntry(
	mapKey string,
	rm rawModelsDevModel,
	providerID string,
	cutoff time.Time,
) (info contracts.LLMModelInfo, deprecated, nonText, tooOld bool) {
	id := strings.TrimSpace(rm.ID)
	if id == "" {
		id = strings.TrimSpace(mapKey)
	}
	if id == "" {
		return contracts.LLMModelInfo{}, false, false, false
	}

	status := strings.ToLower(strings.TrimSpace(rm.Status))
	deprecated = status == "deprecated" || status == "retired"

	nonText = (len(rm.Modalities.Input) > 0 && !containsStringFold(rm.Modalities.Input, "text")) ||
		(len(rm.Modalities.Output) > 0 && !containsStringFold(rm.Modalities.Output, "text"))

	relStr, relTime, hasRelTime := parseModelReleaseTime(rm.ReleaseDate, rm.LastUpdated)
	tooOld = hasRelTime && relTime.Before(cutoff)

	supportsTemp := true
	if rm.Temperature != nil {
		supportsTemp = *rm.Temperature
	}
	toolCall := rm.ToolCall != nil && *rm.ToolCall
	structuredOut := rm.StructuredOutput != nil && *rm.StructuredOutput
	attachment := rm.Attachment != nil && *rm.Attachment
	reasoning := rm.Reasoning != nil && *rm.Reasoning

	var (
		toggle     bool
		efforts    []string
		minBudget  int
		maxBudget  int
		seenEffort = make(map[string]bool)
	)
	for _, opt := range rm.ReasoningOptions {
		switch strings.ToLower(strings.TrimSpace(opt.Type)) {
		case "toggle":
			toggle = true
		case "effort":
			for _, v := range opt.Values {
				val := strings.ToLower(strings.TrimSpace(v))
				if val != "" && !seenEffort[val] {
					seenEffort[val] = true
					efforts = append(efforts, val)
				}
			}
		case "budget_tokens":
			if opt.Min > 0 {
				minBudget = opt.Min
			}
			if opt.Max > 0 {
				maxBudget = opt.Max
			}
		}
	}

	reasoningField := parseInterleavedField(rm.Interleaved)
	var createdAt int64
	if hasRelTime {
		createdAt = relTime.UTC().Unix()
	}

	info = contracts.LLMModelInfo{
		ID:                  id,
		Name:                strings.TrimSpace(rm.Name),
		Provider:            providerID,
		Family:              strings.TrimSpace(rm.Family),
		ReleaseDate:         relStr,
		ContextWindow:       rm.Limit.Context,
		MaxInputTokens:      rm.Limit.Input,
		MaxOutputTokens:     rm.Limit.Output,
		ToolCall:            toolCall,
		StructuredOutput:    structuredOut,
		SupportsAttachment:  attachment,
		SupportsTemperature: supportsTemp,
		Reasoning:           reasoning,
		ReasoningToggle:     toggle,
		ReasoningEfforts:    efforts,
		ReasoningMinBudget:  minBudget,
		ReasoningMaxBudget:  maxBudget,
		ReasoningField:      reasoningField,
		CreatedAt:           createdAt,
	}
	return info, deprecated, nonText, tooOld
}

func parseInterleavedField(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	var b bool
	if err := json.Unmarshal(trimmed, &b); err == nil {
		return ""
	}
	var obj struct {
		Field string `json:"field"`
	}
	if err := json.Unmarshal(trimmed, &obj); err == nil {
		return strings.TrimSpace(obj.Field)
	}
	return ""
}

func parseModelReleaseTime(releaseDate, lastUpdated string) (string, time.Time, bool) {
	for _, candidate := range []string{strings.TrimSpace(releaseDate), strings.TrimSpace(lastUpdated)} {
		if candidate == "" {
			continue
		}
		for _, layout := range []string{"2006-01-02", time.RFC3339, "2006-01"} {
			if t, err := time.Parse(layout, candidate); err == nil {
				return candidate, t.UTC(), true
			}
		}
	}
	return "", time.Time{}, false
}

func upsertByModelID(byID map[string]contracts.LLMModelInfo, key string, candidate contracts.LLMModelInfo, builtInPriority bool) {
	if key == "" {
		return
	}
	existing, exists := byID[key]
	if !exists {
		byID[key] = cloneModelInfo(candidate)
		return
	}
	if !builtInPriority && isBuiltInProviderID(existing.Provider) && !isBuiltInProviderID(candidate.Provider) {
		return
	}
	if builtInPriority && !isBuiltInProviderID(existing.Provider) && isBuiltInProviderID(candidate.Provider) {
		byID[key] = cloneModelInfo(candidate)
		return
	}
	if candidate.ToolCall != existing.ToolCall {
		if candidate.ToolCall {
			byID[key] = cloneModelInfo(candidate)
		}
		return
	}
	if candidate.CreatedAt != existing.CreatedAt {
		if candidate.CreatedAt > existing.CreatedAt {
			byID[key] = cloneModelInfo(candidate)
		}
		return
	}
	if modelRichnessScore(candidate) > modelRichnessScore(existing) {
		byID[key] = cloneModelInfo(candidate)
	}
}

func isBuiltInProviderID(pid string) bool {
	_, ok := ProviderByID(pid)
	return ok
}

func modelRichnessScore(m contracts.LLMModelInfo) int {
	score := 0
	if m.ContextWindow > 0 {
		score += 2
	}
	if m.MaxInputTokens > 0 {
		score++
	}
	if m.MaxOutputTokens > 0 {
		score += 2
	}
	if len(m.ReasoningEfforts) > 0 {
		score += 3
	}
	if m.ReasoningMaxBudget > 0 {
		score++
	}
	if m.ReasoningField != "" {
		score++
	}
	if m.Family != "" {
		score++
	}
	return score
}

func canonicalOrg(canonicalID string) string {
	c := strings.ToLower(strings.TrimSpace(canonicalID))
	if slash := strings.IndexByte(c, '/'); slash > 0 {
		return c[:slash]
	}
	return ""
}

func isNativeToSpec(spec contracts.LLMProviderSpec, rm rawModelsDevModel, info contracts.LLMModelInfo) bool {
	if org := canonicalOrg(rm.CanonicalModelID); org != "" {
		for _, k := range spec.ModelsDevKeys {
			baseKey := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(k)), "-cn")
			if org == baseKey {
				return true
			}
		}
		if spec.ID == "doubao" && strings.Contains(org, "seed") {
			return true
		}
		return false
	}
	return isLikelyNativeModelForSpec(spec, info)
}

func isLikelyNativeModelForSpec(spec contracts.LLMProviderSpec, info contracts.LLMModelInfo) bool {
	if strings.Contains(info.ID, "/") {
		return false
	}
	fam := strings.ToLower(strings.TrimSpace(info.Family))
	idLower := strings.ToLower(strings.TrimSpace(info.ID))
	for _, m := range spec.Models {
		if strings.EqualFold(m, info.ID) {
			return true
		}
	}
	tokens := []string{spec.ID}
	for _, m := range spec.Models {
		ml := strings.ToLower(strings.TrimSpace(m))
		if dash := strings.IndexAny(ml, "-."); dash > 0 {
			tokens = append(tokens, ml[:dash])
		}
	}
	if spec.ID == "doubao" {
		tokens = append(tokens, "seed")
	}
	if spec.ID == "mistral" {
		tokens = append(tokens, "ministral", "codestral", "voxtral")
	}
	for _, tok := range tokens {
		if tok != "" && (strings.HasPrefix(idLower, tok) || (fam != "" && strings.HasPrefix(fam, tok))) {
			return true
		}
	}
	return false
}

func hasVerticalDomainSuffix(id string) bool {
	lower := strings.ToLower(strings.TrimSpace(id))
	return strings.HasSuffix(lower, "-healthcare") || strings.HasSuffix(lower, "-legal")
}

func rankProviderModels(providerID string, models []contracts.LLMModelInfo, nativeFlags map[string]bool) {
	spec, hasSpec := ProviderByID(providerID)
	var curatedRank map[string]int
	if hasSpec && len(spec.Models) > 0 {
		curatedRank = make(map[string]int, len(spec.Models))
		for i, cm := range spec.Models {
			curatedRank[strings.ToLower(strings.TrimSpace(cm))] = i
		}
	}

	tierOf := func(m contracts.LLMModelInfo) int {
		lower := strings.ToLower(m.ID)
		if len(curatedRank) > 0 {
			if _, ok := curatedRank[lower]; ok {
				return 0
			}
		}
		if hasSpec && !strings.Contains(m.ID, "/") && !hasVerticalDomainSuffix(m.ID) {
			isNative := false
			if nativeFlags != nil {
				isNative = nativeFlags[lower]
			} else {
				isNative = isLikelyNativeModelForSpec(spec, m)
			}
			if isNative {
				return 1
			}
		}
		return 2
	}

	sort.SliceStable(models, func(i, j int) bool {
		ti := tierOf(models[i])
		tj := tierOf(models[j])
		if ti != tj {
			return ti < tj
		}
		if ti == 0 {
			return curatedRank[strings.ToLower(models[i].ID)] < curatedRank[strings.ToLower(models[j].ID)]
		}
		if models[i].CreatedAt != models[j].CreatedAt {
			return models[i].CreatedAt > models[j].CreatedAt
		}
		return models[i].ID > models[j].ID
	})
}

func baseModelSlug(lowerID string) string {
	base := strings.TrimSpace(lowerID)
	if slash := strings.LastIndexByte(base, '/'); slash >= 0 {
		base = base[slash+1:]
	}
	if at := strings.IndexByte(base, '@'); at > 0 {
		base = base[:at]
	}
	return base
}

func containsStringFold(list []string, target string) bool {
	for _, s := range list {
		if strings.EqualFold(strings.TrimSpace(s), target) {
			return true
		}
	}
	return false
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

func maybeGunzipBytes(raw []byte) ([]byte, error) {
	if len(raw) >= 2 && raw[0] == 0x1f && raw[1] == 0x8b {
		zr, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			return nil, err
		}
		defer zr.Close()
		return io.ReadAll(io.LimitReader(zr, 64*1024*1024))
	}
	return raw, nil
}

func readCatalogCacheFile(path string) (CatalogSnapshot, error) {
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

func writeCatalogCacheFile(path string, snap CatalogSnapshot) error {
	data, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal catalog cache: %w", err)
	}
	data = append(data, '\n')
	return writeCatalogAtomic(path, data, 0o600)
}

func writeCatalogAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create catalog cache dir %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".models-dev-*")
	if err != nil {
		return fmt.Errorf("create catalog temp file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if runtime.GOOS != "windows" {
		if err := tmp.Chmod(perm); err != nil {
			_ = tmp.Close()
			return err
		}
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}

	attempts := 1
	if runtime.GOOS == "windows" {
		attempts = 5
	}
	var lastErr error
	for i := 0; i < attempts; i++ {
		if err := os.Rename(tmpPath, path); err == nil {
			lastErr = nil
			break
		} else {
			lastErr = err
			if i+1 < attempts {
				time.Sleep(time.Duration(i+1) * 20 * time.Millisecond)
			}
		}
	}
	if lastErr != nil {
		return fmt.Errorf("rename catalog cache to %s: %w", path, lastErr)
	}
	if runtime.GOOS != "windows" {
		_ = os.Chmod(path, perm)
	}
	cleanup = false
	return nil
}
