package search

import (
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	maxDirectExtractBytes = 2 * 1024 * 1024
	maxExtractRunes       = 50_000
)

var (
	reHTMLTitle          = regexp.MustCompile(`(?is)<title\b[^>]*>(.*?)</title>`)
	reHTMLComment        = regexp.MustCompile(`(?s)<!--.*?-->`)
	reHTMLScript         = regexp.MustCompile(`(?is)<script\b[^>]*>.*?</script>`)
	reHTMLStyle          = regexp.MustCompile(`(?is)<style\b[^>]*>.*?</style>`)
	reHTMLNoscript       = regexp.MustCompile(`(?is)<noscript\b[^>]*>.*?</noscript>`)
	reHTMLSVG            = regexp.MustCompile(`(?is)<svg\b[^>]*>.*?</svg>`)
	reHTMLHead           = regexp.MustCompile(`(?is)<head\b[^>]*>.*?</head>`)
	reHTMLTrailingScript = regexp.MustCompile(`(?is)<(?:script|style|noscript)\b[^>]*>.*$`)
	reHTMLCellTag        = regexp.MustCompile(`(?i)</?(?:td|th)\b[^>]*>`)
	reHTMLBlockTag       = regexp.MustCompile(`(?i)</?(?:p|div|section|article|main|header|footer|aside|nav|h[1-6]|li|ul|ol|tr|blockquote|pre|br|hr|table|dd|dt|figcaption|figure)\b[^>]*>`)
	reHTMLAnyTag         = regexp.MustCompile(`(?s)<[^>]+>`)
	reHorizontalSpace    = regexp.MustCompile(`[^\S\n]+`)
	reExcessiveBlank     = regexp.MustCompile(`\n{3,}`)
)

var rejectedBinaryExts = map[string]struct{}{
	".pdf":   {},
	".doc":   {},
	".docx":  {},
	".xls":   {},
	".xlsx":  {},
	".ppt":   {},
	".pptx":  {},
	".zip":   {},
	".tar":   {},
	".gz":    {},
	".tgz":   {},
	".bz2":   {},
	".xz":    {},
	".rar":   {},
	".7z":    {},
	".exe":   {},
	".dll":   {},
	".dmg":   {},
	".pkg":   {},
	".iso":   {},
	".bin":   {},
	".mp3":   {},
	".mp4":   {},
	".m4a":   {},
	".aac":   {},
	".flac":  {},
	".ogg":   {},
	".wav":   {},
	".avi":   {},
	".mov":   {},
	".mkv":   {},
	".webm":  {},
	".png":   {},
	".jpg":   {},
	".jpeg":  {},
	".gif":   {},
	".webp":  {},
	".bmp":   {},
	".ico":   {},
	".tiff":  {},
	".woff":  {},
	".woff2": {},
	".ttf":   {},
	".otf":   {},
}

func validateHTTPURL(rawURL string) (*url.URL, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return nil, errors.New("search: url is required")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return nil, fmt.Errorf("search: invalid url: %w", err)
	}
	scheme := strings.ToLower(u.Scheme)
	if (scheme != "http" && scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("search: unsupported url scheme %q (only http:// and https:// are allowed)", u.Scheme)
	}
	return u, nil
}

func checkExtractableExtension(u *url.URL) error {
	ext := strings.ToLower(path.Ext(u.Path))
	if ext == "" {
		return nil
	}
	if _, blocked := rejectedBinaryExts[ext]; blocked {
		return fmt.Errorf("search: unsupported binary file extension %q", ext)
	}
	return nil
}

func checkExtractableContentType(contentType string) (isHTML bool, err error) {
	mediaType := strings.ToLower(strings.TrimSpace(strings.Split(contentType, ";")[0]))
	if mediaType == "" {
		return true, nil
	}
	if strings.HasPrefix(mediaType, "image/") ||
		strings.HasPrefix(mediaType, "audio/") ||
		strings.HasPrefix(mediaType, "video/") ||
		strings.HasPrefix(mediaType, "font/") {
		return false, fmt.Errorf("search: unsupported binary content-type %q", mediaType)
	}
	switch mediaType {
	case "application/pdf",
		"application/octet-stream",
		"application/zip",
		"application/gzip",
		"application/x-gzip",
		"application/x-tar",
		"application/x-rar-compressed",
		"application/x-7z-compressed",
		"application/msword",
		"application/vnd.openxmlformats-officedocument.wordprocessingml.document",
		"application/vnd.ms-excel",
		"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
		"application/vnd.ms-powerpoint",
		"application/vnd.openxmlformats-officedocument.presentationml.presentation":
		return false, fmt.Errorf("search: unsupported non-text content-type %q", mediaType)
	}
	if mediaType == "text/html" || mediaType == "application/xhtml+xml" {
		return true, nil
	}
	if strings.HasPrefix(mediaType, "text/") ||
		strings.HasSuffix(mediaType, "+json") ||
		strings.HasSuffix(mediaType, "+xml") ||
		mediaType == "application/json" ||
		mediaType == "application/xml" {
		return false, nil
	}
	return false, fmt.Errorf("search: unsupported non-text content-type %q", mediaType)
}

