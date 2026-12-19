package main

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
)

func mediaFileIcon(path string) func() *core.SVG {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".mp3", ".m4a", ".wav", ".flac", ".ogg":
		return lucide.AudioLines
	case ".mp4", ".mkv", ".mov", ".webm":
		return lucide.Film
	case ".srt", ".vtt":
		return lucide.Captions
	default:
		return lucide.FileText
	}
}

func (a *AppState) emptyView(cx *core.Scope) core.Node {
	colors := themeOf(cx)

	filePillRegion := region(cx, func() string {
		a.track()
		return a.composerFile + "|" + a.settings.UILanguage
	}, func(cx *core.Scope) core.Node {
		if a.composerFile == "" {
			return nil
		}
		return core.View{
			TestID: "empty-attached-file",
			Style: core.Style{
				Direction:    core.Row,
				AlignItems:   core.AlignCenter,
				Gap:          6,
				AlignSelf:    core.AlignStart,
				Padding:      core.Symmetric(4, 10),
				CornerRadius: radiusPill,
				BorderWidth:  1,
			},
			StyleFunc: func() core.Style {
				return core.Style{Background: colors.AccentTint(), BorderColor: colors.AccentDim()}
			},
			Children: []core.Node{
				ui.Icon(mediaFileIcon(a.composerFile), 13, colors.AccentText),
				monoText(filepath.Base(a.composerFile), 12, ui.Medium, colors.AccentText),
				ui.IconButton{
					Icon:     lucide.X,
					Label:    a.tr("移除文件", "Remove file"),
					TestID:   "clear-local-file-btn",
					Size:     18,
					IconSize: 12,
					Tint:     colors.AccentText,
					OnPress: func() {
						a.composerFile = ""
						a.bump()
					},
				},
			},
		}
	})

	langSelect := ui.Select[string]{
		TestID: "empty-lang-select",
		Label:  a.tr("输出语言", "Output language"),
		Value: func() string {
			a.track()
			return a.settings.OutputLanguage
		},
		OnChange: a.setOutputLanguage,
		Options: []ui.Option[string]{
			{Value: "zh", Label: "中文", TestID: "empty-lang-zh"},
			{Value: "en", Label: "English", TestID: "empty-lang-en"},
			{Value: "ja", Label: "日本語", TestID: "empty-lang-ja"},
			{Value: "ko", Label: "한국어", TestID: "empty-lang-ko"},
		},
		Style: core.Style{
			Width:        core.Pt(84),
			Height:       core.Pt(28),
			CornerRadius: radiusControl,
			FlexShrink:   core.NoShrink,
		},
	}

	modeTabs := ui.Tabs[string]{
		Variant: ui.TabsSegmented,
		Size:    ui.SizeSmall,
		TestID:  "empty-mode-tabs",
		Label:   a.tr("摘要模式", "Summary mode"),
		Value: func() string {
			a.track()
			return a.settings.SummaryMode
		},
		OnChange: a.setSummaryMode,
		Options: []ui.Option[string]{
			{Value: "standard", Label: a.tr("标准摘要", "Standard"), TestID: "mode-standard"},
			{Value: "two_step", Label: a.tr("两步精读", "Two-Step"), TestID: "mode-two-step"},
		},
		Style: core.Style{
			FlexShrink: core.NoShrink,
		},
	}

	startCTA := base.Button{
		TestID:  "start-brief-btn",
		Label:   a.tr("开始整理", "Start Brief"),
		OnPress: func(core.PressEvent) { a.submitEmptyComposer() },
		Style: core.Style{
			Direction:      core.Row,
			AlignItems:     core.AlignCenter,
			JustifyContent: core.JustifyCenter,
			Gap:            6,
			Height:         core.Pt(32),
			Padding:        core.Symmetric(0, 14),
			CornerRadius:   radiusButton,
			FlexShrink:     core.NoShrink,
		},
		StyleFunc: func() core.Style {
			return core.Style{
				Background: colors.Accent(),
				Hover:      &core.Style{Background: colors.AccentHover()},
			}
		},
		Children: []core.Node{
			bodyText(a.tr("开始整理", "Start Brief"), 13, ui.Semibold, colors.OnAccent),
			ui.Icon(lucide.ArrowUp, 14, colors.OnAccent),
		},
	}

	toolbar := core.View{
		Style: core.Style{
			Direction:      core.Row,
			AlignItems:     core.AlignCenter,
			JustifyContent: core.JustifySpaceBetween,
			Gap:            8,
			Padding:        core.Edges{Top: 10},
			Borders:        core.Edges{Top: 1},
		},
		StyleFunc: func() core.Style {
			return core.Style{BorderColor: colors.Border()}
		},
		Children: []core.Node{
			core.View{
				Style: core.Style{
					Direction:  core.Row,
					AlignItems: core.AlignCenter,
					Gap:        6,
					FlexGrow:   1,
					FlexShrink: core.Shrink(1),
					MinWidth:   core.Pt(0),
				},
				Children: []core.Node{
					ui.IconButton{
						Icon:     lucide.Paperclip,
						Label:    a.tr("选择本地文件", "Choose local file"),
						Shortcut: "mod+o",
						TestID:   "pick-local-file-btn",
						Size:     28,
						IconSize: 14.5,
						Tint:     colors.TextMuted,
						OnPress:  a.pickLocalMediaFile,
					},
					a.agioModelControls(cx, "empty-model-picker", "empty-effort-picker"),
					langSelect,
					modeTabs,
				},
			},
			startCTA,
		},
	}

	composerCard := core.View{
		TestID: "empty-composer-card",
		Style: core.Style{
			Width:        core.Pct(100),
			MaxWidth:     core.Pt(740),
			CornerRadius: radiusCard,
			BorderWidth:  1,
			Padding:      core.All(14),
			Gap:          10,
		},
		StyleFunc: func() core.Style {
			dragging := a.dropActive != nil && a.dropActive.Get()
			if dragging {
				return core.Style{
					Background:  colors.AccentTint(),
					BorderColor: colors.Accent(),
				}
			}
			return core.Style{
				Background:  colors.Surface(),
				BorderColor: colors.Border(),
			}
		},
		Children: []core.Node{
			core.Input{
				TestID:      "empty-url-input",
				Label:       a.tr("音视频链接或整理指令", "Media URL or instruction"),
				Value:       a.emptyInput.Get,
				OnChange:    a.emptyInput.Set,
				OnSubmit:    func(string) { a.submitEmptyComposer() },
				Placeholder: a.tr("粘贴 YouTube、Bilibili、小宇宙链接，或输入你的整理要求…", "Paste a YouTube, Bilibili, Xiaoyuzhou URL, or prompt…"),
				Style: core.Style{
					Width:        core.Pct(100),
					Height:       core.Pt(42),
					Padding:      core.Symmetric(8, 10),
					CornerRadius: radiusControl,
					FontSize:     14,
				},
				StyleFunc: func() core.Style {
					return core.Style{
						Background:       core.RGBA(0, 0),
						Color:            colors.Text(),
						PlaceholderColor: colors.TextMuted(),
					}
				},
			},
			filePillRegion,
			toolbar,
		},
	}

	hero := core.View{
		Style: core.Style{AlignItems: core.AlignCenter, Gap: 6},
		Children: []core.Node{
			bodyText(a.tr("整理音视频或文稿", "New Media Brief"), 22, ui.Semibold, colors.Text),
			bodyText(a.tr("粘贴链接，或拖入本地音视频、字幕与文稿", "Paste a link, or drop a local audio, video, subtitle, or text file"), 13, ui.Regular, colors.TextMuted),
		},
	}

	hintLine := core.Text{
		ContentFunc: func() string {
			openKey := cx.KeyLabel("mod+o")
			return fmt.Sprintf(
				a.tr("支持拖放本地文件，或按 %s 选择音视频与文稿", "Drop a local file here, or press %s to open media or text"),
				openKey,
			)
		},
		Style: core.Style{
			FontSize: 11.5,
		},
		StyleFunc: func() core.Style {
			return core.Style{Color: colors.TextDim()}
		},
	}

	return core.View{
		TestID:     "empty-drop-zone",
		OnFileDrop: a.handleFileDrop,
		OnFileDragEnter: func() {
			if a.dropActive != nil {
				a.dropActive.Set(true)
			}
		},
		OnFileDragLeave: func() {
			if a.dropActive != nil {
				a.dropActive.Set(false)
			}
		},
		Style: ui.FillRest,
		StyleFunc: func() core.Style {
			if a.dropActive != nil && a.dropActive.Get() {
				return core.Style{Background: ui.Alpha(colors.Accent(), 0.06)}
			}
			return core.Style{}
		},
		Children: []core.Node{
			ui.ScrollView{
				TestID:    "empty-view",
				Style:     ui.FillRest,
				EdgeColor: colors.Bg,
				ContentStyle: core.Style{
					FlexGrow:       1,
					AlignItems:     core.AlignCenter,
					JustifyContent: core.JustifyCenter,
					Padding:        core.Symmetric(40, 28),
					Gap:            20,
				},
				Children: []core.Node{
					hero,
					composerCard,
					hintLine,
				},
			},
		},
	}
}
