package main

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/EvilIrving/mediabrief/internal/contracts"
	agio "github.com/nsgo-dev/nsgo-agio"
	"github.com/nsgo-dev/nsgo-agio/agent"
	"github.com/nsgo-dev/nsgo-agio/chatview"
	"github.com/nsgo-dev/nsgo-agio/transcript"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/ui/chat"
)

const mediaChatWidth core.Points = 700

func (a *AppState) sessionPlatformLabel(platform string) string {
	switch strings.ToLower(strings.TrimSpace(platform)) {
	case "youtube":
		return "YouTube"
	case "bilibili":
		return "Bilibili"
	case "xiaoyuzhou":
		return "小宇宙"
	case "local":
		return a.tr("本地文件", "Local File")
	default:
		return a.tr("链接", "Link")
	}
}

func (a *AppState) workspaceHeader(cx *core.Scope) core.Node {
	colors := themeOf(cx)
	return region(cx, func() string {
		a.track()
		if a.showingSettings {
			return "settings"
		}
		sess := a.activeSession()
		if sess == nil {
			return "empty"
		}
		return fmt.Sprintf("%s|%s|%s|%s", sess.ID, sess.Title, sess.Platform, a.settings.UILanguage)
	}, func(cx *core.Scope) core.Node {
		if a.showingSettings {
			return nil
		}
		sess := a.activeSession()
		if sess == nil {
			return nil
		}
		title := firstNonEmptyStr(sess.Title, a.tr("整理会话", "Brief Session"))
		return core.View{
			TestID: "workspace-header",
			Style: core.Style{
				Direction:  core.Row,
				AlignItems: core.AlignCenter,
				Gap:        8,
				FlexGrow:   1,
				FlexShrink: core.Shrink(1),
				MinWidth:   core.Pt(0),
			},
			Children: []core.Node{
				core.Text{
					TestID:   "workspace-header-title",
					Content:  title,
					MaxLines: 1,
					Style: core.Style{
						FontSize:   13.5,
						FontWeight: ui.Semibold,
						FlexShrink: core.Shrink(1),
						MinWidth:   core.Pt(0),
					},
					StyleFunc: func() core.Style {
						return core.Style{Color: colors.Text()}
					},
				},
				core.View{
					Style: core.Style{
						Padding:      core.Symmetric(2, 7),
						CornerRadius: 5,
						FlexShrink:   core.NoShrink,
					},
					StyleFunc: func() core.Style {
						return core.Style{Background: ui.Alpha(colors.Text(), 0.06)}
					},
					Children: []core.Node{
						core.Text{
							TestID:   "workspace-header-platform",
							Content:  a.sessionPlatformLabel(sess.Platform),
							MaxLines: 1,
							Style: core.Style{
								FontSize:   11,
								FontWeight: ui.Medium,
								FlexShrink: core.NoShrink,
							},
							StyleFunc: func() core.Style {
								return core.Style{Color: colors.TextMuted()}
							},
						},
					},
				},
			},
		}
	})
}

func (a *AppState) workspaceHeaderActions(cx *core.Scope) []core.Node {
	colors := themeOf(cx)
	hairline := func() core.Node {
		return core.View{
			Style: core.Style{
				Width:      core.Pt(1),
				Height:     core.Pt(14),
				Margin:     core.Symmetric(0, 2),
				FlexShrink: core.NoShrink,
			},
			StyleFunc: func() core.Style {
				return core.Style{Background: colors.Border()}
			},
		}
	}

	tabsNode := region(cx, func() string {
		a.track()
		if a.showingSettings || !a.isReaderVisible() {
			return "hidden"
		}
		return a.settings.UILanguage
	}, func(cx *core.Scope) core.Node {
		if a.showingSettings || !a.isReaderVisible() {
			return nil
		}
		return core.View{
			Desktop: core.DesktopViewProps{WindowDrag: core.WindowDragOff},
			Style:   core.Style{Direction: core.Row, AlignItems: core.AlignCenter, FlexShrink: core.NoShrink},
			Children: []core.Node{
				ui.Tabs[string]{
					Variant: ui.TabsSegmented,
					Size:    ui.SizeSmall,
					TestID:  "reader-tabs",
					Label:   a.tr("阅读区视图", "Reader view"),
					Value: func() string {
						a.track()
						return a.readerTab
					},
					OnChange: a.setReaderTab,
					Options: []ui.Option[string]{
						{Value: "summary", Label: a.tr("摘要", "Summary"), TestID: "reader-tab-summary"},
						{Value: "transcript", Label: a.tr("转录稿", "Transcript"), TestID: "reader-tab-transcript"},
						{Value: "artifacts", Label: a.tr("产物文件", "Artifacts"), TestID: "reader-tab-artifacts"},
					},
				},
				hairline(),
			},
		}
	})

	actionsNode := region(cx, func() string {
		a.track()
		if a.showingSettings || !a.hasReaderData() {
			return "hidden"
		}
		return fmt.Sprintf("%v|%s|%s", a.readerOpen, a.readerTab, a.settings.UILanguage)
	}, func(cx *core.Scope) core.Node {
		if a.showingSettings || !a.hasReaderData() {
			return nil
		}
		var items []core.Node
		if a.readerOpen {
			if a.readerTab != "artifacts" {
				items = append(items, ui.IconButton{
					Icon:     lucide.Copy,
					Label:    a.tr("复制当前内容", "Copy content"),
					TestID:   "reader-copy-btn",
					Size:     28,
					IconSize: 14.5,
					Tint:     colors.TextMuted,
					OnPress:  a.copyActiveContent,
				})
			}
			items = append(items,
				ui.IconButton{
					Icon:     lucide.Download,
					Label:    a.tr("导出 Markdown", "Export Markdown"),
					TestID:   "reader-export-btn",
					Size:     28,
					IconSize: 14.5,
					Tint:     colors.TextMuted,
					OnPress:  a.exportActiveMarkdown,
				},
				ui.IconButton{
					Icon:     lucide.FolderOpen,
					Label:    a.revealFolderLabel(cx),
					TestID:   "reader-open-dir-btn",
					Size:     28,
					IconSize: 14.5,
					Tint:     colors.TextMuted,
					OnPress:  a.openActiveArtifactDir,
				},
				hairline(),
			)
		}
		toggleLabel := a.tr("展开阅读分栏", "Show Reader")
		toggleTint := colors.TextMuted
		if a.readerOpen {
			toggleLabel = a.tr("收起阅读分栏", "Hide Reader")
			toggleTint = colors.Text
		}
		items = append(items, ui.IconButton{
			Icon:     lucide.PanelRight,
			Label:    toggleLabel,
			Shortcut: "mod+shift+\\",
			TestID:   "toggle-reader-btn",
			Size:     28,
			IconSize: 15,
			Tint:     toggleTint,
			OnPress:  a.toggleReaderPane,
		})
		return core.View{
			Desktop:  core.DesktopViewProps{WindowDrag: core.WindowDragOff},
			Style:    core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 2, FlexShrink: core.NoShrink},
			Children: items,
		}
	})

	return []core.Node{tabsNode, actionsNode}
}

