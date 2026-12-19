package search

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	anySearchDefaultBaseURL = "https://api.anysearch.com"
	anySearchClientHeader   = "skill/3.1.1"
	maxAnySearchResults     = 10
	maxAnySearchDomains     = 5
	maxResponseBytes        = 4 * 1024 * 1024
)

type anySearchClient struct {
	baseURL    string
	apiKey     string
	envPath    string
	httpClient *http.Client
	timeout    time.Duration
	proxyErr   error

	subMu    sync.Mutex
	subCache map[string]DomainCapability
}

func newAnySearchClient(cfg Config, hc *http.Client, timeout time.Duration, proxyErr error) *anySearchClient {
	baseURL := strings.TrimSpace(cfg.BaseURL)
	if baseURL == "" {
		baseURL = strings.TrimSpace(os.Getenv("ANYSEARCH_API_BASE_URL"))
	}
	if baseURL == "" {
		baseURL = anySearchDefaultBaseURL
	}
	baseURL = strings.TrimRight(baseURL, "/")

	return &anySearchClient{
		baseURL:    baseURL,
		apiKey:     strings.TrimSpace(cfg.APIKey),
		envPath:    strings.TrimSpace(cfg.AnySearchEnvPath),
		httpClient: hc,
		timeout:    timeout,
		proxyErr:   proxyErr,
		subCache:   make(map[string]DomainCapability),
	}
}

func (c *anySearchClient) ProviderID() string {
	return "anysearch"
}

// resolveAPIKey resolves the AnySearch API key in priority order:
// cfg.APIKey -> os.Getenv("ANYSEARCH_API_KEY") -> ~/.agents/skills/anysearch/.env (or cfg.AnySearchEnvPath) -> "" (anonymous).
func (c *anySearchClient) resolveAPIKey() string {
	if c.apiKey != "" {
		return c.apiKey
	}
	if envVal := strings.TrimSpace(os.Getenv("ANYSEARCH_API_KEY")); envVal != "" {
		return envVal
	}
	for _, p := range c.candidateEnvPaths() {
		if key := readAnySearchKeyFromDotEnv(p); key != "" {
			return key
		}
	}
	return ""
}

func (c *anySearchClient) candidateEnvPaths() []string {
	if c.envPath != "" {
		return []string{c.envPath}
	}
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return nil
	}
	return []string{
		filepath.Join(home, ".agents", "skills", "anysearch", ".env"),
		filepath.Join(home, ".agents", "skills", "anysearch", "scripts", ".env"),
	}
}

func readAnySearchKeyFromDotEnv(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var resolved string
	for _, rawLine := range strings.Split(string(data), "\n") {
		line := strings.TrimPrefix(rawLine, "\xef\xbb\xbf")
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		idx := strings.IndexByte(line, '=')
		if idx < 0 {
			continue
		}
		key := strings.TrimSpace(line[:idx])
		val := strings.TrimSpace(line[idx+1:])
		val = strings.TrimSpace(strings.Trim(val, `"'`))
		if key == "ANYSEARCH_API_KEY" && val != "" {
			resolved = val
		}
	}
	return resolved
}

type anySearchEnvelope struct {
	Code      int             `json:"code"`
	Message   string          `json:"message"`
	RequestID string          `json:"request_id"`
	Data      json.RawMessage `json:"data"`
}

