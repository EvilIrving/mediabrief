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

func (a *AppState) revealFolderLabel(cx *core.Scope) string {
	if cx.Env().OS() == core.OSMacOS {
		return a.tr("在访达中打开", "Reveal in Finder")
	}
	return a.tr("打开目录", "Open Folder")
}

// readerPane renders S03 (Split Chat + Streaming Summary) & S04 (Transcript & Artifacts)
// as a flush split pane separated naturally by ResizablePanelGroup's hairline divider.
func (a *AppState) readerPane(cx *core.Scope) core.Node {
	colors := themeOf(cx)

	// Keep reader-topbar mounted across tab changes so ui.Tabs plays its native sliding capsule animation.
	topBar := region(cx, func() string {
		a.track()
		return fmt.Sprintf("%s|%v", a.settings.UILanguage, cx.Env().OS())
	}, func(cx *core.Scope) core.Node {
		toolbarBtn := func(id, label string, icon func() *core.SVG, onPress func()) core.Node {
			return base.Button{
				TestID:  id,
				Label:   label,
				OnPress: func(core.PressEvent) { onPress() },
				Style: core.Style{
					Direction:      core.Row,
					AlignItems:     core.AlignCenter,
					JustifyContent: core.JustifyCenter,
					Gap:            5,
					Height:         core.Pt(26),
					Padding:        core.Symmetric(0, 8),
					CornerRadius:   radiusControl,
					FlexShrink:     core.NoShrink,
				},
				StyleFunc: func() core.Style {
					return core.Style{
						Background: core.RGBA(0, 0),
						Hover:      &core.Style{Background: colors.Surface2()},
						Active:     &core.Style{Background: colors.Surface3()},
					}
				},
				Children: []core.Node{
					ui.Icon(icon, 12.5, colors.TextMuted),
					bodyText(label, 11.5, ui.Medium, colors.Text),
				},
			}
		}

		return core.View{
			TestID: "reader-topbar",
			Style: core.Style{
				Direction:      core.Row,
				AlignItems:     core.AlignCenter,
				JustifyContent: core.JustifySpaceBetween,
				Height:         core.Pt(44),
				Padding:        core.Symmetric(0, 14),
				Gap:            8,
				Borders:        core.Edges{Bottom: 1},
				FlexShrink:     core.NoShrink,
			},
			StyleFunc: func() core.Style {
				return core.Style{Background: colors.Surface(), BorderColor: colors.Border()}
			},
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
				core.View{
					Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 2, FlexShrink: core.NoShrink},
					Children: []core.Node{
						toolbarBtn("reader-copy-btn", a.tr("复制", "Copy"), lucide.Copy, a.copyActiveContent),
						toolbarBtn("reader-export-btn", a.tr("导出 MD", "Export MD"), lucide.Download, a.exportActiveMarkdown),
						toolbarBtn("reader-open-dir-btn", a.revealFolderLabel(cx), lucide.FolderOpen, a.openActiveArtifactDir),
					},
				},
			},
		}
	})

	bodyRegion := region(cx, func() string {
		a.track()
		return a.readerTab + "|" + a.settings.UILanguage
	}, func(cx *core.Scope) core.Node {
		switch a.readerTab {
		case "transcript":
			return a.readerTranscriptTab(cx, colors)
		case "artifacts":
			return a.readerArtifactsTab(cx, colors)
		default:
			return a.readerSummaryTab(cx, colors)
		}
	})

	return core.View{
		TestID: "reader-pane",
		Style: core.Style{
			FlexGrow:   1,
			FlexShrink: core.Shrink(1),
			Width:      core.Pct(100),
			Height:     core.Pct(100),
			MinWidth:   core.Pt(0),
			MinHeight:  core.Pt(0),
		},
		StyleFunc: func() core.Style {
			return core.Style{Background: colors.Surface()}
		},
		Children: []core.Node{
			topBar,
			bodyRegion,
		},
	}
}

