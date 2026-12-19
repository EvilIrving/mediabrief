package media

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDetectPlatform(t *testing.T) {
	cases := []struct {
		url       string
		extractor string
		want      string
	}{
		{"https://www.youtube.com/watch?v=dQw4w9WgXcQ", "", "youtube"},
		{"https://youtu.be/abc123", "", "youtube"},
		{"https://www.bilibili.com/video/BV1xx411c7mD", "", "bilibili"},
		{"https://b23.tv/xyz", "", "bilibili"},
		{"https://www.xiaoyuzhoufm.com/episode/12345", "", "xiaoyuzhou"},
		{"https://www.tiktok.com/@user/video/999", "", "tiktok"},
		{"https://example.com/media.mp4", "BiliBili", "bilibili"},
		{"https://example.com/podcast/ep1", "", "generic"},
	}
	for _, tc := range cases {
		got := DetectPlatform(tc.url, tc.extractor)
		if got != tc.want {
			t.Errorf("DetectPlatform(%q, %q) = %q, want %q", tc.url, tc.extractor, got, tc.want)
		}
	}
}

func TestClassifyYTDLPError(t *testing.T) {
	cases := []struct {
		name   string
		url    string
		stderr string
		want   ErrorKind
	}{
		{
			name:   "youtube bot check needs cookie",
			url:    "https://www.youtube.com/watch?v=abc",
			stderr: "ERROR: [youtube] abc: Sign in to confirm you're not a bot. Use --cookies-from-browser or --cookies for the authentication.",
			want:   ErrKindNeedCookie,
		},
		{
			name:   "bilibili 412 needs cookie",
			url:    "https://www.bilibili.com/video/BV1xx",
			stderr: "ERROR: [BiliBili] BV1xx: Unable to download JSON metadata: HTTP Error 412: Precondition Failed",
			want:   ErrKindNeedCookie,
		},
		{
			name:   "http 403 forbidden needs cookie",
			url:    "https://www.tiktok.com/@a/video/1",
			stderr: "ERROR: HTTP Error 403: Forbidden",
			want:   ErrKindNeedCookie,
		},
		{
			name:   "http 429 rate limited",
			url:    "https://www.youtube.com/watch?v=abc",
			stderr: "ERROR: [youtube] abc: HTTP Error 429: Too Many Requests",
			want:   ErrKindRateLimited,
		},
		{
			name:   "geo blocked",
			url:    "https://www.youtube.com/watch?v=abc",
			stderr: "ERROR: [youtube] abc: The uploader has not made this video available in your country",
			want:   ErrKindGeoBlocked,
		},
		{
			name:   "nsig extractor breakage needs yt-dlp update",
			url:    "https://www.youtube.com/watch?v=abc",
			stderr: "ERROR: [youtube] abc: nsig extraction failed: Some formats may be missing",
			want:   ErrKindNeedYTDLPUpdate,
		},
		{
			name:   "unsupported url",
			url:    "https://example.com/no-video",
			stderr: "ERROR: Unsupported URL: https://example.com/no-video",
			want:   ErrKindUnsupported,
		},
		{
			name:   "video unavailable",
			url:    "https://www.youtube.com/watch?v=deleted",
			stderr: "ERROR: [youtube] deleted: Video unavailable",
			want:   ErrKindUnavailable,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			me := ClassifyYTDLPError(tc.stderr, tc.url)
			if me.Kind != tc.want {
				t.Errorf("Kind = %q, want %q (msg=%q)", me.Kind, tc.want, me.Message)
			}
			if me.Hint == "" {
				t.Errorf("expected actionable Hint for %q", tc.want)
			}
		})
	}
}