func formatContextWindow(tokens int64) string {
	switch {
	case tokens >= 999_500:
		return fmt.Sprintf("%.1fM", float64(tokens)/1e6)
	case tokens >= 1000:
		return fmt.Sprintf("%.0fk", float64(tokens)/1e3)
	case tokens > 0:
		return fmt.Sprint(tokens)
	default:
		return ""
	}
}

func modelGroupHeadingName(m agent.Model) string {
	prov := strings.TrimSpace(m.Provider)
	if prov != "" && !strings.EqualFold(prov, m.Tool.Name()) {
		return m.Tool.Name() + " · " + prov
	}
	return m.Tool.Name()
}

func effortOptionLabel(uiLang, level string) string {
	zh := uiLang != "en"
	switch strings.ToLower(level) {
	case "minimal":
		if zh {
			return "极速"
		}
		return "Minimal"
	case "low":
		if zh {
			return "轻量"
		}
		return "Low"
	case "medium":
		if zh {
			return "均衡"
		}
		return "Medium"
	case "high":
		if zh {
			return "充分"
		}
		return "High"
	case "xhigh", "max":
		if zh {
			return "最高"
		}
		return "Max"
	default:
		return level
	}
}

func (a *AppState) agioModelControls(cx *core.Scope, modelTestID, effortTestID string) core.Node {
	return region(cx, func() string {
		a.track()
		if a.agioModel == nil {
			return "no-agio|" + a.settings.UILanguage
		}
		st := a.agioModel.State()
		var keys []string
		for _, m := range st.Models() {
			keys = append(keys, m.Key())
		}
		activeKey := ""
		if sess := a.activeSession(); sess != nil && sess.AgioModel != "" {
			activeKey = sess.AgioModel
		}
		if activeKey == "" {
			if m, ok := a.activeAgioModel(); ok {
				activeKey = m.Key()
			}
		}
		return fmt.Sprintf("%v|%s|%s|%v", st.Discovering, activeKey, a.settings.UILanguage, keys)
	}, func(cx *core.Scope) core.Node {
		if a.agioModel == nil {
			return nil
		}
		st := a.agioModel.State()
		models := st.Models()
		if len(models) == 0 {
			label := a.tr("本地直通 · 配置模型", "Local Direct · Setup Model")
			if st.Discovering {
				label = a.tr("扫描本机 Agent…", "Scanning Agents…")
			}
			return chat.Chip{
				TestID:  modelTestID,
				Text:    label,
				Icon:    lucide.Cpu,
				OnPress: a.openSettings,
			}
		}

		activeModel, hasActive := a.activeAgioModel()
		if !hasActive {
			activeModel = models[0]
		}

		options := make([]chat.Option, 0, len(models))
		for _, m := range models {
			options = append(options, chat.Option{
				ID:     m.Key(),
				Label:  m.Name,
				Detail: formatContextWindow(m.ContextWindow),
				Group:  modelGroupHeadingName(m),
				Icon:   chatview.ToolIcon(cx, m.Tool),
			})
		}

		picker := chat.Picker{
			TestID:      modelTestID,
			Width:       290,
			SearchLabel: a.tr("搜索 Agent 或模型…", "Search models…"),
			EmptyText:   a.tr("无匹配模型", "No matching models"),
			Searchable:  5,
			Icon:        chatview.ToolIcon(cx, activeModel.Tool),
			Label:       func() string { return activeModel.Name },
			Options:     options,
			Selected:    func() string { return activeModel.Key() },
			OnChange:    a.selectPreferredModel,
		}

		if len(activeModel.Efforts) <= 1 {
			return picker
		}

		levels := make([]effortLevelOption, 0, len(activeModel.Efforts))
		for _, lvl := range activeModel.Efforts {
			levels = append(levels, effortLevelOption{
				ID:    lvl,
				Label: effortOptionLabel(a.settings.UILanguage, lvl),
			})
		}

		effortPicker := reasoningEffortPicker{
			TestID: effortTestID,
			Label:  a.tr("推理强度", "Reasoning"),
			Levels: levels,
			Selected: func() string {
				a.trackEffort()
				return a.currentEffortFor(activeModel)
			},
			OnChange: a.selectPreferredEffort,
		}

		return core.View{
			Style: core.Style{
				Direction:  core.Row,
				AlignItems: core.AlignCenter,
				Gap:        4,
				FlexShrink: core.Shrink(1),
				MinWidth:   core.Pt(0),
			},
			Children: []core.Node{picker, effortPicker},
		}
	})
}

