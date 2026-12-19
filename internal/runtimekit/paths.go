package runtimekit

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
)

const DefaultAppName = "MediaBrief"

var (
	// ErrExecDirWriteBlocked indicates a writable path resolved inside the installed binary directory.
	ErrExecDirWriteBlocked = errors.New("runtimekit: refusing writable path inside executable directory")
	// ErrInvalidAppName indicates an app name contains unsafe path characters or traversal segments.
	ErrInvalidAppName = errors.New("runtimekit: invalid app name")
	// ErrMissingBaseDir indicates the OS base directory (home, APPDATA, or LOCALAPPDATA) is missing.
	ErrMissingBaseDir = errors.New("runtimekit: missing OS base directory")
)

// AppDirs holds all OS-isolated directories used by MediaBrief.
type AppDirs struct {
	ConfigDir      string
	DataDir        string
	SessionsDir    string
	ArtifactsDir   string
	ToolsDir       string
	ModelsDir      string
	LogsDir        string
	TracesDir      string
	CheckpointsDir string
}

// EnsureAll creates every directory in AppDirs with private user permissions.
func (d AppDirs) EnsureAll() error {
	dirs := []string{
		d.ConfigDir,
		d.DataDir,
		d.SessionsDir,
		d.ArtifactsDir,
		d.ToolsDir,
		d.ModelsDir,
		d.LogsDir,
		d.TracesDir,
		d.CheckpointsDir,
	}
	for _, dir := range dirs {
		if strings.TrimSpace(dir) == "" {
			return fmt.Errorf("%w: empty directory in AppDirs", ErrMissingBaseDir)
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return fmt.Errorf("runtimekit: create directory %q: %w", dir, err)
		}
	}
	return nil
}

// ResolveDirs resolves OS-native directories for the current host OS and executable path.
func ResolveDirs(appName string) (AppDirs, error) {
	home, _ := os.UserHomeDir()
	var appData, localAppData string
	if runtime.GOOS == "windows" {
		appData = os.Getenv("APPDATA")
		localAppData = os.Getenv("LOCALAPPDATA")
	} else if runtime.GOOS != "darwin" {
		appData = os.Getenv("XDG_CONFIG_HOME")
		localAppData = os.Getenv("XDG_DATA_HOME")
	}

	var execDir string
	if exe, err := os.Executable(); err == nil && exe != "" {
		execDir = filepath.Dir(exe)
	}

	return ResolveDirsForOS(runtime.GOOS, home, appData, localAppData, execDir, appName)
}

// ResolveDirsForOS deterministically resolves OS-native config and local data directories.
// On Windows, appData maps to %APPDATA% and localAppData maps to %LOCALAPPDATA%.
// On Linux/other, appData maps to $XDG_CONFIG_HOME and localAppData maps to $XDG_DATA_HOME.
func ResolveDirsForOS(goos, home, appData, localAppData, execDir, appName string) (AppDirs, error) {
	name, err := sanitizeAppName(appName)
	if err != nil {
		return AppDirs{}, err
	}

	home = strings.TrimSpace(home)
	appData = strings.TrimSpace(appData)
	localAppData = strings.TrimSpace(localAppData)
	execDir = strings.TrimSpace(execDir)

	var configDir, dataDir string
	switch strings.ToLower(strings.TrimSpace(goos)) {
	case "darwin":
		if home == "" {
			return AppDirs{}, fmt.Errorf("%w: home directory required on darwin", ErrMissingBaseDir)
		}
		base := joinPOSIX(home, "Library", "Application Support", name)
		configDir = base
		dataDir = base

	case "windows":
		if appData == "" && home != "" {
			appData = joinWindows(home, "AppData", "Roaming")
		}
		if localAppData == "" && home != "" {
			localAppData = joinWindows(home, "AppData", "Local")
		}
		if appData == "" {
			return AppDirs{}, fmt.Errorf("%w: APPDATA required on windows", ErrMissingBaseDir)
		}
		if localAppData == "" {
			return AppDirs{}, fmt.Errorf("%w: LOCALAPPDATA required on windows", ErrMissingBaseDir)
		}
		configDir = joinWindows(appData, name)
		dataDir = joinWindows(localAppData, name)

	default:
		slug := strings.ToLower(name)
		cfgBase := appData
		if cfgBase == "" {
			if home == "" {
				return AppDirs{}, fmt.Errorf("%w: XDG_CONFIG_HOME or home directory required", ErrMissingBaseDir)
			}
			cfgBase = joinPOSIX(home, ".config")
		}
		dataBase := localAppData
		if dataBase == "" {
			if home == "" {
				return AppDirs{}, fmt.Errorf("%w: XDG_DATA_HOME or home directory required", ErrMissingBaseDir)
			}
			dataBase = joinPOSIX(home, ".local", "share")
		}
		configDir = joinPOSIX(cfgBase, slug)
		dataDir = joinPOSIX(dataBase, slug)
	}

	joinFn := joinPOSIX
	if strings.EqualFold(strings.TrimSpace(goos), "windows") {
		joinFn = joinWindows
	}

	dirs := AppDirs{
		ConfigDir:      configDir,
		DataDir:        dataDir,
		SessionsDir:    joinFn(dataDir, "sessions"),
		ArtifactsDir:   joinFn(dataDir, "artifacts"),
		ToolsDir:       joinFn(dataDir, "tools"),
		ModelsDir:      joinFn(dataDir, "models"),
		LogsDir:        joinFn(dataDir, "logs"),
		TracesDir:      joinFn(dataDir, "traces"),
		CheckpointsDir: joinFn(dataDir, "checkpoints"),
	}

	if execDir != "" {
		for _, candidate := range []string{dirs.ConfigDir, dirs.DataDir} {
			if err := ValidateNotInExecDir(candidate, execDir); err != nil {
				return AppDirs{}, err
			}
		}
	}

	return dirs, nil
}