func newTestClientWithFakeYTDLP(t *testing.T, runFn func(context.Context, string, []string, ExecOptions) (ExecResult, error)) *Client {
	t.Helper()
	toolsDir := t.TempDir()
	tk := NewToolkit(toolsDir)
	tk.DisableSystemLookup = true
	// Seed fake yt-dlp & ffmpeg files in ToolsDir so Lookup finds them.
	for _, id := range []string{ToolYTDLP, ToolFFmpeg} {
		p := tk.PrivateBinaryPath(id)
		if err := WriteFileAtomic(p, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return &Client{Toolkit: tk, RunFn: runFn}
}

func TestProbeURL_SuccessAndFailure(t *testing.T) {
	probeJSON := `{
		"id": "dQw4w9WgXcQ",
		"webpage_url": "https://www.youtube.com/watch?v=dQw4w9WgXcQ",
		"extractor": "youtube",
		"title": "Sample Tech Talk",
		"channel": "Go Conf",
		"duration": 612.5,
		"language": "en",
		"subtitles": {
			"en": [{"ext": "json3"}, {"ext": "vtt"}],
			"zh-Hans": [{"ext": "vtt"}],
			"live_chat": [{"ext": "json"}]
		},
		"automatic_captions": {
			"en": [{"ext": "vtt"}]
		}
	}`

	var gotArgs []string
	client := newTestClientWithFakeYTDLP(t, func(_ context.Context, _ string, args []string, _ ExecOptions) (ExecResult, error) {
		gotArgs = append([]string(nil), args...)
		return ExecResult{Stdout: probeJSON}, nil
	})

	res, err := client.ProbeURL(context.Background(), "https://youtu.be/dQw4w9WgXcQ", YTDLPOptions{
		CookieBrowser: "chrome",
		ProxyURL:      "http://127.0.0.1:7890",
	})
	if err != nil {
		t.Fatalf("ProbeURL error: %v", err)
	}
	if res.Platform != "youtube" || res.Title != "Sample Tech Talk" || res.Channel != "Go Conf" || res.DurationSec != 612.5 {
		t.Errorf("unexpected ProbeResult: %+v", res)
	}
	if !res.HasSubtitles || len(res.ManualSubtitles) != 2 || len(res.AutoSubtitles) != 1 {
		t.Errorf("unexpected subtitle tracks (live_chat should be excluded): manual=%+v auto=%+v", res.ManualSubtitles, res.AutoSubtitles)
	}
	joinedArgs := strings.Join(gotArgs, " ")
	if !strings.Contains(joinedArgs, "--cookies-from-browser chrome") || !strings.Contains(joinedArgs, "--proxy http://127.0.0.1:7890") {
		t.Errorf("expected cookie & proxy args in %q", joinedArgs)
	}
	if strings.Contains(joinedArgs, "player_client=") {
		t.Errorf("authenticated YouTube call must not override player_client: %q", joinedArgs)
	}

	// Unauthenticated YouTube includes fallback player_client args and classifies cookie error properly when all fail.
	var unauthArgs []string
	errClient := newTestClientWithFakeYTDLP(t, func(_ context.Context, _ string, args []string, _ ExecOptions) (ExecResult, error) {
		unauthArgs = append([]string(nil), args...)
		return ExecResult{
			Stderr:   "ERROR: [youtube] xyz: Sign in to confirm you're not a bot",
			ExitCode: 1,
		}, errors.New("exit 1")
	})
	_, err = errClient.ProbeURL(context.Background(), "https://www.youtube.com/watch?v=xyz", YTDLPOptions{})
	if !strings.Contains(strings.Join(unauthArgs, " "), "--extractor-args youtube:player_client=default,ios_producer,web_embedded") {
		t.Errorf("expected unauthenticated YouTube fallback player_client args in %v", unauthArgs)
	}
	var me *MediaError
	if !errors.As(err, &me) || me.Kind != ErrKindNeedCookie {
		t.Fatalf("expected MediaError(need_cookie), got %v", err)
	}
}

func TestFetchSubtitles_SelectsPreferredAndParses(t *testing.T) {
	client := newTestClientWithFakeYTDLP(t, func(_ context.Context, _ string, args []string, _ ExecOptions) (ExecResult, error) {
		var outTpl string
		for i := 0; i < len(args)-1; i++ {
			if args[i] == "-o" {
				outTpl = args[i+1]
			}
		}
		tmpDir := filepath.Dir(outTpl)
		if err := os.WriteFile(filepath.Join(tmpDir, "sub.info.json"), []byte(`{"id":"vid1","title":"Demo Video","channel":"Chan","extractor":"youtube","duration":42}`), 0o644); err != nil {
			return ExecResult{}, err
		}
		if err := os.WriteFile(filepath.Join(tmpDir, "sub.en.vtt"), []byte("WEBVTT\n\n00:00.000 --> 00:02.000\nEnglish fallback\n"), 0o644); err != nil {
			return ExecResult{}, err
		}
		if err := os.WriteFile(filepath.Join(tmpDir, "sub.zh-Hans.json3"), []byte(`{"events":[{"tStartMs":0,"dDurationMs":3000,"segs":[{"utf8":"你好，MediaBrief"}]}]}`), 0o644); err != nil {
			return ExecResult{}, err
		}
		return ExecResult{}, nil
	})

	bundle, err := client.FetchSubtitles(context.Background(), "https://www.youtube.com/watch?v=vid1", YTDLPOptions{
		PreferredLangs: []string{"zh-Hans", "en"},
	})
	if err != nil {
		t.Fatalf("FetchSubtitles error: %v", err)
	}
	if bundle.Meta.Title != "Demo Video" || bundle.Meta.Language != "zh-Hans" || bundle.Meta.SourceMethod != "subtitles" {
		t.Errorf("unexpected meta: %+v", bundle.Meta)
	}
	if bundle.RawText != "你好，MediaBrief" || len(bundle.Segments) != 1 {
		t.Errorf("unexpected transcript: raw=%q segs=%+v", bundle.RawText, bundle.Segments)
	}
}

func TestDownloadAudio_AndNormalizeToWAV16k(t *testing.T) {
	outDir := t.TempDir()
	client := newTestClientWithFakeYTDLP(t, func(_ context.Context, name string, args []string, _ ExecOptions) (ExecResult, error) {
		base := strings.ToLower(filepath.Base(name))
		if strings.HasPrefix(base, "yt-dlp") {
			if err := os.WriteFile(filepath.Join(outDir, "audio.m4a"), []byte("fake-m4a"), 0o644); err != nil {
				return ExecResult{}, err
			}
			if err := os.WriteFile(filepath.Join(outDir, "audio.info.json"), []byte(`{"id":"ep1","title":"Podcast Ep 1","extractor":"xiaoyuzhou","duration":120}`), 0o644); err != nil {
				return ExecResult{}, err
			}
			return ExecResult{}, nil
		}
		if strings.HasPrefix(base, "ffmpeg") {
			// Verify 16k mono PCM flags and write temp output file.
			joined := strings.Join(args, " ")
			for _, flag := range []string{"-vn", "-ac 1", "-ar 16000", "-c:a pcm_s16le"} {
				if !strings.Contains(joined, flag) {
					t.Errorf("ffmpeg missing flag %q in %q", flag, joined)
				}
			}
			tmpOut := args[len(args)-1]
			if err := os.WriteFile(tmpOut, []byte("RIFFfakewav"), 0o644); err != nil {
				return ExecResult{}, err
			}
			return ExecResult{}, nil
		}
		return ExecResult{}, errors.New("unexpected binary: " + name)
	})

	audioPath, meta, err := client.DownloadAudio(context.Background(), "https://www.xiaoyuzhoufm.com/episode/ep1", outDir, YTDLPOptions{})
	if err != nil {
		t.Fatalf("DownloadAudio error: %v", err)
	}
	if filepath.Base(audioPath) != "audio.m4a" || meta.Platform != "xiaoyuzhou" || meta.Title != "Podcast Ep 1" {
		t.Errorf("unexpected DownloadAudio result: path=%q meta=%+v", audioPath, meta)
	}
	sidecar, ok := LoadAudioSidecarMeta(audioPath)
	if !ok || sidecar.ID != "ep1" || sidecar.Platform != "xiaoyuzhou" || sidecar.Title != "Podcast Ep 1" || sidecar.DurationSec != 120 {
		t.Errorf("unexpected LoadAudioSidecarMeta: ok=%v sidecar=%+v", ok, sidecar)
	}

	wavOut := filepath.Join(outDir, "normalized.wav")
	if err := client.NormalizeToWAV16k(context.Background(), audioPath, wavOut); err != nil {
		t.Fatalf("NormalizeToWAV16k error: %v", err)
	}
	data, err := os.ReadFile(wavOut)
	if err != nil || string(data) != "RIFFfakewav" {
		t.Fatalf("unexpected wav output: err=%v data=%q", err, string(data))
	}
}

func TestRunCustomYTDLP_Sanitization(t *testing.T) {
	called := false
	client := newTestClientWithFakeYTDLP(t, func(_ context.Context, _ string, _ []string, _ ExecOptions) (ExecResult, error) {
		called = true
		return ExecResult{Stdout: "ok"}, nil
	})

	blocked := [][]string{
		{},
		{"--exec", "rm -rf /"},
		{"--exec=calc.exe"},
		{"--exec-before-download", "echo hi"},
		{"--print-to-file", "title", "/tmp/x"},
		{"-a", "urls.txt"},
		{"--batch-file=urls.txt"},
		{"--dump-json", "bad\x00arg"},
	}
	for _, args := range blocked {
		called = false
		if _, err := client.RunCustomYTDLP(context.Background(), args); err == nil {
			t.Errorf("expected RunCustomYTDLP(%v) to be blocked", args)
		}
		if called {
			t.Errorf("blocked args %v unexpectedly executed subprocess", args)
		}
	}

	res, err := client.RunCustomYTDLP(context.Background(), []string{"--list-subs", "https://youtu.be/abc"})
	if err != nil || res.Stdout != "ok" {
		t.Fatalf("expected safe custom args to succeed, got res=%+v err=%v", res, err)
	}
}

func TestDetectCookieBrowsersForOS_DarwinAndWindows(t *testing.T) {
	// macOS test: empty Crashpad directory without Cookies DB must NOT be falsely detected.
	macHome := t.TempDir()
	chromeDir := filepath.Join(macHome, "Library", "Application Support", "Google", "Chrome")
	edgeEmptyDir := filepath.Join(macHome, "Library", "Application Support", "Microsoft Edge")
	safariCookies := filepath.Join(macHome, "Library", "Cookies", "Cookies.binarycookies")
	if err := os.MkdirAll(filepath.Join(chromeDir, "Default"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(edgeEmptyDir, "Crashpad"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := WriteFileAtomic(filepath.Join(chromeDir, "Default", "Cookies"), []byte("sqlite"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := WriteFileAtomic(safariCookies, []byte("cook"), 0o644); err != nil {
		t.Fatal(err)
	}

	macOpts := DetectCookieBrowsersForOS("darwin", macHome, "", "")
	foundChrome, foundSafari := false, false
	for _, o := range macOpts {
		if o.ID == "chrome" && o.Detected && o.Recommended {
			foundChrome = true
		}
		if o.ID == "edge" && o.Detected {
			t.Errorf("empty Edge Crashpad directory without Cookies DB must not be marked Detected: %+v", o)
		}
		if o.ID == "safari" && o.Detected && !o.Recommended {
			foundSafari = true
		}
	}
	if !foundChrome || !foundSafari {
		t.Errorf("unexpected darwin browser options: %+v", macOpts)
	}

	// Windows test: verify App-Bound Encryption caveat on Chromium and Firefox recommendation
	winHome := t.TempDir()
	localApp := filepath.Join(winHome, "AppData", "Local")
	roamApp := filepath.Join(winHome, "AppData", "Roaming")
	if err := WriteFileAtomic(filepath.Join(localApp, "Google", "Chrome", "User Data", "Default", "Network", "Cookies"), []byte("sqlite"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := WriteFileAtomic(filepath.Join(roamApp, "Mozilla", "Firefox", "Profiles", "abc.default-release", "cookies.sqlite"), []byte("sqlite"), 0o600); err != nil {
		t.Fatal(err)
	}

	winOpts := DetectCookieBrowsersForOS("windows", winHome, localApp, roamApp)
	var firefoxRec, chromeCaveat bool
	for _, o := range winOpts {
		if o.ID == "firefox" && o.Detected && o.Recommended {
			firefoxRec = true
		}
		if o.ID == "chrome" && o.Detected && !o.Recommended && strings.Contains(o.Caveat, "App-Bound Encryption") && strings.Contains(o.Caveat, "cookies.txt") {
			chromeCaveat = true
		}
	}
	if !firefoxRec {
		t.Errorf("expected Firefox recommended on Windows: %+v", winOpts)
	}
	if !chromeCaveat {
		t.Errorf("expected Windows Chrome App-Bound Encryption + cookies.txt caveat: %+v", winOpts)
	}
}

func TestYTDLP_CookieFileTildeExpansion(t *testing.T) {
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	t.Setenv("USERPROFILE", fakeHome)

	cases := []struct {
		name       string
		cookieFile string
		wantArg    string
	}{
		{
			name:       "unix tilde prefix",
			cookieFile: "~/cookies.txt",
			wantArg:    filepath.Join(fakeHome, "cookies.txt"),
		},
		{
			name:       "windows backslash tilde prefix",
			cookieFile: `~\sub\cookies.txt`,
			wantArg:    filepath.Join(fakeHome, "sub", "cookies.txt"),
		},
		{
			name:       "absolute path unchanged",
			cookieFile: "/tmp/cookies.txt",
			wantArg:    "/tmp/cookies.txt",
		},
		{
			name:       "other-user tilde unchanged",
			cookieFile: "~other/cookies.txt",
			wantArg:    "~other/cookies.txt",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var gotArgs []string
			client := newTestClientWithFakeYTDLP(t, func(_ context.Context, _ string, args []string, _ ExecOptions) (ExecResult, error) {
				gotArgs = append([]string(nil), args...)
				return ExecResult{Stdout: `{"id":"v1","title":"T","extractor":"youtube"}`}, nil
			})

			_, err := client.ProbeURL(context.Background(), "https://youtu.be/v1", YTDLPOptions{
				CookieFile: tc.cookieFile,
			})
			if err != nil {
				t.Fatalf("ProbeURL error: %v", err)
			}

			var gotCookieArg string
			for i := 0; i < len(gotArgs)-1; i++ {
				if gotArgs[i] == "--cookies" {
					gotCookieArg = gotArgs[i+1]
					break
				}
			}
			if gotCookieArg != tc.wantArg {
				t.Errorf("--cookies arg = %q, want %q (all args=%v)", gotCookieArg, tc.wantArg, gotArgs)
			}
		})
	}
}