func (a *AppState) readerSummaryTab(cx *core.Scope, colors ThemeTokens) core.Node {
	return region(cx, func() string {
		a.track()
		sess := a.activeSession()
		if sess == nil {
			return "none"
		}
		mdLen := 0
		model := ""
		if sess.Summary != nil {
			mdLen = len(sess.Summary.SummaryMarkdown)
			model = sess.Summary.Model
		}
		return fmt.Sprintf("%s|%s|%d|%s|%s", sess.ID, sess.Status, mdLen, model, a.settings.UILanguage)
	}, func(cx *core.Scope) core.Node {
		sess := a.activeSession()
		if sess == nil {
			return nil
		}
		var children []core.Node
		if sess.Status == contracts.StatusSummarizing {
			children = append(children, core.View{
				TestID: "summary-streaming-banner",
				Style: core.Style{
					Direction:    core.Row,
					AlignItems:   core.AlignCenter,
					Gap:          8,
					Padding:      core.Symmetric(8, 12),
					CornerRadius: radiusControl,
					BorderWidth:  1,
				},
				StyleFunc: func() core.Style {
					return core.Style{Background: colors.AccentTint(), BorderColor: colors.AccentDim()}
				},
				Children: []core.Node{
					ui.Spinner{Size: 14},
					bodyText(a.tr("正在流式生成结构化摘要…", "Streaming structured summary…"), 12, ui.Medium, colors.AccentText),
				},
			})
		}

		md := ""
		if sess.Summary != nil {
			md = sess.Summary.SummaryMarkdown
		}
		if strings.TrimSpace(md) == "" {
			children = append(children, core.View{
				Style: core.Style{Padding: core.Symmetric(24, 4)},
				Children: []core.Node{
					bodyText(a.tr("等待摘要内容生成…", "Waiting for summary output…"), 13.5, ui.Regular, colors.TextMuted),
				},
			})
		} else {
			children = append(children, renderMarkdownBlocks(colors, md)...)
		}

		readingColumn := core.View{
			Selectable: true,
			Style: core.Style{
				Width:    core.Pct(100),
				MaxWidth: core.Pt(680),
				Gap:      10,
			},
			Children: children,
		}

		return ui.ScrollView{
			TestID:       "reader-panel-summary",
			Style:        ui.FillRest,
			EdgeColor:    colors.Surface,
			ContentStyle: core.Style{AlignItems: core.AlignCenter, Padding: core.Symmetric(24, 24)},
			Children:     []core.Node{readingColumn},
		}
	})
}

func parseOrderedListItem(line string) (string, string, bool) {
	i := 0
	for i < len(line) && line[i] >= '0' && line[i] <= '9' {
		i++
	}
	if i == 0 || i+1 >= len(line) || line[i] != '.' || line[i+1] != ' ' {
		return "", "", false
	}
	return line[:i+1], strings.TrimSpace(line[i+2:]), true
}

func stripInlineMarkdown(s string) string {
	s = strings.ReplaceAll(s, "**", "")
	s = strings.ReplaceAll(s, "__", "")
	return s
}