func (a *AppState) chatPane(cx *core.Scope) core.Node {
	colors := themeOf(cx)
	sess := a.activeSession()
	if sess == nil {
		return core.View{TestID: "chat-pane", Style: ui.FillRest}
	}
	sessID := sess.ID
	convState := a.conversationStateFor(cx, sessID)

	headerRegion := region(cx, func() string {
		a.track()
		cur := a.findSession(sessID)
		if cur == nil || cur.Status == contracts.StatusReady {
			return "none"
		}
		segCount, glosCount := 0, 0
		if cur.Bundle != nil {
			segCount = len(cur.Bundle.Segments)
			glosCount = len(cur.Bundle.Glossary)
		}
		return fmt.Sprintf("%s|%s|%d|%d|%v|%s", cur.ID, cur.Status, segCount, glosCount, cur.Summary != nil, a.settings.UILanguage)
	}, func(cx *core.Scope) core.Node {
		cur := a.findSession(sessID)
		if cur == nil || cur.Status == contracts.StatusReady {
			return nil
		}
		return a.sessionHeader(cx, colors, cur)
	})

	convBody := a.mediaFloatingConversation(cx, colors, sessID, convState)

	// Re-bind Mod+F after FloatingConversation's internal setupSearch so Transcript search
	// takes priority when the Transcript tab is focused/active.
	shortcutOverride := core.Func(func(cx *core.Scope) core.Node {
		cx.OnKeyWith("mod+f", core.KeyOptions{When: core.KeyAlways}, a.focusSearch)
		return nil
	})

	return core.View{
		TestID: "chat-pane",
		Style: core.Style{
			FlexGrow:   1,
			FlexShrink: core.Shrink(1),
			Width:      core.Pct(100),
			Height:     core.Pct(100),
			MinWidth:   core.Pt(0),
			MinHeight:  core.Pt(0),
		},
		StyleFunc: func() core.Style {
			return core.Style{Background: colors.Bg()}
		},
		Children: []core.Node{
			headerRegion,
			convBody,
			shortcutOverride,
		},
	}
}

func (a *AppState) mediaFloatingConversation(cx *core.Scope, colors ThemeTokens, sessionID string, convState *chat.ConversationState) core.Node {
	agioConv := func() *agio.Conversation {
		convID := a.backend.SessionConvID(sessionID)
		if convID == "" || a.agioModel == nil {
			return &agio.Conversation{}
		}
		return a.agioModel.Conversation(convID)
	}

	turnIDs := core.NewMemoFunc(cx, func() []string {
		a.track()
		c := agioConv()
		ids := make([]string, len(c.Turns))
		for i, t := range c.Turns {
			ids[i] = t.ID
		}
		return ids
	}, slices.Equal).Get

	localFallbackNode := core.Dynamic(func(cx *core.Scope) core.Node {
		a.track()
		c := agioConv()
		if len(c.Turns) > 0 || c.Loading {
			return nil
		}
		cur := a.findSession(sessionID)
		if cur == nil {
			return nil
		}
		return a.localFastPathTurnView(cx, colors, cur, convState)
	})

	turnsNode := core.Each(turnIDs, func(id string) string { return id }, func(cx *core.Scope, idFn func() string, idxFn func() int) core.Node {
		tid := core.Untracked(cx, idFn)
		return a.mediaAgioTurnView(cx, colors, sessionID, tid, idxFn, convState)
	})

	bottomDock := a.mediaComposerDock(cx, colors, sessionID, convState)

	return chat.FloatingConversation{
		TestID:       "chat-timeline",
		State:        convState,
		JumpLabel:    a.tr("回到底部", "Jump to latest"),
		ContentWidth: mediaChatWidth,
		Children: []core.Node{
			localFallbackNode,
			turnsNode,
		},
		Composer: []core.Node{bottomDock},
	}
}

func cleanDisplayPrompt(raw string) string {
	marker := "\n\n会话整理参数（请直接调用 mediabrief MCP 工具执行）："
	if idx := strings.Index(raw, marker); idx >= 0 {
		return strings.TrimSpace(raw[:idx])
	}
	return strings.TrimSpace(raw)
}

func formatTurnDuration(uiLang string, d time.Duration) string {
	sec := max(1, int(d.Round(time.Second)/time.Second))
	if sec < 60 {
		if uiLang == "en" {
			return fmt.Sprintf("%ds", sec)
		}
		return fmt.Sprintf("%d秒", sec)
	}
	m := sec / 60
	s := sec % 60
	if uiLang == "en" {
		return fmt.Sprintf("%dm %ds", m, s)
	}
	return fmt.Sprintf("%d分%d秒", m, s)
}

