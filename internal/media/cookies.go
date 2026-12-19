package media

import (
	"os"
	"path/filepath"
	"runtime"
)

// CookieBrowserOption describes a browser profile available for yt-dlp cookie extraction,
// including platform-specific caveats such as Windows Chromium App-Bound Encryption.
type CookieBrowserOption struct {
	ID          string `json:"id"` // safari, chrome, arc, edge, brave, firefox
	Name        string `json:"name"`
	Detected    bool   `json:"detected"`
	ProfilePath string `json:"profile_path,omitempty"`
	Recommended bool   `json:"recommended"`
	Caveat      string `json:"caveat,omitempty"`
}

const windowsChromiumAppBoundCaveat = "Windows Chromium App-Bound Encryption (Chrome 127+ / Edge / Brave) often blocks direct --cookies-from-browser decryption. Prefer Firefox or import an exported cookies.txt file instead."

// DetectCookieBrowsers inspects installed browser profiles on the current OS.
func DetectCookieBrowsers() []CookieBrowserOption {
	home, _ := os.UserHomeDir()
	return DetectCookieBrowsersForOS(runtime.GOOS, home, os.Getenv("LOCALAPPDATA"), os.Getenv("APPDATA"))
}

// DetectCookieBrowsersForOS performs deterministic browser profile detection for a
// target OS and environment directories (used by both production and cross-platform tests).
func DetectCookieBrowsersForOS(goos, homeDir, localAppData, appData string) []CookieBrowserOption {
	switch goos {
	case "darwin":
		return detectDarwinBrowsers(homeDir)
	case "windows":
		return detectWindowsBrowsers(homeDir, localAppData, appData)
	default:
		return detectLinuxBrowsers(homeDir)
	}
}

func detectDarwinBrowsers(homeDir string) []CookieBrowserOption {
	candidates := []struct {
		id     string
		name   string
		paths  []string
		caveat string
	}{
		{
			id:     "chrome",
			name:   "Google Chrome",
			paths:  []string{filepath.Join(homeDir, "Library", "Application Support", "Google", "Chrome")},
			caveat: "macOS may prompt for Keychain access when reading Chrome cookies.",
		},
		{
			id:     "arc",
			name:   "Arc",
			paths:  []string{filepath.Join(homeDir, "Library", "Application Support", "Arc", "User Data")},
			caveat: "macOS may prompt for Keychain access when reading Arc cookies.",
		},
		{
			id:    "firefox",
			name:  "Firefox",
			paths: []string{filepath.Join(homeDir, "Library", "Application Support", "Firefox", "Profiles")},
		},
		{
			id:     "edge",
			name:   "Microsoft Edge",
			paths:  []string{filepath.Join(homeDir, "Library", "Application Support", "Microsoft Edge")},
			caveat: "macOS may prompt for Keychain access when reading Edge cookies.",
		},
		{
			id:     "brave",
			name:   "Brave",
			paths:  []string{filepath.Join(homeDir, "Library", "Application Support", "BraveSoftware", "Brave-Browser")},
			caveat: "macOS may prompt for Keychain access when reading Brave cookies.",
		},
		{
			id:   "safari",
			name: "Safari",
			paths: []string{
				filepath.Join(homeDir, "Library", "Containers", "com.apple.Safari", "Data", "Library", "Cookies", "Cookies.binarycookies"),
				filepath.Join(homeDir, "Library", "Cookies", "Cookies.binarycookies"),
			},
			caveat: "Requires Full Disk Access permission in macOS System Settings.",
		},
	}

	opts := make([]CookieBrowserOption, 0, len(candidates))
	recommendedSet := false
	for _, c := range candidates {
		found := firstExistingPath(c.paths)
		opt := CookieBrowserOption{
			ID:          c.id,
			Name:        c.name,
			Detected:    found != "",
			ProfilePath: found,
			Caveat:      c.caveat,
		}
		// Prefer Firefox or Chrome/Arc first on macOS (Safari requires Full Disk Access).
		if opt.Detected && !recommendedSet && c.id != "safari" {
			opt.Recommended = true
			recommendedSet = true
		}
		opts = append(opts, opt)
	}
	if !recommendedSet {
		for i := range opts {
			if opts[i].Detected {
				opts[i].Recommended = true
				break
			}
		}
	}
	return opts
}

func detectWindowsBrowsers(homeDir, localAppData, appData string) []CookieBrowserOption {
	if localAppData == "" && homeDir != "" {
		localAppData = filepath.Join(homeDir, "AppData", "Local")
	}
	if appData == "" && homeDir != "" {
		appData = filepath.Join(homeDir, "AppData", "Roaming")
	}

	candidates := []struct {
		id     string
		name   string
		paths  []string
		caveat string
	}{
		{
			id:    "firefox",
			name:  "Firefox",
			paths: []string{filepath.Join(appData, "Mozilla", "Firefox", "Profiles")},
		},
		{
			id:     "chrome",
			name:   "Google Chrome",
			paths:  []string{filepath.Join(localAppData, "Google", "Chrome", "User Data")},
			caveat: windowsChromiumAppBoundCaveat,
		},
		{
			id:     "edge",
			name:   "Microsoft Edge",
			paths:  []string{filepath.Join(localAppData, "Microsoft", "Edge", "User Data")},
			caveat: windowsChromiumAppBoundCaveat,
		},
		{
			id:     "brave",
			name:   "Brave",
			paths:  []string{filepath.Join(localAppData, "BraveSoftware", "Brave-Browser", "User Data")},
			caveat: windowsChromiumAppBoundCaveat,
		},
	}

	opts := make([]CookieBrowserOption, 0, len(candidates))
	for _, c := range candidates {
		found := firstExistingPath(c.paths)
		opt := CookieBrowserOption{
			ID:          c.id,
			Name:        c.name,
			Detected:    found != "",
			ProfilePath: found,
			Caveat:      c.caveat,
		}
		// Only recommend Firefox automatically on Windows because Chromium uses App-Bound Encryption.
		if opt.Detected && c.id == "firefox" {
			opt.Recommended = true
		}
		opts = append(opts, opt)
	}
	return opts
}

func detectLinuxBrowsers(homeDir string) []CookieBrowserOption {
	candidates := []struct {
		id    string
		name  string
		paths []string
	}{
		{id: "firefox", name: "Firefox", paths: []string{filepath.Join(homeDir, ".mozilla", "firefox")}},
		{id: "chrome", name: "Google Chrome", paths: []string{filepath.Join(homeDir, ".config", "google-chrome")}},
		{id: "edge", name: "Microsoft Edge", paths: []string{filepath.Join(homeDir, ".config", "microsoft-edge")}},
	}
	opts := make([]CookieBrowserOption, 0, len(candidates))
	recommendedSet := false
	for _, c := range candidates {
		found := firstExistingPath(c.paths)
		opt := CookieBrowserOption{
			ID:          c.id,
			Name:        c.name,
			Detected:    found != "",
			ProfilePath: found,
		}
		if opt.Detected && !recommendedSet {
			opt.Recommended = true
			recommendedSet = true
		}
		opts = append(opts, opt)
	}
	return opts
}

func firstExistingPath(paths []string) string {
	for _, p := range paths {
		if p == "" {
			continue
		}
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}
