package main

import (
	"fmt"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/EvilIrving/mediabrief/internal/contracts"
)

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

// workspaceHeader renders the active session title and platform label inside
// SidebarShell's 48pt unified titlebar. Returns nil on Empty Start or Settings
// so the titlebar stays calm and draggable.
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
		title := strings.TrimSpace(sess.Title)
		if title == "" {
			title = a.tr("整理会话", "Brief Session")
		}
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

	// Keep segmented ui.Tabs mounted across readerTab transitions so its sliding capsule animates smoothly.
	tabsNode := region(cx, func() string {
		a.track()
		if a.showingSettings {
			return "settings"
		}
		sess := a.activeSession()
		if sess == nil || !a.readerOpen || (sess.Bundle == nil && sess.Summary == nil) {
			return "hidden"
		}
		return fmt.Sprintf("tabs|%s|%s", sess.ID, a.settings.UILanguage)
	}, func(cx *core.Scope) core.Node {
		if a.showingSettings {
			return nil
		}
		sess := a.activeSession()
		if sess == nil || !a.readerOpen || (sess.Bundle == nil && sess.Summary == nil) {
			return nil
		}
		return core.View{
			Desktop: core.DesktopViewProps{WindowDrag: core.WindowDragOff},
			Style:   core.Style{Direction: core.Row, AlignItems: core.AlignCenter, FlexShrink: core.NoShrink},
			Children: []core.Node{
				ui.Tabs[string]{
					Variant:  ui.TabsSegmented,
					Size:     ui.SizeSmall,
					TestID:   "reader-tabs",
					Value:    func() string { a.track(); return a.readerTab },
					OnChange: a.setReaderTab,
					Options: []ui.Option[string]{
						{Value: "summary", Label: a.tr("摘要", "Summary"), TestID: "reader-tab-summary"},
						{Value: "transcript", Label: a.tr("逐字稿", "Transcript"), TestID: "reader-tab-transcript"},
						{Value: "artifacts", Label: a.tr("产物", "Artifacts"), TestID: "reader-tab-artifacts"},
					},
				},
			},
		}
	})

	actionsNode := region(cx, func() string {
		a.track()
		if a.showingSettings {
			return "settings"
		}
		sess := a.activeSession()
		if sess == nil || (sess.Bundle == nil && sess.Summary == nil) {
			return "none"
		}
		return fmt.Sprintf("actions|%s|%v|%s|%s|%v", sess.ID, a.readerOpen, a.readerTab, a.settings.UILanguage, cx.Env().OS())
	}, func(cx *core.Scope) core.Node {
		if a.showingSettings {
			return nil
		}
		sess := a.activeSession()
		if sess == nil || (sess.Bundle == nil && sess.Summary == nil) {
			return nil
		}
		var items []core.Node
		if a.readerOpen {
			items = append(items, hairline())
			if a.readerTab != "artifacts" {
				copyLabel := a.tr("复制摘要", "Copy Summary")
				if a.readerTab == "transcript" {
					copyLabel = a.tr("复制逐字稿", "Copy Transcript")
				}
				items = append(items, ui.IconButton{
					Icon:     lucide.Copy,
					Label:    copyLabel,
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

func (a *AppState) chatTimelineKey() string {
	a.track()
	sess := a.activeSession()
	if sess == nil {
		return "none"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s|%s|%s|%s|%v|%v|%s|%d|", sess.ID, sess.Title, sess.Status, sess.StageNote, a.readerOpen, a.updatingYTDLP, a.settings.UILanguage, len(sess.Messages))
	for _, m := range sess.Messages {
		fmt.Fprintf(&b, "%s:%d:%d|", m.ID, len(m.Content), len(m.Tools))
		for _, t := range m.Tools {
			fmt.Fprintf(&b, "%s:%s:%v:%d:%d;", t.ID, t.State, a.expandedTools[t.ID], len(t.Summary), len(t.Output)+len(t.Error))
		}
		if m.Action != nil {
			fmt.Fprintf(&b, "act:%s:%v:%s;", m.Action.ID, m.Action.Resolved, m.Action.ChosenID)
		}
	}
	return b.String()
}

// chatPane renders S02 (Agent Exploring & Cookie Request) and the left column of S03/S04.
// Width is controlled by ui.ResizablePanelGroup in state.go.
func (a *AppState) chatPane(cx *core.Scope) core.Node {
	colors := themeOf(cx)

	headerRegion := region(cx, func() string {
		a.track()
		sess := a.activeSession()
		if sess == nil || sess.Status == contracts.StatusReady || sess.Status == contracts.StatusIdle {
			return "none"
		}
		return fmt.Sprintf("%s|%s|%v|%v|%s", sess.ID, sess.Status, sess.Bundle != nil, sess.Summary != nil, a.settings.UILanguage)
	}, func(cx *core.Scope) core.Node {
		sess := a.activeSession()
		if sess == nil || sess.Status == contracts.StatusReady || sess.Status == contracts.StatusIdle {
			return nil
		}
		return a.sessionHeader(cx, colors, sess)
	})

	timelineRegion := region(cx, a.chatTimelineKey, func(cx *core.Scope) core.Node {
		sess := a.activeSession()
		if sess == nil {
			return nil
		}
		var rows []core.Node
		for _, msg := range sess.Messages {
			rows = append(rows, a.chatMessageView(cx, colors, msg))
		}
		if sess.Status == contracts.StatusFailed {
			rows = append(rows, a.errorRecoveryCard(cx, colors, sess.StageNote))
		}
		return ui.ScrollView{
			TestID:       "chat-timeline",
			Style:        ui.FillRest,
			EdgeColor:    colors.Bg,
			ContentStyle: core.Style{Gap: 14, Padding: core.Symmetric(18, 20)},
			Children:     rows,
		}
	})

	actionBtnRegion := region(cx, func() string {
		a.track()
		return fmt.Sprintf("%s|%v|%s", a.activeSessionID, a.isActiveSessionRunning(), a.settings.UILanguage)
	}, func(cx *core.Scope) core.Node {
		if a.isActiveSessionRunning() {
			return ui.Tooltip{
				Text: a.tr("停止当前任务", "Stop active run"),
				Trigger: base.Button{
					TestID:  "stop-run-btn",
					Label:   a.tr("停止", "Stop"),
					OnPress: func(core.PressEvent) { a.cancelActiveRun() },
					Style: core.Style{
						Direction:      core.Row,
						AlignItems:     core.AlignCenter,
						JustifyContent: core.JustifyCenter,
						Gap:            5,
						Height:         core.Pt(28),
						Padding:        core.Symmetric(0, 10),
						CornerRadius:   radiusControl,
						BorderWidth:    1,
						FlexShrink:     core.NoShrink,
					},
					StyleFunc: func() core.Style {
						return core.Style{
							Background:  colors.ErrorTint(),
							BorderColor: colors.Error(),
						}
					},
					Children: []core.Node{
						ui.Icon(lucide.Square, 11, colors.Error),
						bodyText(a.tr("停止", "Stop"), 12, ui.Medium, colors.Error),
					},
				},
			}
		}
		return ui.Tooltip{
			Text: a.tr("发送", "Send") + "  " + cx.KeyLabel("mod+enter"),
			Trigger: base.Button{
				TestID:  "send-chat-btn",
				Label:   a.tr("发送", "Send"),
				OnPress: func(core.PressEvent) { a.submitChatComposer() },
				Style: core.Style{
					Direction:      core.Row,
					AlignItems:     core.AlignCenter,
					JustifyContent: core.JustifyCenter,
					Gap:            5,
					Height:         core.Pt(28),
					Padding:        core.Symmetric(0, 11),
					CornerRadius:   radiusControl,
					FlexShrink:     core.NoShrink,
				},
				StyleFunc: func() core.Style {
					return core.Style{
						Background: colors.Accent(),
						Hover:      &core.Style{Background: colors.AccentHover()},
					}
				},
				Children: []core.Node{
					ui.Icon(lucide.ArrowUp, 13, colors.OnAccent),
					bodyText(a.tr("发送", "Send"), 12, ui.Semibold, colors.OnAccent),
				},
			},
		}
	})

	composer := core.View{
		TestID: "chat-composer",
		Style: core.Style{
			Padding:    core.Symmetric(10, 16),
			Borders:    core.Edges{Top: 1},
			FlexShrink: core.NoShrink,
		},
		StyleFunc: func() core.Style {
			return core.Style{Background: colors.Bg(), BorderColor: colors.Border()}
		},
		Children: []core.Node{
			core.View{
				Style: core.Style{
					Direction:    core.Row,
					AlignItems:   core.AlignCenter,
					Gap:          8,
					Padding:      core.Edges{Top: 4, Right: 5, Bottom: 4, Left: 12},
					CornerRadius: radiusButton,
					BorderWidth:  1,
				},
				StyleFunc: func() core.Style {
					return core.Style{
						Background:  colors.Surface(),
						BorderColor: colors.BorderLight(),
					}
				},
				Children: []core.Node{
					core.Input{
						TestID:      "chat-input",
						Label:       a.tr("继续对话或粘贴新链接", "Follow up or paste another link"),
						Value:       a.chatInput.Get,
						OnChange:    a.chatInput.Set,
						OnSubmit:    func(string) { a.submitChatComposer() },
						Placeholder: a.tr("继续追问、粘贴新链接，或补充整理要求…", "Ask a follow-up, paste another URL, or refine output…"),
						Style: core.Style{
							FlexGrow:   1,
							FlexShrink: core.Shrink(1),
							MinWidth:   core.Pt(0),
							Height:     core.Pt(30),
							Padding:    core.Symmetric(4, 0),
							FontSize:   13,
						},
						StyleFunc: func() core.Style {
							return core.Style{
								Background:       core.RGBA(0, 0),
								Color:            colors.Text(),
								PlaceholderColor: colors.TextMuted(),
							}
						},
					},
					actionBtnRegion,
				},
			},
		},
	}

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
			timelineRegion,
			composer,
		},
	}
}

// sessionHeader renders a slim 34pt horizontal 4-step pipeline progress strip.
// Session title and reader toggle live in the unified titlebar (workspaceHeader).
func (a *AppState) sessionHeader(cx *core.Scope, colors ThemeTokens, sess *contracts.Session) core.Node {
	stageIndex := pipelineStageIndex(sess)
	stages := []struct {
		id    string
		label string
	}{
		{"probe", a.tr("探源", "Probe")},
		{"transcript", a.tr("字幕或转录", "Transcript")},
		{"summary", a.tr("摘要", "Summary")},
		{"archive", a.tr("归档", "Archive")},
	}

	var steps []core.Node
	for i, st := range stages {
		done := stageIndex > i || sess.Status == contracts.StatusReady
		active := stageIndex == i && sess.Status != contracts.StatusReady && sess.Status != contracts.StatusFailed
		isDone := done
		isActive := active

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
		Children: []core.Node{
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
		},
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

func (a *AppState) chatMessageView(cx *core.Scope, colors ThemeTokens, msg contracts.ChatMessage) core.Node {
	if msg.Role == contracts.RoleUser {
		return core.View{
			TestID:     "chat-msg-user-" + msg.ID,
			Selectable: true,
			Style: core.Style{
				AlignSelf:    core.AlignEnd,
				MaxWidth:     core.Pct(84),
				Padding:      core.Symmetric(9, 13),
				CornerRadius: radiusCard,
				BorderWidth:  1,
			},
			StyleFunc: func() core.Style {
				return core.Style{Background: colors.Surface2(), BorderColor: colors.Border()}
			},
			Children: []core.Node{
				core.Text{
					Content: msg.Content,
					Style:   core.Style{FontSize: 13.5, LineHeight: 21},
					StyleFunc: func() core.Style {
						return core.Style{Color: colors.Text()}
					},
				},
			},
		}
	}

	var children []core.Node
	for _, tool := range msg.Tools {
		children = append(children, a.toolCallCard(cx, colors, tool))
	}
	if strings.TrimSpace(msg.Content) != "" {
		children = append(children, core.View{
			Selectable: true,
			Style:      core.Style{Padding: core.Symmetric(2, 2)},
			Children: []core.Node{
				core.Text{
					Content: msg.Content,
					Style:   core.Style{FontSize: 13.5, LineHeight: 22},
					StyleFunc: func() core.Style {
						return core.Style{Color: colors.Text()}
					},
				},
			},
		})
	}
	if msg.Action != nil {
		children = append(children, a.actionRequestCard(cx, colors, msg.Action))
	}

	return core.View{
		TestID: "chat-msg-assistant-" + msg.ID,
		Style: core.Style{
			AlignSelf: core.AlignStretch,
			Gap:       8,
		},
		Children: children,
	}
}

func (a *AppState) toolCallCard(cx *core.Scope, colors ThemeTokens, tool contracts.ToolEvent) core.Node {
	expanded := a.expandedTools[tool.ID]
	toolID := tool.ID

	var statusNode core.Node
	switch tool.State {
	case contracts.ToolRunning:
		statusNode = core.View{
			Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 5, FlexShrink: core.NoShrink},
			Children: []core.Node{
				core.View{
					Style:     core.Style{Width: core.Pt(5.5), Height: core.Pt(5.5), CornerRadius: radiusPill},
					StyleFunc: func() core.Style { return core.Style{Background: colors.Accent()} },
				},
				bodyText(a.tr("执行中", "Running"), 11, ui.Medium, colors.AccentText),
			},
		}
	case contracts.ToolFailed:
		statusNode = core.View{
			Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 4, FlexShrink: core.NoShrink},
			Children: []core.Node{
				ui.Icon(lucide.CircleAlert, 11.5, colors.Error),
				bodyText(a.tr("失败", "Failed"), 11, ui.Medium, colors.Error),
			},
		}
	default:
		statusNode = core.View{
			Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 4, FlexShrink: core.NoShrink},
			Children: []core.Node{
				ui.Icon(lucide.Check, 11.5, colors.Success),
				bodyText(a.tr("完成", "Done"), 11, ui.Medium, colors.TextMuted),
			},
		}
	}

	chevron := lucide.ChevronRight
	if expanded {
		chevron = lucide.ChevronDown
	}

	headerRow := base.Button{
		TestID:  "tool-toggle-" + toolID,
		Label:   tool.Name,
		OnPress: func(core.PressEvent) { a.toggleToolExpanded(toolID) },
		Style: core.Style{
			Direction:      core.Row,
			AlignItems:     core.AlignCenter,
			JustifyContent: core.JustifySpaceBetween,
			Padding:        core.Symmetric(7, 10),
			Gap:            8,
		},
		StyleFunc: func() core.Style {
			return core.Style{
				Background: core.RGBA(0, 0),
				Hover:      &core.Style{Background: colors.Surface2()},
			}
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
					ui.Icon(chevron, 12, colors.TextDim),
					monoText(tool.Name, 11.5, ui.Medium, colors.Text),
					core.Text{
						Content:  tool.Summary,
						MaxLines: 1,
						Style:    core.Style{FontSize: 11.5, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
						StyleFunc: func() core.Style {
							return core.Style{Color: colors.TextMuted()}
						},
					},
				},
			},
			statusNode,
		},
	}

	cardChildren := []core.Node{headerRow}
	if expanded {
		var details []core.Node
		if tool.ArgsJSON != "" {
			details = append(details, core.Text{
				Content: "args: " + tool.ArgsJSON,
				Style:   core.Style{FontFamily: ui.Mono, FontSize: 11, LineHeight: 17},
				StyleFunc: func() core.Style {
					return core.Style{Color: colors.TextMuted()}
				},
			})
		}
		if tool.Output != "" {
			details = append(details, core.Text{
				Content: tool.Output,
				Style:   core.Style{FontFamily: ui.Mono, FontSize: 11, LineHeight: 17},
				StyleFunc: func() core.Style {
					return core.Style{Color: colors.Text()}
				},
			})
		}
		if tool.Error != "" {
			details = append(details, core.Text{
				Content: "error: " + tool.Error,
				Style:   core.Style{FontFamily: ui.Mono, FontSize: 11, LineHeight: 17},
				StyleFunc: func() core.Style {
					return core.Style{Color: colors.Error()}
				},
			})
		}
		if tool.State == contracts.ToolFailed {
			details = append(details, a.ytdlpRetryButton(colors, "tool-recover-"+toolID))
		}
		if len(details) == 0 {
			details = append(details, bodyText(a.tr("无详细输出", "No detailed output"), 11, ui.Regular, colors.TextDim))
		}
		cardChildren = append(cardChildren, core.View{
			TestID:     "tool-detail-" + toolID,
			Selectable: true,
			Style: core.Style{
				Padding: core.Symmetric(8, 12),
				Borders: core.Edges{Top: 1},
				Gap:     5,
			},
			StyleFunc: func() core.Style {
				return core.Style{Background: colors.Surface2(), BorderColor: colors.Border()}
			},
			Children: details,
		})
	}

	return core.View{
		TestID: "tool-card-" + tool.Name,
		Style: core.Style{
			CornerRadius: radiusControl,
			BorderWidth:  1,
			Overflow:     core.Hidden,
		},
		StyleFunc: func() core.Style {
			return core.Style{Background: colors.Surface(), BorderColor: colors.Border()}
		},
		Children: cardChildren,
	}
}

func (a *AppState) actionRequestCard(cx *core.Scope, colors ThemeTokens, act *contracts.ActionRequest) core.Node {
	if act.Resolved {
		label := act.ChosenID
		for _, opt := range act.Options {
			if opt.ID == act.ChosenID {
				label = opt.Label
				break
			}
		}
		return core.View{
			TestID: "action-resolved-" + act.ID,
			Style: core.Style{
				Direction:    core.Row,
				AlignItems:   core.AlignCenter,
				Gap:          6,
				AlignSelf:    core.AlignStart,
				Padding:      core.Symmetric(5, 10),
				CornerRadius: radiusControl,
				BorderWidth:  1,
			},
			StyleFunc: func() core.Style {
				return core.Style{Background: colors.SuccessTint(), BorderColor: colors.Border()}
			},
			Children: []core.Node{
				ui.Icon(lucide.Check, 12.5, colors.Success),
				bodyText(a.tr("已确认：", "Resolved: ")+label, 12, ui.Medium, colors.Success),
			},
		}
	}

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

func (a *AppState) errorRecoveryCard(cx *core.Scope, colors ThemeTokens, errDetail string) core.Node {
	if strings.TrimSpace(errDetail) == "" {
		errDetail = a.tr("提取失败", "Extraction failed")
	}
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