func (a *AppState) mediaAgioTurnView(cx *core.Scope, colors ThemeTokens, sessionID, turnID string, _ func() int, convState *chat.ConversationState) core.Node {
	findTurn := func() *transcript.Turn {
		convID := a.backend.SessionConvID(sessionID)
		if convID != "" && a.agioModel != nil {
			for _, t := range a.agioModel.Conversation(convID).Turns {
				if t.ID == turnID {
					return t
				}
			}
		}
		return &transcript.Turn{ID: turnID}
	}

	turnStatus := func() chat.Status {
		switch findTurn().Status {
		case transcript.Completed:
			return chat.Completed
		case transcript.Failed:
			return chat.Failed
		case transcript.Cancelled:
			return chat.Cancelled
		default:
			return chat.Running
		}
	}

	thinkingText := func() string {
		t := findTurn()
		var parts []string
		for _, seg := range t.Segments {
			if seg.Kind == transcript.Thinking && strings.TrimSpace(seg.Text) != "" {
				parts = append(parts, strings.TrimSpace(seg.Text))
			}
		}
		return strings.Join(parts, "\n\n")
	}

	thinkingStatus := func() chat.Status {
		t := findTurn()
		for _, seg := range t.Segments {
			if seg.Kind == transcript.Thinking && seg.Status == transcript.Running {
				return chat.Running
			}
		}
		return chat.Completed
	}

	buildSteps := func() []chat.Step {
		t := findTurn()
		finalSeg := t.Final()
		running := t.Status == transcript.Running
		var out []chat.Step
		var toolGroup []*transcript.Segment

		flushTools := func() {
			if len(toolGroup) == 0 {
				return
			}
			title := a.summarizeMediaToolGroup(toolGroup, running)
			step := chat.Step{
				ID:    "grp-" + toolGroup[0].ID,
				Title: title,
			}
			for _, seg := range toolGroup {
				meta := describeMediaTool(seg.Tool, a.settings.UILanguage)
				actStatus := chat.Running
				switch seg.Status {
				case transcript.Completed:
					actStatus = chat.Completed
				case transcript.Failed:
					actStatus = chat.Failed
				case transcript.Cancelled:
					actStatus = chat.Cancelled
				}
				bodyTextOut := strings.TrimSpace(seg.Text)
				var contentView chat.View
				if bodyTextOut != "" {
					outCopy := bodyTextOut
					isFailed := seg.Status == transcript.Failed
					contentView = func(cx *core.Scope) core.Node {
						c := themeOf(cx)
						nodes := []core.Node{
							core.Text{
								Content: outCopy,
								Style:   core.Style{FontFamily: ui.Mono, FontSize: 11.5, LineHeight: 17},
								StyleFunc: func() core.Style {
									if isFailed {
										return core.Style{Color: c.Error()}
									}
									return core.Style{Color: c.Text()}
								},
							},
						}
						if isFailed && meta.IsDomain {
							nodes = append(nodes, a.ytdlpRetryButton(c, "tool-recover-"+seg.ID))
						}
						return core.View{Selectable: true, Style: core.Style{Gap: 6}, Children: nodes}
					}
				}
				step.Activities = append(step.Activities, chat.Activity{
					ID:        seg.ID,
					Action:    meta.Action,
					Detail:    seg.Preview,
					Icon:      meta.Icon,
					Status:    actStatus,
					Mono:      true,
					MaxHeight: 280,
					Content:   contentView,
				})
			}
			out = append(out, step)
			toolGroup = nil
		}

		for _, seg := range t.Segments {
			if seg == finalSeg || seg.Kind == transcript.Thinking {
				continue
			}
			if seg.Kind == transcript.Text {
				flushTools()
				txt := strings.TrimSpace(seg.Text)
				if txt != "" {
					out = append(out, chat.Step{
						ID: seg.ID,
						Message: func(cx *core.Scope) core.Node {
							return core.View{
								Selectable: true,
								Style:      core.Style{Gap: 8},
								Children:   renderMarkdownBlocks(themeOf(cx), txt),
							}
						},
					})
				}
				continue
			}
			toolGroup = append(toolGroup, seg)
		}
		flushTools()
		return out
	}

	return chat.Turn{
		TestID:       "turn-" + turnID,
		Conversation: convState,
		Status:       turnStatus,
		Summary: func() string {
			t := findTurn()
			var toolCount int
			for _, s := range t.Segments {
				if s.Kind == transcript.Tool {
					toolCount++
				}
			}
			if !t.Started.IsZero() && t.Ended.After(t.Started) {
				dur := formatTurnDuration(a.settings.UILanguage, t.Ended.Sub(t.Started))
				if toolCount > 0 {
					return fmt.Sprintf(a.tr("已完成 %d 步媒体探源与校对 · %s", "Ran %d media steps · %s"), toolCount, dur)
				}
				return fmt.Sprintf(a.tr("整理用时 %s", "Worked for %s"), dur)
			}
			return a.tr("查看探源与校对步骤", "View exploration steps")
		},
		Working: func() string {
			convID := a.backend.SessionConvID(sessionID)
			if convID != "" && a.agioModel != nil && a.agioModel.Conversation(convID).Starting {
				return a.tr("正在启动 Agent…", "Starting Agent…")
			}
			cur := a.findSession(sessionID)
			if cur != nil && strings.TrimSpace(cur.StageNote) != "" {
				return cur.StageNote
			}
			return a.tr("正在探源与整理…", "Exploring & summarizing…")
		},
		Prompt: func(cx *core.Scope) core.Node {
			t := core.Untracked(cx, findTurn)
			display := cleanDisplayPrompt(t.Prompt)
			c := themeOf(cx)
			textNode := core.View{
				Selectable: true,
				Children: []core.Node{
					core.Text{
						Content: display,
						Style:   core.Style{FontSize: 13.5, LineHeight: 20},
						StyleFunc: func() core.Style {
							return core.Style{Color: c.Text()}
						},
					},
				},
			}
			var files []string
			files = append(files, t.Files...)
			if sess := a.findSession(sessionID); sess != nil && sess.LocalFile != "" && len(files) == 0 && strings.Contains(t.Prompt, sess.LocalFile) {
				files = append(files, sess.LocalFile)
			}
			if len(files) == 0 {
				return textNode
			}
			chips := make([]core.Node, len(files))
			for i, f := range files {
				chips[i] = chat.Attachment{
					Label: filepath.Base(f),
					Icon:  mediaFileIcon(f),
				}
			}
			return core.View{
				Style: core.Style{Gap: 6},
				Children: []core.Node{
					core.View{Style: core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 6}, Children: chips},
					textNode,
				},
			}
		},
		Reasoning: func(cx *core.Scope) core.Node {
			return chat.Reasoning{
				Conversation: convState,
				Text:         thinkingText,
				Status:       thinkingStatus,
				Label:        func() string { return a.tr("正在规划探源与校对步骤…", "Planning exploration…") },
				Summary:      func() string { return a.tr("思考过程", "Reasoning") },
			}
		},
		Steps:    buildSteps,
		HasFinal: func() bool { return findTurn().Final() != nil },
		Final: func(cx *core.Scope) core.Node {
			return core.Dynamic(func(cx *core.Scope) core.Node {
				fin := findTurn().Final()
				if fin == nil || strings.TrimSpace(fin.Text) == "" {
					return nil
				}
				return core.View{
					Selectable: true,
					Style:      core.Style{Gap: 8},
					Children:   renderMarkdownBlocks(themeOf(cx), fin.Text),
				}
			})
		},
		Footer: func(cx *core.Scope) core.Node {
			return core.Dynamic(func(cx *core.Scope) core.Node {
				t := findTurn()
				c := themeOf(cx)
				if t.Err != "" {
					return core.View{
						Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 6},
						Children: []core.Node{
							ui.Icon(lucide.CircleAlert, 13.5, c.Error),
							bodyText(t.Err, 12.5, ui.Regular, c.Error),
						},
					}
				}
				total := t.Input + t.Output
				if total > 0 && t.Status == transcript.Completed {
					meta := formatContextWindow(total) + " tokens"
					return bodyText(meta, 11, ui.Regular, c.TextDim)
				}
				return nil
			})
		},
	}
}

