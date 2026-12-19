package main

import (
	"fmt"
	"runtime"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/EvilIrving/mediabrief/internal/contracts"
)

const defaultSidebarWidth core.Points = 248

func (a *AppState) sidebarActions(cx *core.Scope) []core.Node {
	colors := themeOf(cx)
	return []core.Node{
		ui.IconButton{
			Icon:     lucide.SquarePen,
			Label:    a.tr("新建会话", "New Session"),
			Shortcut: "mod+n",
			TestID:   "new-session-btn",
			Size:     28,
			IconSize: 15,
			Tint:     colors.TextMuted,
			OnPress:  a.startNewSession,
		},
	}
}

func (a *AppState) sidebarContent(cx *core.Scope) core.Node {
	colors := themeOf(cx)

	searchBox := core.View{
		Style: core.Style{
			Padding:    core.Edges{Top: 2, Right: 10, Bottom: 8, Left: 10},
			Gap:        8,
			FlexShrink: core.NoShrink,
		},
		Children: []core.Node{
			core.View{
				Style: core.Style{
					Direction:    core.Row,
					AlignItems:   core.AlignCenter,
					Gap:          6,
					Padding:      core.Edges{Left: 8, Right: 4},
					Height:       core.Pt(28),
					CornerRadius: radiusControl,
					BorderWidth:  1,
				},
				StyleFunc: func() core.Style {
					return core.Style{
						Background:  ui.Alpha(colors.Text(), 0.05),
						BorderColor: colors.Border(),
					}
				},
				Children: []core.Node{
					ui.Icon(lucide.Search, 12, colors.TextMuted),
					core.Input{
						Ref:         a.sidebarSearchRef,
						TestID:      "sidebar-search-input",
						Label:       a.tr("搜索会话", "Search sessions"),
						Value:       a.sidebarQuery.Get,
						OnChange:    a.sidebarQuery.Set,
						Placeholder: a.tr("搜索会话…", "Search…"),
						Style: core.Style{
							FlexGrow:   1,
							FlexShrink: core.Shrink(1),
							MinWidth:   core.Pt(0),
							Height:     core.Pt(24),
							FontSize:   12,
						},
						StyleFunc: func() core.Style {
							return core.Style{
								Color:            colors.Text(),
								PlaceholderColor: colors.TextDim(),
							}
						},
					},
					core.Show{
						When: func() bool {
							return a.sidebarQuery != nil && a.sidebarQuery.Get() != ""
						},
						Then: func(cx *core.Scope) core.Node {
							return ui.IconButton{
								Icon:     lucide.X,
								Label:    a.tr("清除搜索", "Clear search"),
								TestID:   "sidebar-search-clear",
								Size:     20,
								IconSize: 12,
								Tint:     colors.TextMuted,
								OnPress: func() {
									if a.sidebarQuery != nil {
										a.sidebarQuery.Set("")
									}
								},
							}
						},
					},
				},
			},
			core.View{
				Style: core.Style{Padding: core.Edges{Left: 4}},
				Children: []core.Node{
					bodyText(a.tr("最近会话", "Recent"), 11, ui.Medium, colors.TextMuted),
				},
			},
		},
	}

	sessionList := core.Dynamic(func(cx *core.Scope) core.Node {
		a.track()
		query := ""
		if a.sidebarQuery != nil {
			query = strings.TrimSpace(strings.ToLower(a.sidebarQuery.Get()))
		}
		var sessionNodes []core.Node
		for _, sess := range a.sessions {
			if query != "" {
				hay := strings.ToLower(sess.Title + " " + sess.Platform + " " + sess.SourceURL + " " + sess.LocalFile)
				if !strings.Contains(hay, query) {
					continue
				}
			}
			sessionNodes = append(sessionNodes, a.sidebarSessionRow(cx, colors, sess))
		}
		if len(sessionNodes) == 0 {
			emptyText := a.tr("暂无会话", "No sessions")
			if query != "" {
				emptyText = a.tr("无匹配会话", "No matches")
			}
			sessionNodes = append(sessionNodes, core.View{
				TestID: "sidebar-empty-state",
				Style:  core.Style{Padding: core.Symmetric(14, 12)},
				Children: []core.Node{
					bodyText(emptyText, 12, ui.Regular, colors.TextDim),
				},
			})
		}
		return ui.ScrollView{
			Style:        ui.FillRest,
			EdgeColor:    func() core.Color { return ui.Chrome(cx) },
			ContentStyle: core.Style{Gap: 2, Padding: core.Edges{Top: 0, Right: 8, Bottom: 8, Left: 8}},
			Children:     sessionNodes,
		}
	})

	return core.View{
		TestID: "sidebar",
		Style:  ui.FillRest,
		Children: []core.Node{
			searchBox,
			sessionList,
		},
	}
}