func renderMarkdownBlocks(colors ThemeTokens, md string) []core.Node {
	var nodes []core.Node
	lines := strings.Split(strings.ReplaceAll(md, "\r\n", "\n"), "\n")
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		switch {
		case line == "---" || line == "***" || line == "___":
			nodes = append(nodes, core.View{
				Style: core.Style{
					Width:  core.Pct(100),
					Height: core.Pt(1),
					Margin: core.Symmetric(6, 0),
				},
				StyleFunc: func() core.Style {
					return core.Style{Background: colors.Border()}
				},
			})
		case strings.HasPrefix(line, "### "):
			nodes = append(nodes, core.Text{
				Content: stripInlineMarkdown(strings.TrimPrefix(line, "### ")),
				Style:   core.Style{FontSize: 14, FontWeight: ui.Semibold, LineHeight: 22, Padding: core.Edges{Top: 8}},
				StyleFunc: func() core.Style {
					return core.Style{Color: colors.Text()}
				},
			})
		case strings.HasPrefix(line, "## "):
			nodes = append(nodes, core.Text{
				Content: stripInlineMarkdown(strings.TrimPrefix(line, "## ")),
				Style:   core.Style{FontSize: 15.5, FontWeight: ui.Semibold, LineHeight: 23, Padding: core.Edges{Top: 12, Bottom: 2}},
				StyleFunc: func() core.Style {
					return core.Style{Color: colors.AccentText()}
				},
			})
		case strings.HasPrefix(line, "# "):
			nodes = append(nodes, core.Text{
				Content: stripInlineMarkdown(strings.TrimPrefix(line, "# ")),
				Style:   core.Style{FontSize: 20, FontWeight: ui.Bold, LineHeight: 28, Padding: core.Edges{Top: 4, Bottom: 2}},
				StyleFunc: func() core.Style {
					return core.Style{Color: colors.Text()}
				},
			})
		case strings.HasPrefix(line, "> "):
			quoteText := stripInlineMarkdown(strings.TrimSpace(strings.TrimPrefix(line, "> ")))
			nodes = append(nodes, core.View{
				Style: core.Style{
					Padding:      core.Edges{Top: 6, Right: 12, Bottom: 6, Left: 12},
					Borders:      core.Edges{Left: 2.5},
					CornerRadius: 4,
				},
				StyleFunc: func() core.Style {
					return core.Style{Background: colors.Surface2(), BorderColor: colors.AccentDim()}
				},
				Children: []core.Node{
					core.Text{
						Content: quoteText,
						Style:   core.Style{FontSize: 13.5, LineHeight: 22},
						StyleFunc: func() core.Style {
							return core.Style{Color: colors.TextMuted()}
						},
					},
				},
			})
		case strings.HasPrefix(line, "- ") || strings.HasPrefix(line, "* "):
			itemText := stripInlineMarkdown(strings.TrimSpace(line[2:]))
			nodes = append(nodes, core.View{
				Style: core.Style{Direction: core.Row, AlignItems: core.AlignStart, Gap: 9, Padding: core.Edges{Left: 4}},
				Children: []core.Node{
					core.View{
						Style: core.Style{
							Width:        core.Pt(4.5),
							Height:       core.Pt(4.5),
							CornerRadius: radiusPill,
							Margin:       core.Edges{Top: 9},
							FlexShrink:   core.NoShrink,
						},
						StyleFunc: func() core.Style { return core.Style{Background: colors.Accent()} },
					},
					core.Text{
						Content: itemText,
						Style:   core.Style{FontSize: 14, LineHeight: 23, FlexGrow: 1, FlexShrink: core.Shrink(1)},
						StyleFunc: func() core.Style {
							return core.Style{Color: colors.Text()}
						},
					},
				},
			})
		default:
			if num, itemText, ok := parseOrderedListItem(line); ok {
				nodes = append(nodes, core.View{
					Style: core.Style{Direction: core.Row, AlignItems: core.AlignStart, Gap: 8, Padding: core.Edges{Left: 2}},
					Children: []core.Node{
						core.View{
							Style: core.Style{Width: core.Pt(22), FlexShrink: core.NoShrink, Padding: core.Edges{Top: 2}},
							Children: []core.Node{
								monoText(num, 12, ui.Medium, colors.AccentText),
							},
						},
						core.Text{
							Content: stripInlineMarkdown(itemText),
							Style:   core.Style{FontSize: 14, LineHeight: 23, FlexGrow: 1, FlexShrink: core.Shrink(1)},
							StyleFunc: func() core.Style {
								return core.Style{Color: colors.Text()}
							},
						},
					},
				})
				continue
			}
			nodes = append(nodes, core.Text{
				Content: stripInlineMarkdown(line),
				Style:   core.Style{FontSize: 14, LineHeight: 23},
				StyleFunc: func() core.Style {
					return core.Style{Color: colors.Text()}
				},
			})
		}
	}
	return nodes
}