func (a *AppState) summarizeMediaToolGroup(group []*transcript.Segment, running bool) string {
	if len(group) == 0 {
		return ""
	}
	if running {
		last := group[len(group)-1]
		if last.Status == transcript.Running {
			meta := describeMediaTool(last.Tool, a.settings.UILanguage)
			if last.Preview != "" {
				return meta.Action + " · " + last.Preview
			}
			return meta.Action
		}
	}
	var actions []string
	for _, seg := range group {
		meta := describeMediaTool(seg.Tool, a.settings.UILanguage)
		if !slices.Contains(actions, meta.Action) {
			actions = append(actions, meta.Action)
		}
	}
	if len(actions) <= 2 {
		return strings.Join(actions, " · ")
	}
	return fmt.Sprintf(a.tr("%s 等 %d 项操作", "%s + %d more"), strings.Join(actions[:2], " · "), len(group))
}

func (a *AppState) localFastPathTurnView(cx *core.Scope, colors ThemeTokens, sess *contracts.Session, convState *chat.ConversationState) core.Node {
	promptText := firstNonEmptyStr(sess.SourceURL, sess.Title)
	if sess.LocalFile != "" && sess.SourceURL == "" {
		promptText = a.tr("整理本地文件：", "Local file: ") + filepath.Base(sess.LocalFile)
	}
	status := chat.Completed
	if a.isSessionRunning(sess.ID) {
		status = chat.Running
	} else if sess.Status == contracts.StatusFailed {
		status = chat.Failed
	}
	hasSummary := sess.Summary != nil || sess.Bundle != nil

	return chat.Turn{
		TestID:       "turn-local-" + sess.ID,
		Conversation: convState,
		Status:       func() chat.Status { return status },
		Working:      func() string { return firstNonEmptyStr(sess.StageNote, a.tr("正在执行本地提取…", "Running local extraction…")) },
		Prompt: func(cx *core.Scope) core.Node {
			return bodyText(promptText, 13.5, ui.Regular, colors.Text)
		},
		HasFinal: func() bool { return hasSummary },
		Final: func(cx *core.Scope) core.Node {
			note := a.tr("已完成本地文稿提取并打开右侧阅读分栏。", "Local transcript ready in the Split Reader pane.")
			if sess.Summary != nil && strings.TrimSpace(sess.Summary.SummaryMarkdown) != "" {
				note = sess.Summary.SummaryMarkdown
			}
			return core.View{
				Selectable: true,
				Style:      core.Style{Gap: 8},
				Children:   renderMarkdownBlocks(colors, note),
			}
		},
	}
}