func (a *AppState) sidebarSessionRow(cx *core.Scope, colors ThemeTokens, sess contracts.Session) core.Node {
	selected := sess.ID == a.activeSessionID
	renaming := a.renamingSessionID == sess.ID
	sessID := sess.ID
	hasArtifacts := a.sessionArtifactDir(&sess) != ""

	dotColor := func() core.Color {
		switch sess.Status {
		case contracts.StatusExploring, contracts.StatusTranscribing, contracts.StatusSummarizing:
			return colors.Accent()
		case contracts.StatusWaitingUser:
			return colors.AccentText()
		case contracts.StatusReady:
			return colors.Success()
		case contracts.StatusFailed:
			return colors.Error()
		default:
			return colors.TextMuted()
		}
	}

	platformLabel := platformDisplayName(sess.Platform)
	title := sess.Title
	if title == "" {
		title = a.tr("未命名会话", "Untitled")
	}

	revealLabel := a.tr("在访达中显示", "Reveal in Finder")
	if runtime.GOOS == "windows" {
		revealLabel = a.tr("在资源管理器中显示", "Reveal in Explorer")
	}

	openContextMenu := func(e core.ContextMenuEvent) {
		items := []desktop.MenuItem{
			{
				Label:    a.tr("重命名…", "Rename…"),
				OnSelect: func() { a.beginRenameSession(sessID) },
			},
			{
				Label:    revealLabel,
				Disabled: !hasArtifacts,
				OnSelect: func() { a.openSessionArtifactDir(sessID) },
			},
			{Separator: true},
			{
				Label:    a.tr("删除会话…", "Delete Session…"),
				OnSelect: func() { a.requestDeleteSession(sessID) },
			},
		}
		desktop.PopupMenu(cx, items, e.PagePosition, nil)
	}

	if renaming {
		return core.View{
			TestID: "session-item-" + sessID,
			Style: core.Style{
				Direction:    core.Row,
				AlignItems:   core.AlignCenter,
				CornerRadius: radiusControl,
				Padding:      core.Symmetric(5, 8),
				Gap:          6,
			},
			StyleFunc: func() core.Style {
				return core.Style{
					Background: ui.Alpha(colors.Text(), 0.10),
				}
			},
			Children: []core.Node{
				core.View{
					Style: core.Style{
						Width:        core.Pt(6),
						Height:       core.Pt(6),
						CornerRadius: radiusPill,
						FlexShrink:   core.NoShrink,
					},
					StyleFunc: func() core.Style { return core.Style{Background: dotColor()} },
				},
				core.Input{
					TestID:    "rename-session-input",
					Label:     a.tr("重命名会话", "Rename session"),
					Value:     a.renameInput.Get,
					OnChange:  a.renameInput.Set,
					AutoFocus: true,
					OnSubmit:  func(string) { a.commitRenameSession() },
					OnBlur:    a.commitRenameSession,
					Style: core.Style{
						FlexGrow:     1,
						FlexShrink:   core.Shrink(1),
						MinWidth:     core.Pt(0),
						Height:       core.Pt(24),
						Padding:      core.Symmetric(2, 6),
						CornerRadius: 5,
						BorderWidth:  1,
						FontSize:     12.5,
					},
					StyleFunc: func() core.Style {
						return core.Style{
							Background:  colors.Surface(),
							BorderColor: colors.Accent(),
							Color:       colors.Text(),
						}
					},
				},
			},
		}
	}

	return core.View{
		OnContextMenu: openContextMenu,
		Style: core.Style{
			CornerRadius: radiusControl,
		},
		StyleFunc: func() core.Style {
			if selected {
				return core.Style{
					Background: ui.Alpha(colors.Text(), 0.10),
				}
			}
			return core.Style{
				Background: core.RGBA(0, 0),
				Hover:      &core.Style{Background: ui.Alpha(colors.Text(), 0.06)},
			}
		},
		Children: []core.Node{
			base.Button{
				TestID:  "session-item-" + sessID,
				Label:   title,
				OnPress: func(core.PressEvent) { a.selectSession(sessID) },
				Style: core.Style{
					Width:   core.Pct(100),
					Padding: core.Edges{Top: 6, Right: 8, Bottom: 6, Left: 8},
					Gap:     2,
				},
				Children: []core.Node{
					core.View{
						Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 7},
						Children: []core.Node{
							core.View{
								Style: core.Style{
									Width:        core.Pt(6),
									Height:       core.Pt(6),
									CornerRadius: radiusPill,
									FlexShrink:   core.NoShrink,
								},
								StyleFunc: func() core.Style { return core.Style{Background: dotColor()} },
							},
							core.Text{
								Content:  title,
								MaxLines: 1,
								Style: core.Style{
									FontSize:   12.5,
									FontWeight: ui.Medium,
									FlexGrow:   1,
									FlexShrink: core.Shrink(1),
									MinWidth:   core.Pt(0),
								},
								StyleFunc: func() core.Style {
									return core.Style{Color: colors.Text()}
								},
							},
						},
					},
					core.View{
						Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 6, Padding: core.Edges{Left: 13}},
						Children: []core.Node{
							core.Text{
								Content: platformLabel,
								Style: core.Style{
									FontSize:   10.5,
									FontWeight: ui.Regular,
								},
								StyleFunc: func() core.Style {
									return core.Style{Color: colors.TextMuted()}
								},
							},
							core.Text{
								Content: sessionStatusLabel(a, sess.Status),
								Style:   core.Style{FontSize: 10.5},
								StyleFunc: func() core.Style {
									return core.Style{Color: dotColor()}
								},
							},
						},
					},
				},
			},
		},
	}
}