// ValidateNotInExecDir refuses to allow mutable state inside the executable's directory
// (or enclosing macOS .app bundle when execDir is <Bundle>.app/Contents/MacOS).
func ValidateNotInExecDir(targetPath, execDir string) error {
	targetPath = strings.TrimSpace(targetPath)
	execDir = strings.TrimSpace(execDir)
	if targetPath == "" {
		return fmt.Errorf("%w: target path is empty", ErrExecDirWriteBlocked)
	}
	if execDir == "" {
		return nil
	}

	winMode := isWindowsStylePath(targetPath) || isWindowsStylePath(execDir)
	normTarget := normalizePathForGuard(targetPath, winMode)
	normExec := normalizePathForGuard(execDir, winMode)

	if isSameOrInside(normTarget, normExec, winMode) {
		return fmt.Errorf("%w: target %q is inside executable directory %q", ErrExecDirWriteBlocked, targetPath, execDir)
	}

	// On macOS, writing anywhere inside a signed .app bundle breaks code signing and notarization.
	if !winMode {
		if bundleRoot, ok := macOSAppBundleRoot(normExec); ok && isSameOrInside(normTarget, bundleRoot, false) {
			return fmt.Errorf("%w: target %q is inside macOS app bundle %q", ErrExecDirWriteBlocked, targetPath, bundleRoot)
		}
	}

	// When both paths exist on the host filesystem, also compare symlink-resolved paths
	// (for example /var vs /private/var on macOS).
	if !winMode || runtime.GOOS == "windows" {
		if resolvedTarget, errT := filepath.EvalSymlinks(targetPath); errT == nil {
			if resolvedExec, errE := filepath.EvalSymlinks(execDir); errE == nil {
				rt := normalizePathForGuard(resolvedTarget, winMode)
				re := normalizePathForGuard(resolvedExec, winMode)
				if isSameOrInside(rt, re, winMode) {
					return fmt.Errorf("%w: resolved target %q is inside executable directory %q", ErrExecDirWriteBlocked, resolvedTarget, resolvedExec)
				}
			}
		}
	}

	return nil
}

func sanitizeAppName(appName string) (string, error) {
	trimmed := strings.TrimSpace(appName)
	if trimmed == "" {
		return DefaultAppName, nil
	}
	if trimmed == "." || trimmed == ".." || strings.ContainsAny(trimmed, `/\:`) {
		return "", fmt.Errorf("%w: %q", ErrInvalidAppName, appName)
	}
	return trimmed, nil
}

func isWindowsStylePath(p string) bool {
	if strings.Contains(p, `\`) {
		return true
	}
	return len(p) >= 2 && p[1] == ':' && ((p[0] >= 'A' && p[0] <= 'Z') || (p[0] >= 'a' && p[0] <= 'z'))
}

func normalizePathForGuard(p string, winMode bool) string {
	if winMode {
		slash := strings.ReplaceAll(p, `\`, "/")
		// Preserve UNC prefix (//server/share) across path.Clean.
		isUNC := strings.HasPrefix(slash, "//")
		cleaned := path.Clean(slash)
		if isUNC && !strings.HasPrefix(cleaned, "//") {
			cleaned = "/" + cleaned
		}
		// Keep drive root as "c:" normalized consistently without trailing slash.
		cleaned = strings.TrimRight(cleaned, "/")
		return strings.ToLower(cleaned)
	}
	cleaned := path.Clean(strings.ReplaceAll(p, `\`, "/"))
	if cleaned != "/" {
		cleaned = strings.TrimRight(cleaned, "/")
	}
	return cleaned
}

func isSameOrInside(target, base string, winMode bool) bool {
	if target == "" || base == "" {
		return false
	}
	if target == base {
		return true
	}
	if !winMode && base == "/" {
		return strings.HasPrefix(target, "/")
	}
	return strings.HasPrefix(target, base+"/")
}

func macOSAppBundleRoot(normExec string) (string, bool) {
	lower := strings.ToLower(normExec)
	const suffix = ".app/contents/macos"
	if strings.HasSuffix(lower, suffix) {
		return normExec[:len(normExec)-len("/Contents/MacOS")], true
	}
	return "", false
}

func joinPOSIX(parts ...string) string {
	cleaned := make([]string, 0, len(parts))
	for _, p := range parts {
		if p == "" {
			continue
		}
		cleaned = append(cleaned, strings.ReplaceAll(p, `\`, "/"))
	}
	return path.Clean(strings.Join(cleaned, "/"))
}

func joinWindows(parts ...string) string {
	cleaned := make([]string, 0, len(parts))
	for _, p := range parts {
		if p == "" {
			continue
		}
		cleaned = append(cleaned, strings.ReplaceAll(p, `\`, "/"))
	}
	joined := strings.Join(cleaned, "/")
	isUNC := strings.HasPrefix(joined, "//")
	c := path.Clean(joined)
	if isUNC && !strings.HasPrefix(c, "//") {
		c = "/" + c
	}
	return strings.ReplaceAll(c, "/", `\`)
}
