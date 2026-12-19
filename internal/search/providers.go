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
	"strings"
	"time"

	"github.com/EvilIrving/mediabrief/internal/contracts"
)

const maxProviderResults = 20

type providerClient struct {
	id         string
	spec       contracts.SearchProviderSpec
	baseURL    string
	apiKey     string
	httpClient *http.Client
	timeout    time.Duration
	proxyErr   error
}

func newProviderClient(id string, cfg Config, hc *http.Client, timeout time.Duration, proxyErr error) *providerClient {
	spec, ok := ProviderByID(id)
	if !ok {
		spec, _ = ProviderByID("anysearch")
		id = spec.ID
	}

	baseURL := strings.TrimSpace(cfg.BaseURL)
	if baseURL == "" && id == "searxng" {
		baseURL = strings.TrimSpace(os.Getenv("SEARXNG_BASE_URL"))
	}
	if baseURL == "" {
		baseURL = spec.BaseURL
	}
	baseURL = strings.TrimRight(baseURL, "/")

	return &providerClient{
		id:         id,
		spec:       spec,
		baseURL:    baseURL,
		apiKey:     strings.TrimSpace(cfg.APIKey),
		httpClient: hc,
		timeout:    timeout,
		proxyErr:   proxyErr,
	}
}

func (c *providerClient) ProviderID() string {
	return c.id
}

func (c *providerClient) resolveAPIKey() (string, error) {
	key := c.apiKey
	if key == "" {
		if c.id == "searxng" {
			key = strings.TrimSpace(os.Getenv("SEARXNG_API_KEY"))
		} else if c.spec.EnvKey != "" {
			key = strings.TrimSpace(os.Getenv(c.spec.EnvKey))
		}
	}
	if c.spec.RequiresAPIKey && key == "" {
		return "", fmt.Errorf("search: %s requires an API key (configure search_api_key or %s)", c.spec.NameEN, c.spec.EnvKey)
	}
	return key, nil
}