func (c *anySearchClient) doJSON(
	ctx context.Context,
	method string,
	endpointPath string,
	queryParams [][2]string,
	payload any,
	apiKey string,
) (json.RawMessage, error) {
	if c.proxyErr != nil {
		return nil, sanitizeError(c.proxyErr, apiKey)
	}

	fullURL := c.baseURL + endpointPath
	if len(queryParams) > 0 {
		u, err := url.Parse(fullURL)
		if err != nil {
			return nil, sanitizeError(fmt.Errorf("anysearch: invalid url: %w", err), apiKey)
		}
		q := u.Query()
		for _, kv := range queryParams {
			q.Add(kv[0], kv[1])
		}
		u.RawQuery = q.Encode()
		fullURL = u.String()
	}

	var bodyReader io.Reader
	if payload != nil {
		rawBody, err := json.Marshal(payload)
		if err != nil {
			return nil, sanitizeError(fmt.Errorf("anysearch: marshal request: %w", err), apiKey)
		}
		bodyReader = bytes.NewReader(rawBody)
	}

	reqCtx := ctx
	var cancel context.CancelFunc
	if c.timeout > 0 {
		reqCtx, cancel = context.WithTimeout(ctx, c.timeout)
		defer cancel()
	}

	req, err := http.NewRequestWithContext(reqCtx, method, fullURL, bodyReader)
	if err != nil {
		return nil, sanitizeError(fmt.Errorf("anysearch: build request: %w", err), apiKey)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Anysearch-Client", anySearchClientHeader)
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, sanitizeError(fmt.Errorf("anysearch: request failed: %w", err), apiKey)
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return nil, sanitizeError(fmt.Errorf("anysearch: read response: %w", err), apiKey)
	}

	var env anySearchEnvelope
	if err := json.Unmarshal(respBytes, &env); err != nil {
		snippet := strings.TrimSpace(string(respBytes))
		if len(snippet) > 300 {
			snippet = snippet[:300]
		}
		if resp.StatusCode >= 400 {
			return nil, sanitizeError(fmt.Errorf("anysearch: HTTP %d: %s", resp.StatusCode, snippet), apiKey)
		}
		return nil, sanitizeError(fmt.Errorf("anysearch: invalid JSON response (HTTP %d): %s", resp.StatusCode, snippet), apiKey)
	}

	if resp.StatusCode >= 400 || env.Code != 0 {
		msg := strings.TrimSpace(env.Message)
		if msg == "" {
			msg = fmt.Sprintf("HTTP %d (code %d)", resp.StatusCode, env.Code)
		}
		if rid := strings.TrimSpace(env.RequestID); rid != "" {
			msg = fmt.Sprintf("%s (request_id: %s)", msg, rid)
		}
		return nil, sanitizeError(fmt.Errorf("anysearch: %s", msg), apiKey)
	}

	return env.Data, nil
}

func (c *anySearchClient) Search(ctx context.Context, req SearchRequest) (SearchResponse, error) {
	apiKey := c.resolveAPIKey()
	query := strings.TrimSpace(req.Query)
	if query == "" {
		return SearchResponse{}, errors.New("anysearch: query is required")
	}

	domain := strings.TrimSpace(req.Domain)
	tag := strings.TrimSpace(req.Tag)
	subDomain := strings.TrimSpace(req.SubDomain)

	if domain != "" && tag == "" && subDomain == "" {
		return SearchResponse{}, errors.New("anysearch: domain requires tag or sub_domain")
	}
	if tag != "" && subDomain != "" && tag != subDomain {
		return SearchResponse{}, errors.New("anysearch: tag and sub_domain must match when both are provided")
	}
	effectiveTag := firstNonEmpty(tag, subDomain)
	if domain != "" && effectiveTag != "" {
		prefix := strings.SplitN(effectiveTag, ".", 2)[0]
		if prefix != domain {
			return SearchResponse{}, fmt.Errorf("anysearch: domain %q must match prefix of tag %q", domain, effectiveTag)
		}
	}

	payload := struct {
		Query      string            `json:"query"`
		Tag        string            `json:"tag,omitempty"`
		Params     map[string]string `json:"params,omitempty"`
		Zone       string            `json:"zone,omitempty"`
		Language   string            `json:"language,omitempty"`
		MaxResults int               `json:"max_results"`
	}{
		Query:      query,
		Tag:        effectiveTag,
		Zone:       strings.TrimSpace(req.Zone),
		Language:   strings.TrimSpace(req.Language),
		MaxResults: clampMaxResults(req.MaxResults, defaultMaxResults, maxAnySearchResults),
	}
	if len(req.Params) > 0 {
		payload.Params = req.Params
	}

	started := time.Now()
	rawData, err := c.doJSON(ctx, http.MethodPost, "/v1/search", nil, payload, apiKey)
	if err != nil {
		return SearchResponse{}, err
	}
	wallElapsed := time.Since(started).Milliseconds()

	var data struct {
		Results []struct {
			Title       string `json:"title"`
			URL         string `json:"url"`
			Content     string `json:"content"`
			Snippet     string `json:"snippet"`
			SiteName    string `json:"site_name"`
			PublishedAt string `json:"published_at"`
		} `json:"results"`
		Metadata struct {
			TotalResults int   `json:"total_results"`
			SearchTimeMS int64 `json:"search_time_ms"`
		} `json:"metadata"`
	}
	if len(rawData) > 0 && string(rawData) != "null" {
		if err := json.Unmarshal(rawData, &data); err != nil {
			return SearchResponse{}, sanitizeError(fmt.Errorf("anysearch: decode search data: %w", err), apiKey)
		}
	}

	hits := make([]SearchHit, 0, len(data.Results))
	for _, r := range data.Results {
		hits = append(hits, SearchHit{
			Title:       strings.TrimSpace(r.Title),
			URL:         strings.TrimSpace(r.URL),
			Snippet:     firstNonEmpty(r.Content, r.Snippet),
			SiteName:    strings.TrimSpace(r.SiteName),
			PublishedAt: strings.TrimSpace(r.PublishedAt),
		})
	}

	total := data.Metadata.TotalResults
	if total <= 0 {
		total = len(hits)
	}
	elapsed := data.Metadata.SearchTimeMS
	if elapsed <= 0 {
		elapsed = wallElapsed
	}

	return SearchResponse{
		Provider:     "anysearch",
		Query:        query,
		Results:      hits,
		TotalResults: total,
		ElapsedMS:    elapsed,
	}, nil
}