func (a *AppState) readerTranscriptTab(cx *core.Scope, colors ThemeTokens) core.Node {
	// Search bar stays mounted outside the reactive list so typing never loses focus.
	searchBar := core.View{
		Style: core.Style{
			Padding:    core.Symmetric(8, 16),
			Borders:    core.Edges{Bottom: 1},
			FlexShrink: core.NoShrink,
		},
		StyleFunc: func() core.Style {
			return core.Style{Background: colors.Surface(), BorderColor: colors.Border()}
		},
		Children: []core.Node{
			core.View{
				Style: core.Style{
					Direction:    core.Row,
					AlignItems:   core.AlignCenter,
					Gap:          7,
					Height:       core.Pt(30),
					Padding:      core.Symmetric(0, 9),
					CornerRadius: radiusControl,
					BorderWidth:  1,
				},
				StyleFunc: func() core.Style {
					return core.Style{Background: colors.Surface2(), BorderColor: colors.Border()}
				},
				Children: []core.Node{
					ui.Icon(lucide.Search, 13, colors.TextMuted),
					core.Input{
						Ref:         a.transcriptSearchRef,
						TestID:      "transcript-search-input",
						Role:        core.RoleSearchField,
						Label:       a.tr("搜索逐字稿", "Search transcript"),
						Value:       a.transcriptQuery.Get,
						OnChange:    a.transcriptQuery.Set,
						Placeholder: a.tr("搜索逐字稿关键词…", "Filter transcript segments…"),
						Style: core.Style{
							FlexGrow:   1,
							FlexShrink: core.Shrink(1),
							MinWidth:   core.Pt(0),
							Height:     core.Pt(26),
							Padding:    core.Symmetric(2, 0),
							FontSize:   12.5,
						},
						StyleFunc: func() core.Style {
							return core.Style{
								Background:       core.RGBA(0, 0),
								Color:            colors.Text(),
								PlaceholderColor: colors.TextMuted(),
							}
						},
					},
					core.Show{
						When: func() bool { return a.transcriptQuery.Get() != "" },
						Then: func(cx *core.Scope) core.Node {
							return ui.IconButton{
								Icon:     lucide.X,
								Label:    a.tr("清除搜索", "Clear search"),
								TestID:   "transcript-search-clear-btn",
								Size:     22,
								IconSize: 12,
								Tint:     colors.TextMuted,
								OnPress:  func() { a.transcriptQuery.Set("") },
							}
						},
					},
				},
			},
		},
	}

	segmentList := core.Dynamic(func(cx *core.Scope) core.Node {
		a.track()
		query := strings.TrimSpace(strings.ToLower(a.transcriptQuery.Get()))
		sess := a.activeSession()
		if sess == nil || sess.Bundle == nil || len(sess.Bundle.Segments) == 0 {
			return core.View{
				Style: core.Style{Padding: core.All(24)},
				Children: []core.Node{
					bodyText(a.tr("暂无逐字稿分段", "No transcript segments yet"), 13, ui.Regular, colors.TextMuted),
				},
			}
		}
		var rows []core.Node
		matches := 0
		for idx, seg := range sess.Bundle.Segments {
			matched := query != "" && strings.Contains(strings.ToLower(seg.Text), query)
			if query != "" && !matched {
				continue
			}
			if matched {
				matches++
			}
			ts := fmt.Sprintf("[%s]", formatTimestamp(seg.Start))
			isHighlight := matched
			tsColor := colors.TextDim
			if isHighlight {
				tsColor = colors.AccentText
			}
			rows = append(rows, core.View{
				TestID:     fmt.Sprintf("transcript-seg-%d", idx),
				Selectable: true,
				Style: core.Style{
					Direction:    core.Row,
					AlignItems:   core.AlignStart,
					Gap:          12,
					Padding:      core.Symmetric(8, 10),
					CornerRadius: radiusControl,
				},
				StyleFunc: func() core.Style {
					if isHighlight {
						return core.Style{Background: colors.AccentTint(), BorderWidth: 1, BorderColor: colors.AccentDim()}
					}
					return core.Style{Background: core.RGBA(0, 0)}
				},
				Children: []core.Node{
					core.View{
						Style: core.Style{Width: core.Pt(58), FlexShrink: core.NoShrink, Padding: core.Edges{Top: 2}},
						Children: []core.Node{
							monoText(ts, 11.5, ui.Medium, tsColor),
						},
					},
					core.Text{
						Content: seg.Text,
						Style:   core.Style{FontSize: 13.5, LineHeight: 22, FlexGrow: 1, FlexShrink: core.Shrink(1)},
						StyleFunc: func() core.Style {
							return core.Style{Color: colors.Text()}
						},
					},
				},
			})
		}

		if len(rows) == 0 {
			rows = append(rows, core.View{
				Style: core.Style{Padding: core.All(16)},
				Children: []core.Node{
					bodyText(a.tr("未找到匹配的逐字稿片段", "No matching transcript segments"), 12.5, ui.Regular, colors.TextMuted),
				},
			})
		} else if query != "" {
			rows = append([]core.Node{
				core.View{
					TestID: "transcript-match-count",
					Style:  core.Style{Padding: core.Edges{Bottom: 4, Left: 6}},
					Children: []core.Node{
						bodyText(fmt.Sprintf(a.tr("匹配到 %d 条片段", "%d matching segments"), matches), 11.5, ui.Medium, colors.AccentText),
					},
				},
			}, rows...)
		}

		return ui.ScrollView{
			Style:        ui.FillRest,
			EdgeColor:    colors.Surface,
			ContentStyle: core.Style{Padding: core.Symmetric(14, 16), Gap: 2},
			Children: []core.Node{
				core.View{
					Selectable: true,
					Style:      core.Style{Gap: 2},
					Children:   rows,
				},
			},
		}
	})

	return core.View{
		TestID: "reader-panel-transcript",
		Style:  ui.FillRest,
		Children: []core.Node{
			searchBar,
			segmentList,
		},
	}
}