func (a *AppState) mediaComposerDock(cx *core.Scope, colors ThemeTokens, sessionID string, convState *chat.ConversationState) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		a.track()
		cur := a.findSession(sessionID)
		if cur == nil {
			return nil
		}
		if cur.PendingAction != nil && !cur.PendingAction.Resolved {
			return a.actionRequestCard(cx, colors, cur.PendingAction)
		}

		var topBanner core.Node
		if cur.Status == contracts.StatusFailed {
			topBanner = a.errorRecoveryCard(cx, colors, cur.StageNote)
		}

		attachLocal := func() {
			opts := core.PickFilesOptions{
				Title:     a.tr("附加文件", "Attach file"),
				Button:    a.tr("附加", "Attach"),
				TypesName: a.tr("音视频与文稿", "Media & Text"),
				Types:     []string{".mp4", ".mkv", ".mov", ".webm", ".mp3", ".m4a", ".wav", ".flac", ".ogg", ".txt", ".srt", ".vtt", ".md", ".png", ".jpg", ".jpeg", ".webp"},
			}
			done := func(files []core.File, err error) {
				if err != nil || len(files) == 0 || a.chatAttachedFiles == nil {
					return
				}
				var next []string
				next = append(next, a.chatAttachedFiles.Get()...)
				for _, f := range files {
					p := firstNonEmptyStr(f.Path, f.Name)
					if p != "" && !slices.Contains(next, p) {
						next = append(next, p)
					}
				}
				a.chatAttachedFiles.Set(next)
			}
			if a.pickFiles != nil {
				a.pickFiles(opts, done)
			} else {
				cx.PickFiles(opts, done)
			}
		}

		composer := chat.Composer{
			TestID:        "composer",
			Glass:         true,
			State:         convState,
			Label:         a.tr("继续追问或发送校对要求", "Ask follow-up or proofreading instruction"),
			SendLabel:     a.tr("发送", "Send"),
			StopLabel:     a.tr("停止", "Stop"),
			Draft:         a.chatInput.Get,
			OnDraftChange: a.chatInput.Set,
			Running:       func() bool { return a.isSessionRunning(sessionID) },
			OnSend:        a.submitChatComposer,
			OnStop:        a.cancelActiveRun,
			PlaceholderFunc: func() string {
				if a.isSessionRunning(sessionID) {
					return a.tr("输入补充指令插话或排队，留空可点击右侧停止…", "Type to steer or queue, or press Stop…")
				}
				return a.tr("追问细节、要求联网校对专有名词，或切换翻译语言…", "Ask a follow-up, proofread terms, or translate…")
			},
			OnDropFiles: func(uris []string) {
				if a.chatAttachedFiles == nil {
					return
				}
				next := slices.Clone(a.chatAttachedFiles.Get())
				for _, raw := range uris {
					if f, err := core.FileFromURL(strings.TrimSpace(raw)); err == nil {
						p := firstNonEmptyStr(f.Path, f.Name)
						if p != "" && !slices.Contains(next, p) {
							next = append(next, p)
						}
					}
				}
				a.chatAttachedFiles.Set(next)
			},
			HasAttachments: func() bool {
				return a.chatAttachedFiles != nil && len(a.chatAttachedFiles.Get()) > 0
			},
			Attachments: func(cx *core.Scope) core.Node {
				return core.Dynamic(func(cx *core.Scope) core.Node {
					list := a.chatAttachedFiles.Get()
					chips := make([]core.Node, len(list))
					for i, p := range list {
						pathCopy := p
						chips[i] = chat.Attachment{
							Label:       filepath.Base(pathCopy),
							Icon:        mediaFileIcon(pathCopy),
							RemoveLabel: a.tr("移除附件", "Remove attachment"),
							OnRemove: func() {
								a.chatAttachedFiles.Set(slices.DeleteFunc(slices.Clone(a.chatAttachedFiles.Get()), func(v string) bool {
									return v == pathCopy
								}))
							},
						}
					}
					return core.Group(chips)
				})
			},
			Accessory: func(cx *core.Scope) core.Node {
				nodes := []core.Node{
					ui.IconButton{
						Icon:     lucide.Paperclip,
						Label:    a.tr("附加文件", "Attach file"),
						TestID:   "chat-attach-btn",
						Size:     26,
						IconSize: 13.5,
						Tint:     colors.TextMuted,
						OnPress:  attachLocal,
					},
					a.agioModelControls(cx, "chat-model-picker", "chat-effort-picker"),
				}
				if !a.readerOpen && (cur.Bundle != nil || cur.Summary != nil) {
					nodes = append(nodes, chat.Chip{
						TestID:  "chat-open-reader-chip",
						Text:    a.tr("打开阅读分栏", "Open Reader"),
						Icon:    lucide.PanelRight,
						OnPress: a.toggleReaderPane,
					})
				}
				return core.View{
					Style:    core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Wrap: core.Wrap, Gap: 4},
					Children: nodes,
				}
			},
		}

		if topBanner == nil {
			return composer
		}
		return core.View{
			Style:    core.Style{Gap: 8},
			Children: []core.Node{topBanner, composer},
		}
	})
}