// DirectExtractURL fetches an HTTP/HTTPS web page directly (bounded to 2 MiB), rejects binary
// extensions and non-text Content-Types, strips scripts/styles/tags, and caps output at 50,000 runes.
func DirectExtractURL(ctx context.Context, httpClient *http.Client, rawURL string) (ExtractResponse, error) {
	u, err := validateHTTPURL(rawURL)
	if err != nil {
		return ExtractResponse{}, err
	}
	if err := checkExtractableExtension(u); err != nil {
		return ExtractResponse{}, err
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: defaultTimeout}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return ExtractResponse{}, fmt.Errorf("search: build extract request: %w", err)
	}
	req.Header.Set("User-Agent", "MediaBrief/1.0")
	req.Header.Set("Accept", "text/html,application/xhtml+xml,text/plain,text/markdown;q=0.9,*/*;q=0.5")

	resp, err := httpClient.Do(req)
	if err != nil {
		return ExtractResponse{}, sanitizeError(fmt.Errorf("search: fetch %s: %w", u.Redacted(), err))
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		return ExtractResponse{}, fmt.Errorf("search: extract HTTP %d from %s", resp.StatusCode, u.Redacted())
	}

	ct := resp.Header.Get("Content-Type")
	isHTML, err := checkExtractableContentType(ct)
	if err != nil {
		return ExtractResponse{}, err
	}

	bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, maxDirectExtractBytes))
	if err != nil {
		return ExtractResponse{}, sanitizeError(fmt.Errorf("search: read %s: %w", u.Redacted(), err))
	}

	if strings.TrimSpace(ct) == "" {
		sniffed := http.DetectContentType(bodyBytes)
		sniffHTML, sniffErr := checkExtractableContentType(sniffed)
		if sniffErr != nil {
			return ExtractResponse{}, sniffErr
		}
		isHTML = sniffHTML
	}

	rawText := string(bodyBytes)
	if !utf8.ValidString(rawText) {
		rawText = strings.ToValidUTF8(rawText, "")
	}

	finalURL := u.String()
	if resp.Request != nil && resp.Request.URL != nil {
		finalURL = resp.Request.URL.String()
	}

	var title, content string
	if isHTML || looksLikeHTML(rawText) {
		title, content = DirectExtractHTML(rawText)
	} else {
		content = normalizeExtractedText(rawText, false)
	}

	return ExtractResponse{
		Provider: "direct",
		URL:      finalURL,
		Title:    title,
		Content:  content,
	}, nil
}

func looksLikeHTML(s string) bool {
	head := strings.ToLower(strings.TrimSpace(s))
	if len(head) > 512 {
		head = head[:512]
	}
	return strings.HasPrefix(head, "<!doctype html") ||
		strings.HasPrefix(head, "<html") ||
		strings.Contains(head, "<body") ||
		strings.Contains(head, "<head")
}

// DirectExtractHTML extracts <title> and readable plain text from raw HTML, stripping scripts,
// styles, noscript blocks, comments, and tags, unescaping HTML entities, and capping at 50,000 runes.
func DirectExtractHTML(rawHTML string) (string, string) {
	var title string
	if m := reHTMLTitle.FindStringSubmatch(rawHTML); len(m) > 1 {
		t := reHTMLAnyTag.ReplaceAllString(m[1], "")
		t = html.UnescapeString(t)
		t = strings.Join(strings.Fields(t), " ")
		title = strings.TrimSpace(t)
	}

	cleaned := reHTMLComment.ReplaceAllString(rawHTML, " ")
	cleaned = reHTMLScript.ReplaceAllString(cleaned, " ")
	cleaned = reHTMLStyle.ReplaceAllString(cleaned, " ")
	cleaned = reHTMLNoscript.ReplaceAllString(cleaned, " ")
	cleaned = reHTMLSVG.ReplaceAllString(cleaned, " ")
	cleaned = reHTMLHead.ReplaceAllString(cleaned, " ")
	cleaned = reHTMLTrailingScript.ReplaceAllString(cleaned, " ")
	cleaned = reHTMLCellTag.ReplaceAllString(cleaned, " ")
	cleaned = reHTMLBlockTag.ReplaceAllString(cleaned, "\n")
	cleaned = reHTMLAnyTag.ReplaceAllString(cleaned, "")
	cleaned = html.UnescapeString(cleaned)

	return title, normalizeExtractedText(cleaned, true)
}

func normalizeExtractedText(s string, collapseSpaces bool) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = strings.ReplaceAll(s, "\u00a0", " ")

	lines := strings.Split(s, "\n")
	for i, line := range lines {
		if collapseSpaces {
			line = reHorizontalSpace.ReplaceAllString(line, " ")
		}
		lines[i] = strings.TrimSpace(line)
	}
	joined := strings.Join(lines, "\n")
	joined = reExcessiveBlank.ReplaceAllString(joined, "\n\n")
	joined = strings.TrimSpace(joined)

	runes := []rune(joined)
	if len(runes) > maxExtractRunes {
		joined = strings.TrimSpace(string(runes[:maxExtractRunes]))
	}
	return joined
}