func (a *AppState) readerArtifactsTab(cx *core.Scope, colors ThemeTokens) core.Node {
	return region(cx, func() string {
		a.track()
		sess := a.activeSession()
		if sess == nil {
			return "none"
		}
		return fmt.Sprintf("%s|%v|%v|%s|%v", sess.ID, sess.Bundle != nil, sess.Summary != nil, a.settings.UILanguage, cx.Env().OS())
	}, func(cx *core.Scope) core.Node {
		sess := a.activeSession()
		if sess == nil {
			return nil
		}
		dir := ""
		if sess.Summary != nil && sess.Summary.ArtifactDir != "" {
			dir = sess.Summary.ArtifactDir
		} else if sess.Bundle != nil && sess.Bundle.ArtifactDir != "" {
			dir = sess.Bundle.ArtifactDir
		}
		if dir == "" {
			dir = "~/.mediabrief/artifacts/" + sess.ID
		}

		hasBundle := sess.Bundle != nil
		hasSummary := sess.Summary != nil

		files := []struct {
			name  string
			ready bool
		}{
			{"source.txt", hasBundle},
			{"segments.json", hasBundle},
			{"meta.json", hasBundle},
			{"summary.md", hasSummary},
			{"transcript.md", hasBundle || hasSummary},
		}

		var rows []core.Node
		for idx, f := range files {
			ready := f.ready
			isLast := idx == len(files)-1
			rowBorders := core.Edges{Bottom: 1}
			if isLast {
				rowBorders = core.Edges{}
			}
			rows = append(rows, core.View{
				TestID: "artifact-pill-" + f.name,
				Style: core.Style{
					Direction:      core.Row,
					AlignItems:     core.AlignCenter,
					JustifyContent: core.JustifySpaceBetween,
					Padding:        core.Symmetric(10, 12),
					Borders:        rowBorders,
					Gap:            10,
				},
				StyleFunc: func() core.Style {
					return core.Style{BorderColor: colors.Border()}
				},
				Children: []core.Node{
					core.View{
						Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8},
						Children: []core.Node{
							ui.Icon(lucide.FileText, 13.5, func() core.Color {
								if ready {
									return colors.AccentText()
								}
								return colors.TextDim()
							}),
							monoText(f.name, 12, ui.Medium, func() core.Color {
								if ready {
									return colors.Text()
								}
								return colors.TextMuted()
							}),
						},
					},
					core.View{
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
								},
								StyleFunc: func() core.Style {
									if ready {
										return core.Style{Background: colors.Success()}
									}
									return core.Style{Background: colors.TextDim()}
								},
							},
							bodyText(func() string {
								if ready {
									return a.tr("已归档", "Ready")
								}
								return a.tr("待生成", "Pending")
							}(), 11, ui.Medium, func() core.Color {
								if ready {
									return colors.TextMuted()
								}
								return colors.TextDim()
							}),
						},
					},
				},
			})
		}

		revealLabel := a.revealFolderLabel(cx)
		actionsRow := core.View{
			Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8, Padding: core.Edges{Top: 4}},
			Children: []core.Node{
				base.Button{
					TestID:  "artifact-open-dir-btn",
					Label:   revealLabel,
					OnPress: func(core.PressEvent) { a.openActiveArtifactDir() },
					Style: core.Style{
						Direction:      core.Row,
						AlignItems:     core.AlignCenter,
						JustifyContent: core.JustifyCenter,
						Gap:            6,
						Height:         core.Pt(32),
						Padding:        core.Symmetric(0, 12),
						CornerRadius:   radiusControl,
						BorderWidth:    1,
					},
					StyleFunc: func() core.Style {
						return core.Style{
							Background:  colors.Surface2(),
							BorderColor: colors.BorderLight(),
							Hover:       &core.Style{Background: colors.Surface3()},
						}
					},
					Children: []core.Node{
						ui.Icon(lucide.FolderOpen, 13.5, colors.Text),
						bodyText(revealLabel, 12, ui.Medium, colors.Text),
					},
				},
				base.Button{
					TestID:  "artifact-export-btn",
					Label:   a.tr("导出 Markdown", "Export Markdown"),
					OnPress: func(core.PressEvent) { a.exportActiveMarkdown() },
					Style: core.Style{
						Direction:      core.Row,
						AlignItems:     core.AlignCenter,
						JustifyContent: core.JustifyCenter,
						Gap:            6,
						Height:         core.Pt(32),
						Padding:        core.Symmetric(0, 12),
						CornerRadius:   radiusControl,
					},
					StyleFunc: func() core.Style {
						return core.Style{
							Background: colors.Accent(),
							Hover:      &core.Style{Background: colors.AccentHover()},
						}
					},
					Children: []core.Node{
						ui.Icon(lucide.Download, 13.5, colors.OnAccent),
						bodyText(a.tr("导出 Markdown", "Export Markdown"), 12, ui.Semibold, colors.OnAccent),
					},
				},
			},
		}

		contentColumn := core.View{
			Style: core.Style{
				Width:    core.Pct(100),
				MaxWidth: core.Pt(680),
				Gap:      14,
			},
			Children: []core.Node{
				core.View{
					Style: core.Style{Gap: 5},
					Children: []core.Node{
						bodyText(a.tr("产物归档目录", "Artifact Directory"), 11.5, ui.Semibold, colors.TextMuted),
						core.View{
							Selectable: true,
							Style: core.Style{
								Padding:      core.Symmetric(8, 11),
								CornerRadius: radiusControl,
								BorderWidth:  1,
							},
							StyleFunc: func() core.Style {
								return core.Style{Background: colors.Surface2(), BorderColor: colors.Border()}
							},
							Children: []core.Node{
								monoText(dir, 11.5, ui.Regular, colors.Text),
							},
						},
					},
				},
				core.View{
					Style: core.Style{
						CornerRadius: radiusControl,
						BorderWidth:  1,
						Overflow:     core.Hidden,
					},
					StyleFunc: func() core.Style {
						return core.Style{Background: colors.Surface2(), BorderColor: colors.Border()}
					},
					Children: rows,
				},
				actionsRow,
			},
		}

		return ui.ScrollView{
			TestID:       "reader-panel-artifacts",
			Style:        ui.FillRest,
			EdgeColor:    colors.Surface,
			ContentStyle: core.Style{AlignItems: core.AlignCenter, Padding: core.Symmetric(20, 24)},
			Children:     []core.Node{contentColumn},
		}
	})
}