func (c *anySearchClient) BatchSearch(ctx context.Context, reqs []SearchRequest) ([]BatchSearchResult, error) {
	return runBatchSearch(ctx, reqs, c.Search)
}

func (c *anySearchClient) Extract(ctx context.Context, rawURL string) (ExtractResponse, error) {
	apiKey := c.resolveAPIKey()
	u, err := validateHTTPURL(rawURL)
	if err != nil {
		return ExtractResponse{}, sanitizeError(err, apiKey)
	}

	payload := struct {
		URL string `json:"url"`
	}{
		URL: u.String(),
	}
	rawData, err := c.doJSON(ctx, http.MethodPost, "/v1/extract", nil, payload, apiKey)
	if err != nil {
		return ExtractResponse{}, err
	}

	var data struct {
		URL     string `json:"url"`
		Title   string `json:"title"`
		Content string `json:"content"`
	}
	if len(rawData) > 0 && string(rawData) != "null" {
		if err := json.Unmarshal(rawData, &data); err != nil {
			return ExtractResponse{}, sanitizeError(fmt.Errorf("anysearch: decode extract data: %w", err), apiKey)
		}
	}

	return ExtractResponse{
		Provider: "anysearch",
		URL:      firstNonEmpty(data.URL, u.String()),
		Title:    strings.TrimSpace(data.Title),
		Content:  data.Content,
	}, nil
}

func (c *anySearchClient) ListSubDomains(ctx context.Context, domains []string) (SubDomainsResponse, error) {
	apiKey := c.resolveAPIKey()

	normalized := make([]string, 0, len(domains))
	seen := make(map[string]struct{}, len(domains))
	for _, d := range domains {
		clean := strings.ToLower(strings.TrimSpace(d))
		if clean == "" {
			continue
		}
		if _, exists := seen[clean]; !exists {
			seen[clean] = struct{}{}
			normalized = append(normalized, clean)
		}
	}
	if len(normalized) < 1 {
		return SubDomainsResponse{}, errors.New("anysearch: at least 1 domain is required")
	}
	if len(normalized) > maxAnySearchDomains {
		return SubDomainsResponse{}, fmt.Errorf("anysearch: ListSubDomains supports a maximum of %d domains (got %d)", maxAnySearchDomains, len(normalized))
	}

	var uncached []string
	c.subMu.Lock()
	for _, d := range normalized {
		if _, ok := c.subCache[d]; !ok {
			uncached = append(uncached, d)
		}
	}
	c.subMu.Unlock()

	if len(uncached) > 0 {
		queryParams := make([][2]string, 0, len(uncached))
		for _, d := range uncached {
			queryParams = append(queryParams, [2]string{"domain", d})
		}
		rawData, err := c.doJSON(ctx, http.MethodGet, "/v1/sub-domains", queryParams, nil, apiKey)
		if err != nil {
			return SubDomainsResponse{}, err
		}

		fetched, err := parseAnySearchSubDomainsData(rawData)
		if err != nil {
			return SubDomainsResponse{}, sanitizeError(err, apiKey)
		}

		c.subMu.Lock()
		fetchedByDomain := make(map[string]DomainCapability, len(fetched))
		for _, capItem := range fetched {
			key := strings.ToLower(strings.TrimSpace(capItem.Domain))
			if key != "" {
				fetchedByDomain[key] = capItem
				c.subCache[key] = cloneDomainCapability(capItem)
			}
		}
		for _, d := range uncached {
			if _, ok := fetchedByDomain[d]; !ok {
				c.subCache[d] = DomainCapability{Domain: d}
			}
		}
		c.subMu.Unlock()
	}

	out := make([]DomainCapability, 0, len(normalized))
	c.subMu.Lock()
	for _, d := range normalized {
		if capItem, ok := c.subCache[d]; ok {
			out = append(out, cloneDomainCapability(capItem))
		}
	}
	c.subMu.Unlock()

	return SubDomainsResponse{
		Provider: "anysearch",
		Domains:  out,
	}, nil
}