func (a *AppState) sidebarFooter(cx *core.Scope) []core.Node {
	colors := themeOf(cx)

	themeIcon := func() *core.SVG {
		a.track()
		switch a.settings.Theme {
		case "light":
			return lucide.Moon()
		case "system":
			return lucide.Monitor()
		default:
			return lucide.Sun()
		}
	}

	agentRow := base.Button{
		TestID: "sidebar-agent-status",
		LabelFunc: func() string {
			a.track()
			badge, _ := a.activeAgentStatus()
			return badge
		},
		OnPress: func(core.PressEvent) { a.openSettingsAt("model") },
		Style: core.Style{
			Direction:    core.Row,
			AlignItems:   core.AlignCenter,
			Gap:          6,
			Height:       core.Pt(24),
			Padding:      core.Symmetric(0, 6),
			CornerRadius: radiusControl,
		},
		StyleFunc: func() core.Style {
			return core.Style{
				Background: core.RGBA(0, 0),
				Hover:      &core.Style{Background: ui.Alpha(colors.Text(), 0.08)},
			}
		},
		Children: []core.Node{
			core.View{
				TestID: "sidebar-agent-dot",
				Style: core.Style{
					Width:        core.Pt(7),
					Height:       core.Pt(7),
					CornerRadius: radiusPill,
					FlexShrink:   core.NoShrink,
				},
				StyleFunc: func() core.Style {
					a.track()
					if _, ready := a.activeAgentStatus(); ready {
						return core.Style{Background: colors.Success()}
					}
					return core.Style{Background: colors.Accent()}
				},
			},
			core.Text{
				ContentFunc: func() string {
					a.track()
					badge, _ := a.activeAgentStatus()
					return badge
				},
				MaxLines: 1,
				Style: core.Style{
					FontSize:   11,
					FontWeight: ui.Medium,
					FlexShrink: core.Shrink(1),
					MinWidth:   core.Pt(0),
				},
				StyleFunc: func() core.Style {
					return core.Style{Color: colors.TextMuted()}
				},
			},
		},
	}

	bottomRow := core.View{
		Style: core.Style{
			Direction:  core.Row,
			AlignItems: core.AlignCenter,
			Gap:        4,
			Width:      core.Pct(100),
			MinWidth:   core.Pt(0),
		},
		Children: []core.Node{
			base.Button{
				TestID: "sidebar-asr-status",
				LabelFunc: func() string {
					a.track()
					badge, _ := a.activeASRStatus()
					return badge
				},
				OnPress: func(core.PressEvent) { a.openSettingsAt("asr") },
				Style: core.Style{
					Direction:    core.Row,
					AlignItems:   core.AlignCenter,
					Gap:          6,
					Height:       core.Pt(26),
					Padding:      core.Symmetric(0, 6),
					CornerRadius: radiusControl,
					FlexShrink:   core.Shrink(1),
					MinWidth:     core.Pt(0),
				},
				StyleFunc: func() core.Style {
					return core.Style{
						Background: core.RGBA(0, 0),
						Hover:      &core.Style{Background: ui.Alpha(colors.Text(), 0.08)},
						Active:     &core.Style{Background: ui.Alpha(colors.Text(), 0.14)},
					}
				},
				Children: []core.Node{
					core.View{
						TestID: "sidebar-asr-dot",
						Style: core.Style{
							Width:        core.Pt(7),
							Height:       core.Pt(7),
							CornerRadius: radiusPill,
							FlexShrink:   core.NoShrink,
						},
						StyleFunc: func() core.Style {
							a.track()
							if _, ready := a.activeASRStatus(); ready {
								return core.Style{Background: colors.Success()}
							}
							return core.Style{Background: colors.Accent()}
						},
					},
					core.Text{
						ContentFunc: func() string {
							a.track()
							badge, _ := a.activeASRStatus()
							return badge
						},
						MaxLines: 1,
						Style: core.Style{
							FontSize:   11,
							FontWeight: ui.Medium,
							FlexShrink: core.Shrink(1),
							MinWidth:   core.Pt(0),
						},
						StyleFunc: func() core.Style {
							return core.Style{Color: colors.TextMuted()}
						},
					},
				},
			},
			ui.Spacer{},
			ui.IconButton{
				Icon: lucide.Settings,
				LabelFunc: func() string {
					a.track()
					return a.tr("设置", "Settings")
				},
				Shortcut: "mod+,",
				TestID:   "open-settings-btn",
				Size:     28,
				IconSize: 15,
				Tint:     colors.TextMuted,
				Selected: func() bool {
					a.track()
					return a.showingSettings
				},
				OnPress: a.openSettings,
			},
			ui.IconButton{
				Icon: themeIcon,
				LabelFunc: func() string {
					a.track()
					return a.tr("切换外观", "Toggle Appearance")
				},
				TestID:   "theme-toggle-btn",
				Size:     28,
				IconSize: 15,
				Tint:     colors.TextMuted,
				OnPress:  a.toggleTheme,
			},
		},
	}

	return []core.Node{
		core.View{
			Style: core.Style{
				Gap:        2,
				FlexGrow:   1,
				FlexShrink: core.Shrink(1),
				MinWidth:   core.Pt(0),
			},
			Children: []core.Node{agentRow, bottomRow},
		},
	}
}