func (a *AppState) sessionHeader(_ *core.Scope, colors ThemeTokens, sess *contracts.Session) core.Node {
	stageIndex := pipelineStageIndex(sess)
	stages := []struct {
		id    string
		label string
	}{
		{"probe", a.tr("探源", "Probe")},
		{"transcript", a.tr("字幕或转录", "Transcript")},
		{"summary", a.tr("校对与摘要", "Brief")},
		{"archive", a.tr("归档", "Archive")},
	}

	var steps []core.Node
	for i, st := range stages {
		isDone := stageIndex > i || sess.Status == contracts.StatusReady
		isActive := stageIndex == i && sess.Status != contracts.StatusReady && sess.Status != contracts.StatusFailed

		if i > 0 {
			prevDone := stageIndex > i-1 || sess.Status == contracts.StatusReady
			steps = append(steps, core.View{
				Style: core.Style{
					Width:      core.Pt(14),
					Height:     core.Pt(1),
					FlexShrink: core.Shrink(1),
				},
				StyleFunc: func() core.Style {
					if prevDone {
						return core.Style{Background: colors.BorderLight()}
					}
					return core.Style{Background: colors.Border()}
				},
			})
		}

		steps = append(steps, core.View{
			TestID: "stage-pill-" + st.id,
			Style: core.Style{
				Direction:  core.Row,
				AlignItems: core.AlignCenter,
				Gap:        5,
				FlexShrink: core.NoShrink,
			},
			Children: []core.Node{
				core.View{
					Style: core.Style{
						Width:        core.Pt(5.5),
						Height:       core.Pt(5.5),
						CornerRadius: radiusPill,
						FlexShrink:   core.NoShrink,
					},
					StyleFunc: func() core.Style {
						switch {
						case isDone:
							return core.Style{Background: colors.Success()}
						case isActive:
							return core.Style{Background: colors.Accent()}
						default:
							return core.Style{Background: colors.TextDim()}
						}
					},
				},
				bodyText(st.label, 11.5, func() core.FontWeight {
					if isActive {
						return ui.Semibold
					}
					return ui.Medium
				}(), func() core.Color {
					switch {
					case isDone:
						return colors.TextMuted()
					case isActive:
						return colors.AccentText()
					default:
						return colors.TextDim()
					}
				}),
			},
		})
	}

	var trailing core.Node
	if sess.Bundle != nil && len(sess.Bundle.Segments) > 0 {
		stat := fmt.Sprintf(a.tr("%d 段文稿", "%d segments"), len(sess.Bundle.Segments))
		if n := len(sess.Bundle.Glossary); n > 0 {
			stat += fmt.Sprintf(a.tr(" · %d 项考证", " · %d terms"), n)
		}
		trailing = bodyText(stat, 11, ui.Regular, colors.TextDim)
	}

	children := []core.Node{
		core.View{
			TestID: "pipeline-stage-pills",
			Style: core.Style{
				Direction:  core.Row,
				AlignItems: core.AlignCenter,
				Gap:        7,
				FlexShrink: core.Shrink(1),
				MinWidth:   core.Pt(0),
			},
			Children: steps,
		},
	}
	if trailing != nil {
		children = append(children, ui.Spacer{}, trailing)
	}

	return core.View{
		TestID: "session-header",
		Style: core.Style{
			Direction:  core.Row,
			AlignItems: core.AlignCenter,
			Height:     core.Pt(34),
			Padding:    core.Symmetric(0, 18),
			Borders:    core.Edges{Bottom: 1},
			FlexShrink: core.NoShrink,
			Overflow:   core.Hidden,
		},
		StyleFunc: func() core.Style {
			return core.Style{Background: colors.Bg(), BorderColor: colors.Border()}
		},
		Children: children,
	}
}

func pipelineStageIndex(sess *contracts.Session) int {
	switch sess.Status {
	case contracts.StatusReady:
		return 4
	case contracts.StatusSummarizing:
		return 2
	case contracts.StatusTranscribing:
		return 1
	case contracts.StatusExploring, contracts.StatusWaitingUser:
		if sess.Bundle != nil {
			return 2
		}
		return 0
	default:
		if sess.Summary != nil {
			return 4
		}
		if sess.Bundle != nil {
			return 2
		}
		return 0
	}
}