func parseAnySearchSubDomainsData(rawData json.RawMessage) ([]DomainCapability, error) {
	if len(rawData) == 0 || string(rawData) == "null" {
		return nil, nil
	}
	var payload struct {
		Domains []struct {
			Domain     string `json:"domain"`
			SubDomains []struct {
				SubDomain   string          `json:"sub_domain"`
				Description string          `json:"description"`
				Params      json.RawMessage `json:"params"`
			} `json:"sub_domains"`
		} `json:"domains"`
	}
	if err := json.Unmarshal(rawData, &payload); err != nil {
		return nil, fmt.Errorf("anysearch: decode sub-domains data: %w", err)
	}

	out := make([]DomainCapability, 0, len(payload.Domains))
	for _, dom := range payload.Domains {
		capItem := DomainCapability{
			Domain:     strings.TrimSpace(dom.Domain),
			SubDomains: make([]SubDomainSpec, 0, len(dom.SubDomains)),
		}
		for _, sd := range dom.SubDomains {
			params, err := parseWireSubDomainParams(sd.Params)
			if err != nil {
				return nil, err
			}
			sort.SliceStable(params, func(i, j int) bool {
				if params[i].SortOrder != params[j].SortOrder {
					return params[i].SortOrder < params[j].SortOrder
				}
				return params[i].Name < params[j].Name
			})
			capItem.SubDomains = append(capItem.SubDomains, SubDomainSpec{
				SubDomain:   strings.TrimSpace(sd.SubDomain),
				Description: strings.TrimSpace(sd.Description),
				Params:      params,
			})
		}
		out = append(out, capItem)
	}
	return out, nil
}

func parseWireSubDomainParams(raw json.RawMessage) ([]SubDomainParamSpec, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return nil, nil
	}

	// Canonical AnySearch REST shape: {"param_name": {"required": true, "description": "...", "sort_order": 1}}
	if trimmed[0] == '{' {
		var objMap map[string]struct {
			Required    bool   `json:"required"`
			Description string `json:"description"`
			SortOrder   int    `json:"sort_order"`
		}
		if err := json.Unmarshal(trimmed, &objMap); err != nil {
			return nil, fmt.Errorf("anysearch: decode sub-domain params map: %w", err)
		}
		params := make([]SubDomainParamSpec, 0, len(objMap))
		for name, info := range objMap {
			params = append(params, SubDomainParamSpec{
				Name:        strings.TrimSpace(name),
				Required:    info.Required,
				Description: strings.TrimSpace(info.Description),
				SortOrder:   info.SortOrder,
			})
		}
		return params, nil
	}

	// Also accept slice shape [{"name": "...", ...}].
	if trimmed[0] == '[' {
		var list []SubDomainParamSpec
		if err := json.Unmarshal(trimmed, &list); err != nil {
			return nil, fmt.Errorf("anysearch: decode sub-domain params array: %w", err)
		}
		return list, nil
	}

	return nil, errors.New("anysearch: invalid sub-domain params schema")
}

func cloneDomainCapability(in DomainCapability) DomainCapability {
	out := DomainCapability{
		Domain: in.Domain,
	}
	if len(in.SubDomains) > 0 {
		out.SubDomains = make([]SubDomainSpec, len(in.SubDomains))
		for i, sd := range in.SubDomains {
			sdCopy := SubDomainSpec{
				SubDomain:   sd.SubDomain,
				Description: sd.Description,
			}
			if len(sd.Params) > 0 {
				sdCopy.Params = make([]SubDomainParamSpec, len(sd.Params))
				copy(sdCopy.Params, sd.Params)
			}
			out.SubDomains[i] = sdCopy
		}
	}
	return out
}

func (c *anySearchClient) Ping(ctx context.Context) (string, error) {
	apiKey := c.resolveAPIKey()
	authMode := "Anonymous"
	if apiKey != "" {
		authMode = "API Key"
	}

	started := time.Now()
	resp, err := c.Search(ctx, SearchRequest{
		Query:      "MediaBrief",
		MaxResults: 1,
	})
	if err != nil {
		return "", sanitizeError(err, apiKey)
	}
	elapsed := resp.ElapsedMS
	if elapsed <= 0 {
		elapsed = time.Since(started).Milliseconds()
	}
	return fmt.Sprintf("AnySearch OK (%s · %dms)", authMode, elapsed), nil
}