func (a *AppState) deleteSessionDialog(cx *core.Scope) core.Node {
	return ui.AlertDialog{
		TestID: "delete-session-dialog",
		Open: func() bool {
			a.track()
			return a.confirmDeleteID != ""
		},
		OnOpenChange: func(open bool, _ base.Reason) {
			if !open {
				a.cancelDeleteSession()
			}
		},
		TitleFunc: func() string {
			a.track()
			return a.tr("删除此会话？", "Delete this session?")
		},
		DescriptionFunc: func() string {
			a.track()
			title := a.tr("未命名会话", "Untitled")
			if sess := a.findSession(a.confirmDeleteID); sess != nil && strings.TrimSpace(sess.Title) != "" {
				title = sess.Title
			}
			return fmt.Sprintf(
				a.tr("确定删除「%s」？会话记录将被移除，无法撤销。", "Delete \"%s\"? This removes the session history and cannot be undone."),
				title,
			)
		},
		Actions: []ui.AlertAction{
			{
				TextFunc: func() string {
					a.track()
					return a.tr("取消", "Cancel")
				},
				Variant: ui.ButtonSecondary,
				Role:    core.AlertCancel,
				OnPress: a.cancelDeleteSession,
			},
			{
				TextFunc: func() string {
					a.track()
					return a.tr("删除", "Delete")
				},
				Variant: ui.ButtonDanger,
				Role:    core.AlertDestructive,
				Default: true,
				TestID:  "confirm-delete-session-btn",
				OnPress: a.confirmDeleteSession,
			},
		},
	}
}

func platformDisplayName(p string) string {
	switch strings.ToLower(p) {
	case "youtube":
		return "YouTube"
	case "bilibili":
		return "Bilibili"
	case "xiaoyuzhou":
		return "小宇宙"
	case "local":
		return "本地文件"
	default:
		return "链接"
	}
}

func sessionStatusLabel(a *AppState, st contracts.SessionStatus) string {
	switch st {
	case contracts.StatusExploring:
		return a.tr("探源中", "Exploring")
	case contracts.StatusWaitingUser:
		return a.tr("待授权", "Action needed")
	case contracts.StatusTranscribing:
		return a.tr("提取/转录中", "Transcribing")
	case contracts.StatusSummarizing:
		return a.tr("生成摘要", "Summarizing")
	case contracts.StatusReady:
		return a.tr("已完成", "Ready")
	case contracts.StatusFailed:
		return a.tr("失败", "Failed")
	default:
		return a.tr("已停止", "Stopped")
	}
}