func (a *AppState) actionRequestCard(_ *core.Scope, colors ThemeTokens, act *contracts.ActionRequest) core.Node {
	inputSig := a.actionInputSignal(act.ID)
	actID := act.ID

	var optionButtons []core.Node
	for _, opt := range act.Options {
		optID := opt.ID
		isPrimary := opt.Primary
		optionButtons = append(optionButtons, base.Button{
			TestID:  "action-opt-" + optID,
			Label:   opt.Label,
			OnPress: func(core.PressEvent) { a.resolveAction(actID, optID) },
			Style: core.Style{
				Height:         core.Pt(30),
				Padding:        core.Symmetric(0, 12),
				CornerRadius:   radiusControl,
				BorderWidth:    1,
				AlignItems:     core.AlignCenter,
				JustifyContent: core.JustifyCenter,
			},
			StyleFunc: func() core.Style {
				if isPrimary {
					return core.Style{
						Background:  colors.Accent(),
						BorderColor: colors.Accent(),
						Hover:       &core.Style{Background: colors.AccentHover()},
					}
				}
				return core.Style{
					Background:  colors.Surface(),
					BorderColor: colors.BorderLight(),
					Hover:       &core.Style{Background: colors.Surface2()},
				}
			},
			Children: []core.Node{
				bodyText(opt.Label, 12, func() core.FontWeight {
					if isPrimary {
						return ui.Semibold
					}
					return ui.Medium
				}(), func() core.Color {
					if isPrimary {
						return colors.OnAccent()
					}
					return colors.Text()
				}),
			},
		})
	}

	cardChildren := []core.Node{
		core.View{
			Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 7},
			Children: []core.Node{
				ui.Icon(lucide.KeyRound, 14, colors.AccentText),
				bodyText(act.Title, 13, ui.Semibold, colors.Text),
			},
		},
		core.Text{
			Content: act.Detail,
			Style:   core.Style{FontSize: 12.5, LineHeight: 19},
			StyleFunc: func() core.Style {
				return core.Style{Color: colors.TextMuted()}
			},
		},
	}

	if act.Kind == contracts.ActionNeedCookie && inputSig != nil {
		cardChildren = append(cardChildren, core.View{
			Style: core.Style{
				Direction:  core.Row,
				AlignItems: core.AlignCenter,
				Gap:        6,
				Width:      core.Pct(100),
			},
			Children: []core.Node{
				core.Input{
					TestID:      "action-input-" + act.ID,
					Label:       a.tr("cookies.txt 文件路径（可选）", "cookies.txt file path (optional)"),
					Value:       inputSig.Get,
					OnChange:    inputSig.Set,
					Placeholder: a.tr("可选：填入或浏览本地 cookies.txt 路径…", "Optional: path to local cookies.txt…"),
					Style: core.Style{
						FlexGrow:     1,
						FlexShrink:   core.Shrink(1),
						MinWidth:     core.Pt(0),
						Height:       core.Pt(30),
						Padding:      core.Symmetric(5, 10),
						CornerRadius: radiusControl,
						BorderWidth:  1,
						FontSize:     12,
						FontFamily:   ui.Mono,
					},
					StyleFunc: func() core.Style {
						return core.Style{
							Background:       colors.Surface(),
							BorderColor:      colors.BorderLight(),
							Color:            colors.Text(),
							PlaceholderColor: colors.TextMuted(),
						}
					},
				},
				ui.IconButton{
					Icon:     lucide.FolderOpen,
					Label:    a.tr("选择 cookies.txt", "Browse cookies.txt"),
					TestID:   "action-cookie-browse-" + act.ID,
					Size:     30,
					IconSize: 14,
					OnPress:  func() { a.pickActionCookieFile(actID) },
				},
			},
		})
	}

	cardChildren = append(cardChildren, core.View{
		Style:    core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 8},
		Children: optionButtons,
	})

	return core.View{
		TestID: "action-card-" + act.ID,
		Style: core.Style{
			Padding:      core.All(14),
			Gap:          10,
			CornerRadius: radiusCard,
			BorderWidth:  1,
		},
		StyleFunc: func() core.Style {
			return core.Style{Background: colors.AccentTint(), BorderColor: colors.AccentDim()}
		},
		Children: cardChildren,
	}
}

func (a *AppState) errorRecoveryCard(_ *core.Scope, colors ThemeTokens, errDetail string) core.Node {
	errDetail = firstNonEmptyStr(errDetail, a.tr("提取失败", "Extraction failed"))
	return core.View{
		TestID:     "error-recovery-card",
		Selectable: true,
		Style: core.Style{
			Padding:      core.All(12),
			Gap:          8,
			CornerRadius: radiusCard,
			BorderWidth:  1,
		},
		StyleFunc: func() core.Style {
			return core.Style{Background: colors.ErrorTint(), BorderColor: colors.Error()}
		},
		Children: []core.Node{
			core.View{
				Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 6},
				Children: []core.Node{
					ui.Icon(lucide.CircleAlert, 14, colors.Error),
					bodyText(errDetail, 12.5, ui.Medium, colors.Error),
				},
			},
			a.ytdlpRetryButton(colors, "recover-update-retry-btn"),
		},
	}
}

func (a *AppState) ytdlpRetryButton(colors ThemeTokens, testID string) core.Node {
	label := a.tr("原地更新 yt-dlp -U 并重试", "Update yt-dlp -U & Retry")
	if a.updatingYTDLP {
		label = a.tr("正在更新 yt-dlp…", "Updating yt-dlp…")
	}
	return base.Button{
		TestID:  testID,
		Label:   label,
		OnPress: func(core.PressEvent) { a.updateYTDLPAndRetry() },
		Style: core.Style{
			Direction:      core.Row,
			AlignItems:     core.AlignCenter,
			JustifyContent: core.JustifyCenter,
			AlignSelf:      core.AlignStart,
			Gap:            6,
			Height:         core.Pt(28),
			Padding:        core.Symmetric(0, 11),
			CornerRadius:   radiusControl,
			BorderWidth:    1,
		},
		StyleFunc: func() core.Style {
			return core.Style{
				Background:  colors.Surface(),
				BorderColor: colors.BorderLight(),
				Hover:       &core.Style{Background: colors.Surface2()},
			}
		},
		Children: []core.Node{
			ui.Icon(lucide.RefreshCw, 12, colors.AccentText),
			bodyText(label, 12, ui.Medium, colors.Text),
		},
	}
}