func (c *providerClient) doHTTP(
	ctx context.Context,
	method string,
	fullURL string,
	headers map[string]string,
	payload any,
	apiKey string,
) ([]byte, int, error) {
	if c.proxyErr != nil {
		return nil, 0, sanitizeError(c.proxyErr, apiKey)
	}

	var bodyReader io.Reader
	if payload != nil {
		rawBody, err := json.Marshal(payload)
		if err != nil {
			return nil, 0, sanitizeError(fmt.Errorf("%s: marshal request: %w", c.id, err), apiKey)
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
		return nil, 0, sanitizeError(fmt.Errorf("%s: build request: %w", c.id, err), apiKey)
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	for k, v := range headers {
		if v != "" {
			req.Header.Set(k, v)
		}
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, 0, sanitizeError(fmt.Errorf("%s: request failed: %w", c.id, err), apiKey)
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return nil, resp.StatusCode, sanitizeError(fmt.Errorf("%s: read response: %w", c.id, err), apiKey)
	}
	if resp.StatusCode >= 400 {
		msg := extractProviderErrorMessage(respBytes)
		if msg == "" {
			msg = strings.TrimSpace(string(respBytes))
			if len(msg) > 300 {
				msg = msg[:300]
			}
		}
		if msg == "" {
			msg = http.StatusText(resp.StatusCode)
		}
		return nil, resp.StatusCode, sanitizeError(fmt.Errorf("%s: HTTP %d: %s", c.id, resp.StatusCode, msg), apiKey)
	}
	return respBytes, resp.StatusCode, nil
}

func extractProviderErrorMessage(raw []byte) string {
	var generic map[string]any
	if err := json.Unmarshal(raw, &generic); err != nil {
		return ""
	}
	for _, k := range []string{"message", "msg", "detail", "error"} {
		switch v := generic[k].(type) {
		case string:
			if strings.TrimSpace(v) != "" {
				return strings.TrimSpace(v)
			}
		case map[string]any:
			if m, ok := v["message"].(string); ok && strings.TrimSpace(m) != "" {
				return strings.TrimSpace(m)
			}
		}
	}
	return ""
}

func (c *providerClient) Search(ctx context.Context, req SearchRequest) (SearchResponse, error) {
	query := strings.TrimSpace(req.Query)
	if query == "" {
		return SearchResponse{}, fmt.Errorf("%s: query is required", c.id)
	}
	apiKey, err := c.resolveAPIKey()
	if err != nil {
		return SearchResponse{}, err
	}

	req.Query = query
	maxResults := clampMaxResults(req.MaxResults, defaultMaxResults, maxProviderResults)
	started := time.Now()

	var resp SearchResponse
	switch c.id {
	case "bocha":
		resp, err = c.searchBocha(ctx, req, maxResults, apiKey)
	case "tavily":
		resp, err = c.searchTavily(ctx, req, maxResults, apiKey)
	case "exa":
		resp, err = c.searchExa(ctx, req, maxResults, apiKey)
	case "brave":
		resp, err = c.searchBrave(ctx, req, maxResults, apiKey)
	case "serper":
		resp, err = c.searchSerper(ctx, req, maxResults, apiKey)
	case "searxng":
		resp, err = c.searchSearXNG(ctx, req, maxResults, apiKey)
	default:
		return SearchResponse{}, fmt.Errorf("search: unsupported provider %q", c.id)
	}
	if err != nil {
		return SearchResponse{}, sanitizeError(err, apiKey)
	}

	resp.Provider = c.id
	resp.Query = query
	if resp.TotalResults <= 0 {
		resp.TotalResults = len(resp.Results)
	}
	if resp.ElapsedMS <= 0 {
		resp.ElapsedMS = time.Since(started).Milliseconds()
	}
	return resp, nil
}

func (c *providerClient) searchBocha(ctx context.Context, req SearchRequest, maxResults int, apiKey string) (SearchResponse, error) {
	payload := struct {
		Query     string `json:"query"`
		Freshness string `json:"freshness"`
		Summary   bool   `json:"summary"`
		Count     int    `json:"count"`
	}{
		Query:     req.Query,
		Freshness: firstNonEmpty(req.Freshness, "noLimit"),
		Summary:   true,
		Count:     maxResults,
	}

	rawBytes, _, err := c.doHTTP(ctx, http.MethodPost, c.baseURL+"/v1/web-search", map[string]string{
		"Authorization": "Bearer " + apiKey,
	}, payload, apiKey)
	if err != nil {
		return SearchResponse{}, err
	}

	var env struct {
		Code    int    `json:"code"`
		Msg     string `json:"msg"`
		Message string `json:"message"`
		Data    struct {
			WebPages struct {
				TotalEstimatedMatches int `json:"totalEstimatedMatches"`
				Value                 []struct {
					Name          string `json:"name"`
					URL           string `json:"url"`
					Summary       string `json:"summary"`
					Snippet       string `json:"snippet"`
					SiteName      string `json:"siteName"`
					DatePublished string `json:"datePublished"`
				} `json:"value"`
			} `json:"webPages"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rawBytes, &env); err != nil {
		return SearchResponse{}, fmt.Errorf("bocha: decode response: %w", err)
	}
	if env.Code != 0 && env.Code != 200 {
		msg := firstNonEmpty(env.Message, env.Msg, fmt.Sprintf("error code %d", env.Code))
		return SearchResponse{}, fmt.Errorf("bocha: %s", msg)
	}

	hits := make([]SearchHit, 0, len(env.Data.WebPages.Value))
	for _, item := range env.Data.WebPages.Value {
		hits = append(hits, SearchHit{
			Title:       strings.TrimSpace(item.Name),
			URL:         strings.TrimSpace(item.URL),
			Snippet:     firstNonEmpty(item.Summary, item.Snippet),
			SiteName:    strings.TrimSpace(item.SiteName),
			PublishedAt: strings.TrimSpace(item.DatePublished),
		})
	}
	return SearchResponse{
		Results:      hits,
		TotalResults: env.Data.WebPages.TotalEstimatedMatches,
	}, nil
}

func (c *providerClient) searchTavily(ctx context.Context, req SearchRequest, maxResults int, apiKey string) (SearchResponse, error) {
	payload := struct {
		Query       string `json:"query"`
		MaxResults  int    `json:"max_results"`
		SearchDepth string `json:"search_depth"`
	}{
		Query:       req.Query,
		MaxResults:  maxResults,
		SearchDepth: "basic",
	}

	rawBytes, _, err := c.doHTTP(ctx, http.MethodPost, c.baseURL+"/search", map[string]string{
		"Authorization": "Bearer " + apiKey,
	}, payload, apiKey)
	if err != nil {
		return SearchResponse{}, err
	}

	var parsed struct {
		Results []struct {
			Title         string `json:"title"`
			URL           string `json:"url"`
			Content       string `json:"content"`
			PublishedDate string `json:"published_date"`
		} `json:"results"`
	}
	if err := json.Unmarshal(rawBytes, &parsed); err != nil {
		return SearchResponse{}, fmt.Errorf("tavily: decode response: %w", err)
	}

	hits := make([]SearchHit, 0, len(parsed.Results))
	for _, r := range parsed.Results {
		hits = append(hits, SearchHit{
			Title:       strings.TrimSpace(r.Title),
			URL:         strings.TrimSpace(r.URL),
			Snippet:     strings.TrimSpace(r.Content),
			PublishedAt: strings.TrimSpace(r.PublishedDate),
		})
	}
	return SearchResponse{Results: hits}, nil
}

func (c *providerClient) searchExa(ctx context.Context, req SearchRequest, maxResults int, apiKey string) (SearchResponse, error) {
	type textOpts struct {
		MaxCharacters int `json:"maxCharacters"`
	}
	type contentsOpts struct {
		Text textOpts `json:"text"`
	}
	payload := struct {
		Query      string       `json:"query"`
		NumResults int          `json:"numResults"`
		Contents   contentsOpts `json:"contents"`
	}{
		Query:      req.Query,
		NumResults: maxResults,
		Contents: contentsOpts{
			Text: textOpts{MaxCharacters: 800},
		},
	}

	rawBytes, _, err := c.doHTTP(ctx, http.MethodPost, c.baseURL+"/search", map[string]string{
		"x-api-key": apiKey,
	}, payload, apiKey)
	if err != nil {
		return SearchResponse{}, err
	}

	var parsed struct {
		Results []struct {
			Title         string   `json:"title"`
			URL           string   `json:"url"`
			Text          string   `json:"text"`
			Highlights    []string `json:"highlights"`
			PublishedDate string   `json:"publishedDate"`
		} `json:"results"`
	}
	if err := json.Unmarshal(rawBytes, &parsed); err != nil {
		return SearchResponse{}, fmt.Errorf("exa: decode response: %w", err)
	}

	hits := make([]SearchHit, 0, len(parsed.Results))
	for _, r := range parsed.Results {
		hits = append(hits, SearchHit{
			Title:       strings.TrimSpace(r.Title),
			URL:         strings.TrimSpace(r.URL),
			Snippet:     firstNonEmpty(r.Text, strings.Join(r.Highlights, " ")),
			PublishedAt: strings.TrimSpace(r.PublishedDate),
		})
	}
	return SearchResponse{Results: hits}, nil
}

func (c *providerClient) searchBrave(ctx context.Context, req SearchRequest, maxResults int, apiKey string) (SearchResponse, error) {
	u, err := url.Parse(c.baseURL + "/web/search")
	if err != nil {
		return SearchResponse{}, fmt.Errorf("brave: invalid base url: %w", err)
	}
	q := u.Query()
	q.Set("q", req.Query)
	q.Set("count", fmt.Sprintf("%d", maxResults))
	if lang := strings.TrimSpace(req.Language); lang != "" {
		q.Set("search_lang", lang)
	}
	if fresh := strings.TrimSpace(req.Freshness); fresh != "" {
		q.Set("freshness", fresh)
	}
	u.RawQuery = q.Encode()

	rawBytes, _, err := c.doHTTP(ctx, http.MethodGet, u.String(), map[string]string{
		"X-Subscription-Token": apiKey,
	}, nil, apiKey)
	if err != nil {
		return SearchResponse{}, err
	}

	var parsed struct {
		Web struct {
			Results []struct {
				Title       string `json:"title"`
				URL         string `json:"url"`
				Description string `json:"description"`
				Age         string `json:"age"`
				PageAge     string `json:"page_age"`
				Profile     struct {
					Name string `json:"name"`
				} `json:"profile"`
			} `json:"results"`
		} `json:"web"`
	}
	if err := json.Unmarshal(rawBytes, &parsed); err != nil {
		return SearchResponse{}, fmt.Errorf("brave: decode response: %w", err)
	}

	hits := make([]SearchHit, 0, len(parsed.Web.Results))
	for _, r := range parsed.Web.Results {
		hits = append(hits, SearchHit{
			Title:       strings.TrimSpace(r.Title),
			URL:         strings.TrimSpace(r.URL),
			Snippet:     strings.TrimSpace(r.Description),
			SiteName:    strings.TrimSpace(r.Profile.Name),
			PublishedAt: firstNonEmpty(r.Age, r.PageAge),
		})
	}
	return SearchResponse{Results: hits}, nil
}

func (c *providerClient) searchSerper(ctx context.Context, req SearchRequest, maxResults int, apiKey string) (SearchResponse, error) {
	payload := struct {
		Q   string `json:"q"`
		Num int    `json:"num"`
		HL  string `json:"hl,omitempty"`
		GL  string `json:"gl,omitempty"`
	}{
		Q:   req.Query,
		Num: maxResults,
		HL:  strings.TrimSpace(req.Language),
		GL:  strings.TrimSpace(req.Zone),
	}

	rawBytes, _, err := c.doHTTP(ctx, http.MethodPost, c.baseURL+"/search", map[string]string{
		"X-API-KEY": apiKey,
	}, payload, apiKey)
	if err != nil {
		return SearchResponse{}, err
	}

	var parsed struct {
		KnowledgeGraph *struct {
			Title           string `json:"title"`
			Type            string `json:"type"`
			Website         string `json:"website"`
			Description     string `json:"description"`
			DescriptionLink string `json:"descriptionLink"`
		} `json:"knowledgeGraph"`
		Organic []struct {
			Title   string `json:"title"`
			Link    string `json:"link"`
			Snippet string `json:"snippet"`
			Date    string `json:"date"`
		} `json:"organic"`
	}
	if err := json.Unmarshal(rawBytes, &parsed); err != nil {
		return SearchResponse{}, fmt.Errorf("serper: decode response: %w", err)
	}

	organicURLs := make(map[string]struct{}, len(parsed.Organic))
	for _, o := range parsed.Organic {
		if link := strings.TrimSpace(o.Link); link != "" {
			organicURLs[link] = struct{}{}
		}
	}

	hits := make([]SearchHit, 0, len(parsed.Organic)+1)
	if kg := parsed.KnowledgeGraph; kg != nil {
		kgTitle := strings.TrimSpace(kg.Title)
		kgDesc := strings.TrimSpace(kg.Description)
		kgURL := firstNonEmpty(kg.Website, kg.DescriptionLink)
		if kgTitle != "" && kgDesc != "" {
			_, duplicate := organicURLs[kgURL]
			if kgURL == "" || !duplicate {
				hits = append(hits, SearchHit{
					Title:    kgTitle,
					URL:      kgURL,
					Snippet:  kgDesc,
					SiteName: firstNonEmpty(kg.Type, "Knowledge Graph"),
				})
			}
		}
	}

	for _, o := range parsed.Organic {
		hits = append(hits, SearchHit{
			Title:       strings.TrimSpace(o.Title),
			URL:         strings.TrimSpace(o.Link),
			Snippet:     strings.TrimSpace(o.Snippet),
			PublishedAt: strings.TrimSpace(o.Date),
		})
	}
	return SearchResponse{Results: hits}, nil
}

func (c *providerClient) searchSearXNG(ctx context.Context, req SearchRequest, maxResults int, apiKey string) (SearchResponse, error) {
	u, err := url.Parse(c.baseURL + "/search")
	if err != nil {
		return SearchResponse{}, fmt.Errorf("searxng: invalid base url: %w", err)
	}
	q := u.Query()
	q.Set("q", req.Query)
	q.Set("format", "json")
	if lang := strings.TrimSpace(req.Language); lang != "" {
		q.Set("language", lang)
	}
	u.RawQuery = q.Encode()

	headers := map[string]string{}
	if apiKey != "" {
		headers["Authorization"] = "Bearer " + apiKey
	}

	rawBytes, _, err := c.doHTTP(ctx, http.MethodGet, u.String(), headers, nil, apiKey)
	if err != nil {
		return SearchResponse{}, err
	}

	var parsed struct {
		NumberOfResults int `json:"number_of_results"`
		Results         []struct {
			Title         string `json:"title"`
			URL           string `json:"url"`
			Content       string `json:"content"`
			PublishedDate string `json:"publishedDate"`
			Engine        string `json:"engine"`
		} `json:"results"`
	}
	if err := json.Unmarshal(rawBytes, &parsed); err != nil {
		return SearchResponse{}, fmt.Errorf("searxng: decode response: %w", err)
	}

	total := parsed.NumberOfResults
	if total <= 0 {
		total = len(parsed.Results)
	}

	limit := len(parsed.Results)
	if maxResults > 0 && limit > maxResults {
		limit = maxResults
	}
	hits := make([]SearchHit, 0, limit)
	for _, r := range parsed.Results[:limit] {
		hits = append(hits, SearchHit{
			Title:       strings.TrimSpace(r.Title),
			URL:         strings.TrimSpace(r.URL),
			Snippet:     strings.TrimSpace(r.Content),
			SiteName:    strings.TrimSpace(r.Engine),
			PublishedAt: strings.TrimSpace(r.PublishedDate),
		})
	}
	return SearchResponse{
		Results:      hits,
		TotalResults: total,
	}, nil
}

func (c *providerClient) BatchSearch(ctx context.Context, reqs []SearchRequest) ([]BatchSearchResult, error) {
	return runBatchSearch(ctx, reqs, c.Search)
}

func (c *providerClient) Extract(ctx context.Context, rawURL string) (ExtractResponse, error) {
	u, err := validateHTTPURL(rawURL)
	if err != nil {
		return ExtractResponse{}, err
	}

	switch c.id {
	case "tavily":
		apiKey, err := c.resolveAPIKey()
		if err != nil {
			return ExtractResponse{}, err
		}
		resp, err := c.extractTavily(ctx, u.String(), apiKey)
		if err != nil {
			return ExtractResponse{}, sanitizeError(err, apiKey)
		}
		return resp, nil

	case "exa":
		apiKey, err := c.resolveAPIKey()
		if err != nil {
			return ExtractResponse{}, err
		}
		resp, err := c.extractExa(ctx, u.String(), apiKey)
		if err != nil {
			return ExtractResponse{}, sanitizeError(err, apiKey)
		}
		return resp, nil

	default:
		resp, err := DirectExtractURL(ctx, c.httpClient, u.String())
		if err != nil {
			return ExtractResponse{}, sanitizeError(err, c.apiKey)
		}
		resp.Provider = c.id
		return resp, nil
	}
}

func (c *providerClient) extractTavily(ctx context.Context, targetURL, apiKey string) (ExtractResponse, error) {
	payload := struct {
		URLs []string `json:"urls"`
	}{
		URLs: []string{targetURL},
	}

	rawBytes, _, err := c.doHTTP(ctx, http.MethodPost, c.baseURL+"/extract", map[string]string{
		"Authorization": "Bearer " + apiKey,
	}, payload, apiKey)
	if err != nil {
		return ExtractResponse{}, err
	}

	var parsed struct {
		Results []struct {
			URL        string `json:"url"`
			Title      string `json:"title"`
			RawContent string `json:"raw_content"`
		} `json:"results"`
	}
	if err := json.Unmarshal(rawBytes, &parsed); err != nil {
		return ExtractResponse{}, fmt.Errorf("tavily: decode extract response: %w", err)
	}

	if len(parsed.Results) > 0 && strings.TrimSpace(parsed.Results[0].RawContent) != "" {
		r := parsed.Results[0]
		return ExtractResponse{
			Provider: "tavily",
			URL:      firstNonEmpty(r.URL, targetURL),
			Title:    strings.TrimSpace(r.Title),
			Content:  r.RawContent,
		}, nil
	}

	fallback, err := DirectExtractURL(ctx, c.httpClient, targetURL)
	if err != nil {
		return ExtractResponse{}, err
	}
	fallback.Provider = "tavily"
	return fallback, nil
}

func (c *providerClient) extractExa(ctx context.Context, targetURL, apiKey string) (ExtractResponse, error) {
	payload := struct {
		URLs []string `json:"urls"`
		Text bool     `json:"text"`
	}{
		URLs: []string{targetURL},
		Text: true,
	}

	rawBytes, _, err := c.doHTTP(ctx, http.MethodPost, c.baseURL+"/contents", map[string]string{
		"x-api-key": apiKey,
	}, payload, apiKey)
	if err != nil {
		return ExtractResponse{}, err
	}

	var parsed struct {
		Results []struct {
			Title string `json:"title"`
			URL   string `json:"url"`
			Text  string `json:"text"`
		} `json:"results"`
	}
	if err := json.Unmarshal(rawBytes, &parsed); err != nil {
		return ExtractResponse{}, fmt.Errorf("exa: decode contents response: %w", err)
	}
	if len(parsed.Results) == 0 || strings.TrimSpace(parsed.Results[0].Text) == "" {
		return ExtractResponse{}, errors.New("exa: empty extracted content")
	}

	r := parsed.Results[0]
	return ExtractResponse{
		Provider: "exa",
		URL:      firstNonEmpty(r.URL, targetURL),
		Title:    strings.TrimSpace(r.Title),
		Content:  r.Text,
	}, nil
}

func (c *providerClient) ListSubDomains(_ context.Context, _ []string) (SubDomainsResponse, error) {
	return SubDomainsResponse{
		Provider: c.id,
	}, nil
}

func (c *providerClient) Ping(ctx context.Context) (string, error) {
	apiKey, err := c.resolveAPIKey()
	if err != nil {
		return "", err
	}
	started := time.Now()
	resp, err := c.Search(ctx, SearchRequest{
		Query:      "test",
		MaxResults: 1,
	})
	if err != nil {
		return "", sanitizeError(err, apiKey)
	}
	elapsed := resp.ElapsedMS
	if elapsed <= 0 {
		elapsed = time.Since(started).Milliseconds()
	}
	return fmt.Sprintf("%s OK (%dms)", c.spec.NameEN, elapsed), nil
}
