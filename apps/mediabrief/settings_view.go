package main

import (
	"fmt"
	"slices"
	"strings"

	"github.com/EvilIrving/mediabrief/internal/contracts"
	"github.com/EvilIrving/mediabrief/internal/search"
	agio "github.com/nsgo-dev/nsgo-agio"
	"github.com/nsgo-dev/nsgo-agio/agent"
	"github.com/nsgo-dev/nsgo-agio/chatview"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
)

func (a *AppState) settingsDialog(cx *core.Scope) core.Node {
	colors := themeOf(cx)

	return ui.SettingsDialog{
		TestID: "settings-dialog",
		Inset:  ui.HeaderHeight,
		Open: func() bool {
			a.track()
			return a.showingSettings
		},
		OnOpenChange: func(open bool, _ base.Reason) {
			if !open {
				a.closeSettings()
			}
		},
		Label: a.tr("设置", "Settings"),
		Content: func(narrow func() bool) core.Node {
			return region(cx, func() string {
				a.track()
				return a.settings.UILanguage
			}, func(cx *core.Scope) core.Node {
				return ui.Settings{
					TestID:            "settings-view",
					Title:             a.tr("设置", "Settings"),
					Categories:        a.settingsCategories(cx, colors),
					Category:          a.settingsCategory,
					Query:             a.settingsQuery,
					Narrow:            narrow,
					SearchLabel:       a.tr("搜索设置", "Search settings"),
					SearchPlaceholder: a.tr("搜索设置...", "Search settings..."),
					ResultsTitle:      a.tr("搜索结果", "Search Results"),
					EmptyText:         a.tr("没有匹配的设置", "No matching settings"),
					OnClose:           a.closeSettings,
					CloseLabel:        a.tr("完成", "Done"),
					HeaderActions: func(cx *core.Scope) core.Node {
						return a.settingsSaveStatusBadge(cx, colors)
					},
				}
			})
		},
	}
}

func (a *AppState) settingsSaveStatusBadge(cx *core.Scope, colors ThemeTokens) core.Node {
	return region(cx, func() string {
		a.track()
		return fmt.Sprintf("%v|%s|%s", a.settingsSaved, a.settingsSaveErr, a.settings.UILanguage)
	}, func(cx *core.Scope) core.Node {
		if a.settingsSaveErr != "" {
			errMsg := a.settingsSaveErr
			return core.View{
				TestID: "settings-save-status",
				Style: core.Style{
					Direction:    core.Row,
					AlignItems:   core.AlignCenter,
					Gap:          5,
					Padding:      core.Symmetric(3, 9),
					CornerRadius: radiusPill,
					FlexShrink:   core.Shrink(1),
				},
				StyleFunc: func() core.Style {
					return core.Style{Background: colors.ErrorTint()}
				},
				Children: []core.Node{
					bodyText(errMsg, 11, ui.Medium, colors.Error),
				},
			}
		}
		if !a.settingsSaved {
			return nil
		}
		return core.View{
			TestID: "settings-save-status",
			Style: core.Style{
				Direction:    core.Row,
				AlignItems:   core.AlignCenter,
				Gap:          4,
				Padding:      core.Symmetric(3, 9),
				CornerRadius: radiusPill,
				FlexShrink:   core.NoShrink,
			},
			StyleFunc: func() core.Style {
				return core.Style{Background: colors.SuccessTint()}
			},
			Children: []core.Node{
				ui.Icon(lucide.Check, 11, colors.Success),
				bodyText(a.tr("已自动保存", "Saved"), 11, ui.Medium, colors.Success),
			},
		}
	})
}

func (a *AppState) settingsCategories(cx *core.Scope, colors ThemeTokens) []ui.SettingsCategory {
	return []ui.SettingsCategory{
		a.settingsModelCategory(cx, colors),
		a.settingsASRCategory(cx, colors),
		a.settingsSearchCategory(cx, colors),
		a.settingsToolsCategory(cx, colors),
		a.settingsGeneralCategory(cx, colors),
	}
}

func (a *AppState) settingsTextInput(testID, label, placeholder string, sig *core.Signal[string], masked, mono bool, width core.Points) core.Node {
	style := core.Style{
		Width:    core.Pt(width),
		MaxWidth: core.Pct(100),
		FontSize: 12.5,
	}
	if width == 0 {
		style = core.Style{
			FlexGrow:   1,
			FlexShrink: core.Shrink(1),
			MinWidth:   core.Pt(0),
			FontSize:   12.5,
		}
	}
	if mono {
		style.FontFamily = ui.Mono
	}
	commit := func() { a.commitSettingsTextFields(true) }
	return ui.Input{
		TestID:      testID,
		Label:       label,
		Value:       sig.Get,
		OnChange:    sig.Set,
		OnBlur:      commit,
		OnSubmit:    func(string) { commit() },
		Placeholder: placeholder,
		Masked:      masked,
		Style:       style,
	}
}

func (a *AppState) settingsModelCategory(cx *core.Scope, colors ThemeTokens) ui.SettingsCategory {
	localCLIsContent := region(cx, func() string {
		a.track()
		if a.agioModel == nil {
			return "no-agio|" + a.settings.UILanguage
		}
		st := a.agioModel.State()
		var sb strings.Builder
		fmt.Fprintf(&sb, "%v|%s|%v|", st.Discovering, a.settings.UILanguage, a.settings.AgioDisabledAgents)
		for _, t := range st.Tools {
			if t.Tool == agent.Builtin {
				continue
			}
			fmt.Fprintf(&sb, "%s:%v:%s:%s:%d;", t.Tool, t.Disabled, t.Version, t.Err, len(t.Catalog.Models))
		}
		return sb.String()
	}, func(cx *core.Scope) core.Node {
		if a.agioModel == nil {
			return nil
		}
		st := a.agioModel.State()
		var installedIdx, otherIdx []int
		for idx, t := range st.Tools {
			if t.Tool == agent.Builtin {
				continue
			}
			if t.Path != "" || len(t.Catalog.Models) > 0 {
				installedIdx = append(installedIdx, idx)
			} else {
				otherIdx = append(otherIdx, idx)
			}
		}
		orderedIdx := append(installedIdx, otherIdx...)

		var rows []core.Node
		for _, idx := range orderedIdx {
			t := st.Tools[idx]
			toolID := t.Tool
			enabled := !slices.Contains(a.settings.AgioDisabledAgents, string(toolID)) && !t.Disabled
			ready := t.Ready()
			installed := t.Path != "" || len(t.Catalog.Models) > 0
			lowerErr := strings.ToLower(t.Err)
			missingBin := !installed && (t.Err == "" || strings.Contains(lowerErr, "not found"))

			statusText := a.tr("未安装", "Not installed")
			statusColor := colors.TextDim
			if st.Discovering && !installed && t.Err == "" {
				statusText = a.tr("扫描中…", "Scanning…")
			} else if missingBin {
				statusText = a.tr("未安装", "Not installed")
			} else if !enabled {
				statusText = a.tr("已停用", "Disabled")
			} else if ready {
				statusText = a.tr("已就绪", "Ready")
				statusColor = colors.Success
			} else if t.Err != "" {
				statusText = t.Err
				statusColor = colors.Error
			}

			title := toolID.Name()
			if t.Version != "" {
				title += "  " + t.Version
			}

			var subRow core.Node
			if ready {
				subChildren := []core.Node{
					bodyText(statusText, 11.5, ui.Regular, statusColor),
					bodyText("·", 11.5, ui.Regular, colors.TextDim),
					a.agioCLIModelsPopover(cx, colors, toolID),
				}
				if t.Path != "" {
					subChildren = append(subChildren,
						bodyText("·", 11.5, ui.Regular, colors.TextDim),
						core.Text{
							Content:  t.Path,
							MaxLines: 1,
							Style:    core.Style{FontSize: 11.5, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
							StyleFunc: func() core.Style {
								return core.Style{Color: colors.TextMuted()}
							},
						},
					)
				}
				subRow = core.View{
					Style:    core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 5, MinWidth: core.Pt(0)},
					Children: subChildren,
				}
			} else {
				subRow = core.Text{
					Content:  statusText,
					MaxLines: 1,
					Style:    core.Style{FontSize: 11.5},
					StyleFunc: func() core.Style {
						return core.Style{Color: statusColor()}
					},
				}
			}

			rowIdx := len(rows)
			rows = append(rows, core.View{
				TestID: "agio-cli-row-" + string(toolID),
				Style: core.Style{
					Direction:      core.Row,
					AlignItems:     core.AlignCenter,
					JustifyContent: core.JustifySpaceBetween,
					Gap:            12,
					Padding:        core.Symmetric(7, 2),
					Borders: func() core.Edges {
						if rowIdx > 0 {
							return core.Edges{Top: 1}
						}
						return core.Edges{}
					}(),
				},
				StyleFunc: func() core.Style {
					return core.Style{BorderColor: colors.Border()}
				},
				Children: []core.Node{
					core.View{
						Style: core.Style{
							Direction:  core.Row,
							AlignItems: core.AlignCenter,
							Gap:        10,
							FlexGrow:   1,
							FlexShrink: core.Shrink(1),
							MinWidth:   core.Pt(0),
						},
						Children: []core.Node{
							ui.Icon(chatview.ToolIcon(cx, toolID), 16, func() core.Color {
								if missingBin {
									return colors.TextDim()
								}
								return colors.Text()
							}),
							core.View{
								Style: core.Style{Gap: 2, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
								Children: []core.Node{
									bodyText(title, 13, ui.Medium, func() core.Color {
										if missingBin {
											return colors.TextMuted()
										}
										return colors.Text()
									}),
									subRow,
								},
							},
						},
					},
					ui.Switch{
						TestID:   "agio-cli-switch-" + string(toolID),
						Label:    title,
						Disabled: func() bool { return missingBin },
						Checked:  func() bool { return !missingBin && enabled },
						OnChange: func(on bool) {
							if missingBin {
								return
							}
							a.toggleAgioTool(toolID, on)
						},
					},
				},
			})
		}

		headerRow := core.View{
			Style: core.Style{
				Direction:      core.Row,
				AlignItems:     core.AlignCenter,
				JustifyContent: core.JustifySpaceBetween,
				Gap:            10,
				Padding:        core.Edges{Bottom: 6},
			},
			Children: []core.Node{
				bodyText(
					a.tr("自动检测本机已登录的 Coding Agent CLI，无需重复粘贴 API Key", "Reuse signed-in local Coding Agent CLIs with zero API key configuration"),
					12,
					ui.Regular,
					colors.TextMuted,
				),
				ui.Button{
					TestID:  "settings-refresh-agents-btn",
					Text:    a.tr("重新扫描", "Rescan"),
					Icon:    lucide.RefreshCw,
					Size:    ui.SizeSmall,
					Variant: ui.ButtonSecondary,
					Busy:    func() bool { return st.Discovering },
					OnPress: func() {
						a.agioModel.Do(func(b agio.Backend) error { b.Discover(); return nil }, nil)
					},
				},
			},
		}

		return core.View{
			TestID:   "settings-agio-cli-list",
			Style:    core.Style{Width: core.Pct(100), Gap: 4},
			Children: append([]core.Node{headerRow}, rows...),
		}
	})

	providerSelectors := region(cx, func() string {
		a.track()
		return fmt.Sprintf("%s|%s", a.activeProviderPreset(), a.settings.UILanguage)
	}, func(cx *core.Scope) core.Node {
		activePreset := a.activeProviderPreset()
		var chips []core.Node
		for _, p := range contracts.BuiltinProviderPresets() {
			pID := p.ID
			label := a.tr(p.NameZH, p.NameEN)
			chips = append(chips, a.settingsChoiceChip(colors, "provider-preset-"+pID, label, activePreset == pID, func() {
				a.applyProviderPreset(pID)
			}))
		}
		return core.View{
			Style:    core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 8, Width: core.Pct(100)},
			Children: chips,
		}
	})

	protocolRow := core.Show{
		When: func() bool {
			a.track()
			return a.activeProviderPreset() == "custom"
		},
		Then: func(cx *core.Scope) core.Node {
			protocolTabs := ui.Tabs[string]{
				TestID:  "llm-protocol-tabs",
				Variant: ui.TabsSegmented,
				Size:    ui.SizeSmall,
				Label:   a.tr("接口协议", "Wire Protocol"),
				Value: func() string {
					a.track()
					return firstNonEmptyStr(a.draftSettings.LLMProtocol, "gateway")
				},
				OnChange: a.setLLMProtocol,
				Options: []ui.Option[string]{
					{Value: "gateway", Label: a.tr("自动分流", "Auto Gateway"), TestID: "protocol-gateway"},
					{Value: "openai-chat", Label: "OpenAI Chat", TestID: "protocol-openai-chat"},
					{Value: "openai-responses", Label: "Responses", TestID: "protocol-openai-responses"},
					{Value: "anthropic", Label: "Anthropic", TestID: "protocol-anthropic"},
				},
			}
			return core.View{
				TestID: "settings-llm-protocol-row",
				Style: core.Style{
					Direction:      core.Row,
					AlignItems:     core.AlignCenter,
					JustifyContent: core.JustifySpaceBetween,
					Wrap:           core.Wrap,
					Gap:            12,
					Width:          core.Pct(100),
					Padding:        core.Edges{Top: 12},
					Margin:         core.Edges{Top: 12},
					Borders:        core.Edges{Top: 1},
				},
				StyleFunc: func() core.Style {
					return core.Style{BorderColor: colors.Border()}
				},
				Children: []core.Node{
					bodyText(a.tr("接口协议", "Wire Protocol"), 13, ui.Regular, colors.Text),
					protocolTabs,
				},
			}
		},
	}

	providerContent := core.View{
		Style:    core.Style{Width: core.Pct(100)},
		Children: []core.Node{providerSelectors, protocolRow},
	}

	modelChipsRow := region(cx, func() string {
		a.track()
		cacheKey := a.draftModelsCacheKey()
		return fmt.Sprintf("%s|%s|%d|%s", cacheKey, a.currentDraftModel(), len(a.discoveredModels[cacheKey]), a.settings.UILanguage)
	}, func(cx *core.Scope) core.Node {
		models, fromOnline := a.availableDraftModels()
		if len(models) == 0 {
			return nil
		}
		curModel := a.currentDraftModel()
		sectionLabel := a.tr("近一年最新模型", "Latest Models (Past Year)")
		if fromOnline {
			sectionLabel = a.tr("近一年最新模型（在线获取）", "Latest Models (Online)")
		}
		var chips []core.Node
		for _, m := range models {
			modelID := m
			chips = append(chips, a.settingsModelChip(colors, "llm-model-"+modelID, modelID, strings.EqualFold(curModel, modelID), func() {
				a.selectDraftLLMModel(modelID)
			}))
		}
		return core.View{
			TestID: "settings-llm-models-section",
			Style:  core.Style{Gap: 6, Width: core.Pct(100), Padding: core.Edges{Top: 10}},
			Children: []core.Node{
				bodyText(sectionLabel, 12, ui.Medium, colors.TextMuted),
				core.View{
					Style:    core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 8},
					Children: chips,
				},
			},
		}
	})

	effortRow := region(cx, func() string {
		a.track()
		return a.draftSettings.LLMReasoningEffort + "|" + a.settings.UILanguage
	}, func(cx *core.Scope) core.Node {
		curEffort := strings.TrimSpace(a.draftSettings.LLMReasoningEffort)
		levels := []struct{ id, label string }{
			{"", a.tr("默认", "Default")},
			{"low", "low"},
			{"medium", "medium"},
			{"high", "high"},
		}
		var chips []core.Node
		for _, lv := range levels {
			id := lv.id
			tid := "llm-effort-" + firstNonEmptyStr(id, "auto")
			chips = append(chips, a.settingsChoiceChip(colors, tid, lv.label, strings.EqualFold(curEffort, id), func() {
				a.setLLMReasoningEffort(id)
			}))
		}
		return core.View{
			TestID: "settings-llm-effort-row",
			Style:  core.Style{Padding: core.Edges{Top: 10}, Gap: 6, Width: core.Pct(100)},
			Children: []core.Node{
				bodyText(a.tr("默认推理强度", "Default Reasoning Effort"), 12, ui.Medium, colors.TextMuted),
				core.View{
					Style:    core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 8},
					Children: chips,
				},
			},
		}
	})

	modelFieldContent := core.View{
		Style: core.Style{Width: core.Pct(100)},
		Children: []core.Node{
			core.View{
				Style: core.Style{
					Direction:      core.Row,
					AlignItems:     core.AlignCenter,
					JustifyContent: core.JustifySpaceBetween,
					Wrap:           core.Wrap,
					Gap:            12,
					Width:          core.Pct(100),
				},
				Children: []core.Node{
					bodyText(a.tr("模型名称", "Model"), 13, ui.Regular, colors.Text),
					a.settingsTextInput("settings-model", a.tr("模型名称", "Model"), "deepseek-flash", a.draftModel, false, true, 276),
				},
			},
			modelChipsRow,
			effortRow,
		},
	}

	statusPill := func(testID, text string, ok bool) core.Node {
		return core.View{
			TestID: testID,
			Style: core.Style{
				Padding:      core.Symmetric(4, 10),
				CornerRadius: radiusPill,
				FlexShrink:   core.Shrink(1),
			},
			StyleFunc: func() core.Style {
				if ok {
					return core.Style{Background: colors.SuccessTint()}
				}
				return core.Style{Background: colors.ErrorTint()}
			},
			Children: []core.Node{
				bodyText(text, 11.5, ui.Medium, func() core.Color {
					if ok {
						return colors.Success()
					}
					return colors.Error()
				}),
			},
		}
	}

	testConnectionContent := region(cx, func() string {
		a.track()
		return fmt.Sprintf("%v|%v|%s|%v|%v|%s|%s",
			a.fetchingModels, a.modelsFetchOK, a.modelsFetchStatus,
			a.testingLLM, a.llmTestOK, a.llmTestStatus,
			a.settings.UILanguage,
		)
	}, func(cx *core.Scope) core.Node {
		var statusNodes []core.Node
		if a.modelsFetchStatus != "" {
			statusNodes = append(statusNodes, statusPill("settings-fetch-models-status", a.modelsFetchStatus, a.modelsFetchOK))
		}
		if a.llmTestStatus != "" {
			statusNodes = append(statusNodes, statusPill("settings-test-llm-status", a.llmTestStatus, a.llmTestOK))
		}

		btnRow := core.View{
			Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Wrap: core.Wrap, Gap: 8},
			Children: []core.Node{
				ui.Button{
					TestID:    "settings-fetch-models-btn",
					Text:      a.tr("获取模型列表", "Fetch Models"),
					BusyLabel: a.tr("查询中…", "Fetching…"),
					Icon:      lucide.RefreshCw,
					Variant:   ui.ButtonSecondary,
					Busy: func() bool {
						a.track()
						return a.fetchingModels
					},
					OnPress: a.fetchLatestLLMModels,
				},
				ui.Button{
					TestID:    "settings-test-llm-btn",
					Text:      a.tr("测试连接", "Test Connection"),
					BusyLabel: a.tr("测试中…", "Testing…"),
					Icon:      lucide.Plug,
					Variant:   ui.ButtonSecondary,
					Busy: func() bool {
						a.track()
						return a.testingLLM
					},
					OnPress: a.testLLMConnection,
				},
			},
		}

		children := []core.Node{
			core.View{
				Style: core.Style{
					Direction:      core.Row,
					AlignItems:     core.AlignCenter,
					JustifyContent: core.JustifySpaceBetween,
					Wrap:           core.Wrap,
					Gap:            10,
					Width:          core.Pct(100),
				},
				Children: []core.Node{
					bodyText(a.tr("连接检测", "Connection"), 13, ui.Regular, colors.Text),
					btnRow,
				},
			},
		}
		if len(statusNodes) > 0 {
			children = append(children, core.View{
				Style:    core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Wrap: core.Wrap, Gap: 8},
				Children: statusNodes,
			})
		}
		return core.View{
			Style:    core.Style{Gap: 8, Width: core.Pct(100)},
			Children: children,
		}
	})

	return ui.SettingsCategory{
		ID:    "model",
		Title: a.tr("Agent 与模型", "Agents & Models"),
		Icon:  lucide.Bot,
		Groups: []ui.SettingsGroup{
			{
				ID:    "agio-clis",
				Title: a.tr("本机 Coding Agent CLI", "Local Coding Agent CLIs"),
				Items: []ui.SettingsItem{
					{
						ID:       "local-clis",
						Title:    a.tr("已安装 Agent", "Installed Agents"),
						Keywords: []string{"agio", "agent", "cli", "claude", "codex", "pi", "opencode", "grok", "antigravity", "codebuddy", "kiro", "本机"},
						Content:  localCLIsContent,
					},
				},
			},
			{
				ID:    "builtin-service",
				Title: a.tr("内置 API 模型（免安装外部 CLI）", "Built-in API Models (No CLI Required)"),
				Items: []ui.SettingsItem{
					{
						ID:       "preset",
						Title:    a.tr("服务预设", "Provider"),
						Keywords: []string{"provider", "preset", "deepseek", "openai", "anthropic", "claude", "gemini", "custom", "gateway", "内置", "服务"},
						Content:  providerContent,
					},
					{
						ID:       "base-url",
						Title:    "Base URL",
						Keywords: []string{"base", "url", "endpoint", "host", "api", "接口", "地址"},
						Control:  a.settingsTextInput("settings-base-url", "Base URL", "https://api.deepseek.com", a.draftBaseURL, false, true, 276),
					},
					{
						ID:       "api-key",
						Title:    "API Key",
						Keywords: []string{"api", "key", "token", "secret", "密钥", "认证"},
						Control:  a.settingsTextInput("settings-api-key", "API Key", "sk-...", a.draftAPIKey, true, true, 276),
					},
					{
						ID:       "model-name",
						Title:    a.tr("模型名称", "Model"),
						Keywords: []string{"model", "llm", "gpt", "claude", "deepseek", "gemini", "effort", "reasoning", "模型", "推理"},
						Content:  modelFieldContent,
					},
					{
						ID:       "test-connection",
						Title:    a.tr("测试连接", "Test Connection"),
						Keywords: []string{"test", "connection", "verify", "ping", "fetch", "models", "测试", "连接", "获取"},
						Content:  testConnectionContent,
					},
				},
			},
		},
	}
}

func (a *AppState) agioCLIModelsPopover(cx *core.Scope, colors ThemeTokens, toolID agent.Tool) core.Node {
	open := core.NewSignal(cx, false)
	lookupTool := func() agio.Tool {
		if a.agioModel == nil {
			return agio.Tool{Tool: toolID}
		}
		for _, t := range a.agioModel.State().Tools {
			if t.Tool == toolID {
				return t
			}
		}
		return agio.Tool{Tool: toolID}
	}

	enabledCount := func(t agio.Tool) int {
		on := 0
		for _, mo := range t.Catalog.Models {
			if !slices.Contains(t.DisabledModels, mo.ID) {
				on++
			}
		}
		return on
	}

	triggerText := func() string {
		t := lookupTool()
		total := len(t.Catalog.Models)
		on := enabledCount(t)
		if on == total {
			return fmt.Sprintf(a.tr("%d 个模型", "%d models"), total)
		}
		return fmt.Sprintf(a.tr("%d/%d 个模型", "%d/%d models"), on, total)
	}

	setAll := func(on bool) {
		t := core.Untracked(cx, lookupTool)
		keys := make([]string, 0, len(t.Catalog.Models))
		for _, mo := range t.Catalog.Models {
			keys = append(keys, mo.Key())
		}
		a.toggleAgioModels(keys, on)
	}

	return base.Popover{
		TestID:       "agio-cli-models-" + string(toolID),
		Label:        toolID.Name(),
		Open:         open.Get,
		OnOpenChange: func(v bool, _ base.Reason) { open.Set(v) },
		Placement:    core.PlaceBottom,
		Align:        core.AlignStart,
		Offset:       4,
		Margin:       8,
		Trigger: core.Text{
			ContentFunc: triggerText,
			MaxLines:    1,
			Style:       core.Style{FontSize: 11.5, FontWeight: ui.Medium, FlexShrink: core.NoShrink},
			StyleFunc: func() core.Style {
				return core.Style{Color: colors.Accent()}
			},
		},
		PopupStyle: core.Style{Width: core.Pt(380), MaxWidth: core.Pct(100), Gap: 0},
		PopupStyleFunc: func() core.Style {
			return ui.FinOf(cx).Menu().Over(core.Style{
				CornerRadius: 10,
				BorderWidth:  1,
				BorderColor:  colors.Border(),
				Color:        colors.Text(),
			})
		},
		Children: []core.Node{
			core.View{
				Style: core.Style{
					Direction:      core.Row,
					AlignItems:     core.AlignCenter,
					JustifyContent: core.JustifySpaceBetween,
					Padding:        core.Symmetric(8, 10),
					Gap:            8,
					Borders:        core.Edges{Bottom: 1},
				},
				StyleFunc: func() core.Style {
					return core.Style{BorderColor: colors.Border()}
				},
				Children: []core.Node{
					bodyText(a.tr("近一年每家最新 ≤3 个模型", "Past year · ≤3 newest per vendor"), 11.5, ui.Medium, colors.TextMuted),
					core.View{
						Style: core.Style{Direction: core.Row, Gap: 6},
						Children: []core.Node{
							ui.Button{
								TestID:   "agio-cli-select-all-" + string(toolID),
								Text:     a.tr("全选", "All"),
								Size:     ui.SizeSmall,
								Variant:  ui.ButtonSecondary,
								Disabled: func() bool { t := lookupTool(); return enabledCount(t) == len(t.Catalog.Models) },
								OnPress:  func() { setAll(true) },
							},
							ui.Button{
								TestID:   "agio-cli-select-none-" + string(toolID),
								Text:     a.tr("清空", "None"),
								Size:     ui.SizeSmall,
								Variant:  ui.ButtonSecondary,
								Disabled: func() bool { return enabledCount(lookupTool()) == 0 },
								OnPress:  func() { setAll(false) },
							},
						},
					},
				},
			},
			core.Scroll{
				Style: core.Style{MaxHeight: core.Pt(320)},
				Children: []core.Node{
					core.Dynamic(func(cx *core.Scope) core.Node {
						t := lookupTool()
						var rows []core.Node
						group := ""
						for i, mo := range t.Catalog.Models {
							if heading := strings.TrimSpace(mo.Provider); heading != "" && (i == 0 || heading != group) {
								rows = append(rows, core.View{
									Style: core.Style{Padding: core.Edges{Top: 8, Right: 8, Bottom: 2, Left: 8}},
									Children: []core.Node{
										bodyText(heading, 11, ui.Medium, colors.TextMuted),
									},
								})
								group = heading
							}
							modelItem := mo
							modelKey := modelItem.Key()
							ctxBadge := formatContextWindow(modelItem.ContextWindow)
							rowChildren := []core.Node{
								ui.Checkbox{
									TestID: "agio-model-check-" + modelKey,
									Text:   modelItem.Name,
									Style:  core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
									Checked: func() bool {
										return !slices.Contains(lookupTool().DisabledModels, modelItem.ID)
									},
									OnChange: func(on bool) {
										a.toggleAgioModels([]string{modelKey}, on)
									},
								},
							}
							if ctxBadge != "" {
								rowChildren = append(rowChildren, monoText(ctxBadge, 11, ui.Regular, colors.TextDim))
							}
							rows = append(rows, core.View{
								Style: core.Style{
									Direction:      core.Row,
									AlignItems:     core.AlignCenter,
									JustifyContent: core.JustifySpaceBetween,
									Padding:        core.Symmetric(4, 8),
									Gap:            8,
								},
								Children: rowChildren,
							})
						}
						return core.View{
							Style:    core.Style{Padding: core.Symmetric(4, 4), Gap: 1},
							Children: rows,
						}
					}),
				},
			},
		},
	}
}

func (a *AppState) settingsASRCategory(cx *core.Scope, colors ThemeTokens) ui.SettingsCategory {
	engineList := region(cx, func() string {
		a.track()
		var b strings.Builder
		fmt.Fprintf(&b, "%s|%s|%d|", a.effectiveASREngineID(), a.settings.UILanguage, len(a.asrEngines))
		for _, e := range a.asrEngines {
			fmt.Fprintf(&b, "%s:%v:%v:%v;", e.ID, e.Installed, e.Available, e.Recommended)
		}
		return b.String()
	}, func(cx *core.Scope) core.Node {
		activeID := a.effectiveASREngineID()
		var rows []core.Node
		for i, eng := range a.asrEngines {
			rows = append(rows, a.asrEngineRadioRow(colors, eng, eng.ID == activeID, i > 0))
		}
		if len(rows) == 0 {
			rows = append(rows, core.View{
				Style: core.Style{Padding: core.Symmetric(12, 14)},
				Children: []core.Node{
					bodyText(a.tr("正在检测本机语音引擎…", "Detecting speech engines…"), 12, ui.Regular, colors.TextMuted),
				},
			})
		}
		return core.View{
			TestID: "settings-asr-engine-list",
			Style: core.Style{
				Width:        core.Pct(100),
				CornerRadius: 10,
				BorderWidth:  1,
				Overflow:     core.Hidden,
			},
			StyleFunc: func() core.Style {
				return core.Style{
					Background:  colors.Surface2(),
					BorderColor: colors.Border(),
				}
			},
			Children: rows,
		}
	})

	modelChips := region(cx, func() string {
		a.track()
		eng, ok := a.activeASREngineInfo()
		engID := ""
		modelsKey := ""
		if ok {
			engID = eng.ID
			modelsKey = strings.Join(eng.Models, ",") + "|" + eng.DefaultModel
		}
		return fmt.Sprintf("%s|%s|%s|%s|%s",
			engID,
			a.draftSettings.ASRModel,
			a.draftSettings.CloudASRModel,
			modelsKey,
			a.settings.UILanguage,
		)
	}, func(cx *core.Scope) core.Node {
		eng, ok := a.activeASREngineInfo()
		if !ok {
			return nil
		}
		models := eng.Models
		if len(models) == 0 && eng.DefaultModel != "" {
			models = []string{eng.DefaultModel}
		}
		if len(models) == 0 {
			return nil
		}
		activeModel := a.draftSettings.ASRModel
		if eng.ID == "cloud-openai" && a.draftSettings.CloudASRModel != "" {
			activeModel = a.draftSettings.CloudASRModel
		}
		var chips []core.Node
		for _, m := range models {
			modelID := m
			chips = append(chips, a.settingsModelChip(colors, "asr-model-"+modelID, modelID, activeModel == modelID, func() {
				a.setASRModel(modelID)
			}))
		}
		return core.View{
			Style: core.Style{Gap: 8, Width: core.Pct(100)},
			Children: []core.Node{
				bodyText(a.tr("语音模型规格", "Model Variant"), 12.5, ui.Medium, colors.TextMuted),
				core.View{
					Style:    core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 8},
					Children: chips,
				},
			},
		}
	})

	mirrorAndDownload := core.Show{
		When: func() bool {
			a.track()
			return engineSupportsModelDownload(a.effectiveASREngineID())
		},
		Then: func(cx *core.Scope) core.Node {
			mirrorTabs := ui.Tabs[string]{
				TestID:  "asr-mirror-tabs",
				Variant: ui.TabsSegmented,
				Size:    ui.SizeSmall,
				Label:   a.tr("下载镜像", "Download Mirror"),
				Value: func() string {
					a.track()
					if a.draftSettings.ModelMirror == "" {
						return "modelscope"
					}
					return a.draftSettings.ModelMirror
				},
				OnChange: func(v string) {
					a.setModelMirror(v)
				},
				Options: []ui.Option[string]{
					{Value: "modelscope", Label: a.tr("ModelScope 优先", "ModelScope"), TestID: "mirror-modelscope"},
					{Value: "huggingface", Label: "HuggingFace", TestID: "mirror-huggingface"},
				},
			}

			downloadStatus := region(cx, func() string {
				a.track()
				return fmt.Sprintf("%v|%v|%s|%s", a.downloadingModel, a.modelDownloadOK, a.modelDownloadStatus, a.settings.UILanguage)
			}, func(cx *core.Scope) core.Node {
				var nodes []core.Node
				if a.modelDownloadStatus != "" {
					stText := a.modelDownloadStatus
					stOK := a.modelDownloadOK
					stBusy := a.downloadingModel
					nodes = append(nodes, core.View{
						TestID: "settings-download-model-status",
						Style: core.Style{
							Padding:      core.Symmetric(4, 10),
							CornerRadius: radiusPill,
							FlexShrink:   core.Shrink(1),
						},
						StyleFunc: func() core.Style {
							if stBusy {
								return core.Style{Background: colors.Surface2()}
							}
							if stOK {
								return core.Style{Background: colors.SuccessTint()}
							}
							return core.Style{Background: colors.ErrorTint()}
						},
						Children: []core.Node{
							bodyText(stText, 11.5, ui.Medium, func() core.Color {
								if stBusy {
									return colors.TextMuted()
								}
								if stOK {
									return colors.Success()
								}
								return colors.Error()
							}),
						},
					})
				}
				nodes = append(nodes, ui.Button{
					TestID:    "settings-download-model-btn",
					Text:      a.tr("下载模型", "Download Model"),
					BusyLabel: a.tr("下载中…", "Downloading…"),
					Icon:      lucide.Download,
					Variant:   ui.ButtonSecondary,
					Busy: func() bool {
						a.track()
						return a.downloadingModel
					},
					OnPress: a.downloadSelectedASRModel,
				})
				return core.View{
					Style:    core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Wrap: core.Wrap, Gap: 8},
					Children: nodes,
				}
			})

			return core.View{
				TestID: "settings-asr-mirror-section",
				Style: core.Style{
					Gap:     14,
					Width:   core.Pct(100),
					Padding: core.Edges{Top: 14},
					Margin:  core.Edges{Top: 14},
					Borders: core.Edges{Top: 1},
				},
				StyleFunc: func() core.Style {
					return core.Style{BorderColor: colors.Border()}
				},
				Children: []core.Node{
					core.View{
						Style: core.Style{
							Direction:      core.Row,
							AlignItems:     core.AlignCenter,
							JustifyContent: core.JustifySpaceBetween,
							Wrap:           core.Wrap,
							Gap:            12,
							Width:          core.Pct(100),
						},
						Children: []core.Node{
							bodyText(a.tr("下载镜像", "Download Mirror"), 13, ui.Regular, colors.Text),
							mirrorTabs,
						},
					},
					core.View{
						Style: core.Style{
							Direction:      core.Row,
							AlignItems:     core.AlignCenter,
							JustifyContent: core.JustifySpaceBetween,
							Wrap:           core.Wrap,
							Gap:            12,
							Width:          core.Pct(100),
						},
						Children: []core.Node{
							bodyText(a.tr("离线模型文件", "Offline Model File"), 13, ui.Regular, colors.Text),
							downloadStatus,
						},
					},
				},
			}
		},
	}

	cloudCredentials := core.Show{
		When: func() bool {
			a.track()
			return a.effectiveASREngineID() == "cloud-openai"
		},
		Then: func(cx *core.Scope) core.Node {
			return core.View{
				TestID: "settings-cloud-asr-fields",
				Style: core.Style{
					Gap:     12,
					Width:   core.Pct(100),
					Padding: core.Edges{Top: 14},
					Margin:  core.Edges{Top: 14},
					Borders: core.Edges{Top: 1},
				},
				StyleFunc: func() core.Style {
					return core.Style{BorderColor: colors.Border()}
				},
				Children: []core.Node{
					core.View{
						Style: core.Style{
							Direction:      core.Row,
							AlignItems:     core.AlignCenter,
							JustifyContent: core.JustifySpaceBetween,
							Wrap:           core.Wrap,
							Gap:            12,
							Width:          core.Pct(100),
						},
						Children: []core.Node{
							bodyText(a.tr("云端语音端点", "Cloud ASR Endpoint"), 13, ui.Regular, colors.Text),
							a.settingsTextInput("settings-cloud-asr-url", "Cloud ASR Endpoint", "https://api.openai.com/v1", a.draftCloudASRURL, false, true, 276),
						},
					},
					core.View{
						Style: core.Style{
							Direction:      core.Row,
							AlignItems:     core.AlignCenter,
							JustifyContent: core.JustifySpaceBetween,
							Wrap:           core.Wrap,
							Gap:            12,
							Width:          core.Pct(100),
						},
						Children: []core.Node{
							bodyText("Cloud ASR API Key", 13, ui.Regular, colors.Text),
							a.settingsTextInput("settings-cloud-asr-key", "Cloud ASR API Key", "sk-...", a.draftCloudASRKey, true, true, 276),
						},
					},
				},
			}
		},
	}

	modelConfigContent := core.View{
		Style: core.Style{Width: core.Pct(100)},
		Children: []core.Node{
			modelChips,
			mirrorAndDownload,
			cloudCredentials,
		},
	}

	return ui.SettingsCategory{
		ID:    "asr",
		Title: a.tr("语音转录", "Transcription"),
		Icon:  lucide.Mic,
		Groups: []ui.SettingsGroup{
			{
				ID:    "engine",
				Title: a.tr("转录引擎", "Speech Engine"),
				Items: []ui.SettingsItem{
					{
						ID:       "engines",
						Title:    a.tr("转录引擎", "Speech Engine"),
						Keywords: []string{"asr", "speech", "whisper", "mlx", "coreml", "vulkan", "cuda", "directml", "cloud", "语音", "转录", "引擎"},
						Content:  engineList,
					},
				},
			},
			{
				ID:    "model",
				Title: a.tr("模型与配置", "Model & Setup"),
				Items: []ui.SettingsItem{
					{
						ID:       "model-config",
						Title:    a.tr("语音模型规格", "Model Variant"),
						Keywords: []string{"model", "mirror", "download", "modelscope", "huggingface", "cloud", "endpoint", "key", "whisper", "模型", "下载", "镜像", "云端"},
						Content:  modelConfigContent,
					},
				},
			},
		},
	}
}

func (a *AppState) searchProviderDescription(providerID string) string {
	switch providerID {
	case "bocha":
		return a.tr(
			"国内联网搜索接口，适合中文资讯与专有名词核验，需填写 API Key",
			"Chinese web search API for factual and entity verification. API key required.",
		)
	case "tavily":
		return a.tr(
			"面向 Agent 的联网检索与正文提取接口，需填写 API Key",
			"Web search and page extraction API for agents. API key required.",
		)
	case "exa":
		return a.tr(
			"语义与关键词联网检索及网页正文提取接口，需填写 API Key",
			"Web search and content extraction API. API key required.",
		)
	case "brave":
		return a.tr(
			"Brave 独立索引网页搜索接口，需填写 API Key",
			"Brave independent web index search API. API key required.",
		)
	case "serper":
		return a.tr(
			"Google 搜索结果接口，需填写 API Key",
			"Google SERP API via Serper. API key required.",
		)
	case "searxng":
		return a.tr(
			"自建开源元搜索实例，填写实例地址并启用 JSON 输出即可使用",
			"Self-hosted SearXNG instance with JSON format enabled.",
		)
	default:
		return a.tr(
			"默认服务，用于转录文本专有名词纠偏与翻译译名校对；免密钥可直接用，填写 API Key 可提升额度",
			"Default search for transcript correction and translation proofreading. Works without an API key; add a key for higher limits.",
		)
	}
}

func (a *AppState) settingsSearchCategory(cx *core.Scope, colors ThemeTokens) ui.SettingsCategory {
	providerContent := region(cx, func() string {
		a.track()
		return fmt.Sprintf("%s|%s", a.activeSearchProviderID(), a.settings.UILanguage)
	}, func(cx *core.Scope) core.Node {
		activeID := a.activeSearchProviderID()
		var chips []core.Node
		for _, p := range search.Providers() {
			pID := p.ID
			label := a.tr(p.NameZH, p.NameEN)
			chips = append(chips, a.settingsChoiceChip(colors, "search-provider-"+pID, label, activeID == pID, func() {
				a.applySearchProviderPreset(pID)
			}))
		}
		return core.View{
			Style: core.Style{Gap: 10, Width: core.Pct(100)},
			Children: []core.Node{
				core.View{
					Style:    core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 8},
					Children: chips,
				},
				bodyText(a.searchProviderDescription(activeID), 11.5, ui.Regular, colors.TextMuted),
			},
		}
	})

	baseURLControl := region(cx, func() string {
		a.track()
		return fmt.Sprintf("%s|%s", a.activeSearchProviderID(), a.settings.UILanguage)
	}, func(cx *core.Scope) core.Node {
		spec, ok := search.ProviderByID(a.activeSearchProviderID())
		placeholder := "https://api.anysearch.com"
		if ok && spec.BaseURL != "" {
			placeholder = spec.BaseURL
		}
		return a.settingsTextInput("settings-search-base-url", "Base URL", placeholder, a.draftSearchBaseURL, false, true, 276)
	})

	apiKeyControl := region(cx, func() string {
		a.track()
		return fmt.Sprintf("%s|%s", a.activeSearchProviderID(), a.settings.UILanguage)
	}, func(cx *core.Scope) core.Node {
		spec, _ := search.ProviderByID(a.activeSearchProviderID())
		placeholder := a.tr("可选（免密钥可用）", "Optional (works without key)")
		if spec.RequiresAPIKey {
			placeholder = a.tr("必填", "Required")
		}
		return a.settingsTextInput("settings-search-api-key", "API Key", placeholder, a.draftSearchAPIKey, true, true, 276)
	})

	statusPill := func(testID, text string, ok bool) core.Node {
		return core.View{
			TestID: testID,
			Style: core.Style{
				Padding:      core.Symmetric(4, 10),
				CornerRadius: radiusPill,
				FlexShrink:   core.Shrink(1),
			},
			StyleFunc: func() core.Style {
				if ok {
					return core.Style{Background: colors.SuccessTint()}
				}
				return core.Style{Background: colors.ErrorTint()}
			},
			Children: []core.Node{
				bodyText(text, 11.5, ui.Medium, func() core.Color {
					if ok {
						return colors.Success()
					}
					return colors.Error()
				}),
			},
		}
	}

	testSearchContent := region(cx, func() string {
		a.track()
		return fmt.Sprintf("%v|%v|%s|%s", a.testingSearch, a.searchTestOK, a.searchTestStatus, a.settings.UILanguage)
	}, func(cx *core.Scope) core.Node {
		children := []core.Node{
			core.View{
				Style: core.Style{
					Direction:      core.Row,
					AlignItems:     core.AlignCenter,
					JustifyContent: core.JustifySpaceBetween,
					Wrap:           core.Wrap,
					Gap:            10,
					Width:          core.Pct(100),
				},
				Children: []core.Node{
					bodyText(a.tr("连接检测", "Connection"), 13, ui.Regular, colors.Text),
					ui.Button{
						TestID:    "settings-test-search-btn",
						Text:      a.tr("测试搜索", "Test Search"),
						BusyLabel: a.tr("测试中…", "Testing…"),
						Icon:      lucide.Plug,
						Variant:   ui.ButtonSecondary,
						Busy: func() bool {
							a.track()
							return a.testingSearch
						},
						OnPress: a.testSearchConnection,
					},
				},
			},
		}
		if a.searchTestStatus != "" {
			children = append(children, core.View{
				Style:    core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Wrap: core.Wrap, Gap: 8},
				Children: []core.Node{statusPill("settings-test-search-status", a.searchTestStatus, a.searchTestOK)},
			})
		}
		return core.View{
			Style:    core.Style{Gap: 8, Width: core.Pct(100)},
			Children: children,
		}
	})

	return ui.SettingsCategory{
		ID:    "search",
		Title: a.tr("联网搜索", "Web Search"),
		Icon:  lucide.Search,
		Groups: []ui.SettingsGroup{
			{
				ID:    "search-provider",
				Title: a.tr("搜索服务", "Search Provider"),
				Items: []ui.SettingsItem{
					{
						ID:    "search-preset",
						Title: a.tr("搜索服务", "Search Provider"),
						Keywords: []string{
							"search", "web", "anysearch", "bocha", "博查", "tavily", "exa",
							"brave", "serper", "google", "searxng", "联网", "搜索", "纠偏", "校对", "译名",
						},
						Content: providerContent,
					},
				},
			},
			{
				ID:    "search-credentials",
				Title: a.tr("接口配置", "Credentials"),
				Items: []ui.SettingsItem{
					{
						ID:       "search-base-url",
						Title:    "Base URL",
						Keywords: []string{"search", "base", "url", "endpoint", "anysearch", "searxng", "搜索", "地址", "接口"},
						Control:  baseURLControl,
					},
					{
						ID:       "search-api-key",
						Title:    "API Key",
						Keywords: []string{"search", "api", "key", "token", "anysearch", "bocha", "tavily", "exa", "brave", "serper", "搜索", "密钥"},
						Control:  apiKeyControl,
					},
					{
						ID:       "search-test-connection",
						Title:    a.tr("测试连接", "Test Connection"),
						Keywords: []string{"search", "test", "connection", "ping", "verify", "测试", "搜索", "连接"},
						Content:  testSearchContent,
					},
				},
			},
		},
	}
}

func (a *AppState) settingsChoiceChip(colors ThemeTokens, testID, label string, active bool, onPress func()) core.Node {
	return base.Button{
		TestID:   testID,
		Label:    label,
		Selected: func() bool { return active },
		OnPress:  func(core.PressEvent) { onPress() },
		Style: core.Style{
			Height:         core.Pt(28),
			Padding:        core.Symmetric(0, 11),
			CornerRadius:   radiusControl,
			BorderWidth:    1,
			AlignItems:     core.AlignCenter,
			JustifyContent: core.JustifyCenter,
		},
		StyleFunc: func() core.Style {
			if active {
				return core.Style{Background: colors.AccentTint(), BorderColor: colors.Accent()}
			}
			return core.Style{
				Background:  colors.Surface2(),
				BorderColor: colors.Border(),
				Hover:       &core.Style{Background: colors.Surface3()},
			}
		},
		Children: []core.Node{
			bodyText(label, 12, ui.Medium, func() core.Color {
				if active {
					return colors.AccentText()
				}
				return colors.TextMuted()
			}),
		},
	}
}

func (a *AppState) settingsModelChip(colors ThemeTokens, testID, label string, active bool, onPress func()) core.Node {
	return base.Button{
		TestID:   testID,
		Label:    label,
		Selected: func() bool { return active },
		OnPress:  func(core.PressEvent) { onPress() },
		Style: core.Style{
			Height:         core.Pt(28),
			Padding:        core.Symmetric(0, 11),
			CornerRadius:   radiusControl,
			BorderWidth:    1,
			AlignItems:     core.AlignCenter,
			JustifyContent: core.JustifyCenter,
		},
		StyleFunc: func() core.Style {
			if active {
				return core.Style{Background: colors.AccentTint(), BorderColor: colors.Accent()}
			}
			return core.Style{
				Background:  colors.Surface2(),
				BorderColor: colors.Border(),
				Hover:       &core.Style{Background: colors.Surface3()},
			}
		},
		Children: []core.Node{
			monoText(label, 11.5, ui.Medium, func() core.Color {
				if active {
					return colors.AccentText()
				}
				return colors.TextMuted()
			}),
		},
	}
}

func (a *AppState) asrEngineDescription(eng contracts.ASREngineInfo) string {
	switch eng.ID {
	case "macos-mlx":
		return a.tr("Apple Silicon 原生加速，统一内存高效转录", "Apple Silicon native acceleration via MLX")
	case "macos-whisper-coreml":
		return a.tr("macOS 零 Python 原生加速（SenseVoice / Qwen3-ASR / X-ASR / Whisper）", "Zero-Python macOS native acceleration (SenseVoice / Qwen3-ASR / X-ASR / Whisper)")
	case "windows-whisper-vulkan":
		return a.tr("Windows GPU 加速（SenseVoice / Qwen3-ASR / X-ASR / Whisper）", "Windows Vulkan GPU acceleration (SenseVoice / Qwen3-ASR / X-ASR / Whisper)")
	case "windows-whisper-cuda":
		return a.tr("Windows NVIDIA CUDA 独显加速（SenseVoice / Qwen3-ASR / X-ASR / Whisper）", "Windows NVIDIA CUDA acceleration (SenseVoice / Qwen3-ASR / X-ASR / Whisper)")
	case "windows-onnx-directml":
		return a.tr("Windows DirectML 双语低延迟推理，兼容核显", "Windows DirectML fast bilingual inference")
	case "cloud-openai":
		if eng.Available {
			return a.tr("云端语音接口已配置，兼容 OpenAI 转录端点", "Cloud speech API configured (OpenAI-compatible)")
		}
		return a.tr("云端语音接口，填写 API Key 后可用", "Cloud speech API, API key required")
	default:
		return a.tr("语音转录引擎", "Speech-to-text engine")
	}
}

func (a *AppState) asrEngineRadioRow(colors ThemeTokens, eng contracts.ASREngineInfo, selected bool, topBorder bool) core.Node {
	engID := eng.ID

	var statusLabel string
	var statusBgFn func() core.Color
	var statusFgFn func() core.Color
	switch {
	case eng.Available && eng.Installed:
		statusLabel = a.tr("已就绪", "Ready")
		statusBgFn = colors.SuccessTint
		statusFgFn = colors.Success
	case eng.Available && !eng.Installed:
		statusLabel = a.tr("待安装", "Install needed")
		statusBgFn = colors.AccentTint
		statusFgFn = colors.AccentText
	case !eng.Available && eng.ID == "cloud-openai":
		statusLabel = a.tr("待配置", "Setup needed")
		statusBgFn = colors.Surface3
		statusFgFn = colors.TextMuted
	default:
		statusLabel = a.tr("未安装", "Not installed")
		statusBgFn = colors.Surface3
		statusFgFn = colors.TextMuted
	}

	titleRowChildren := []core.Node{
		bodyText(eng.Name, 13, ui.Medium, colors.Text),
	}
	if eng.Accelerator != "" {
		titleRowChildren = append(titleRowChildren, core.View{
			Style: core.Style{Padding: core.Symmetric(1.5, 6), CornerRadius: 5},
			StyleFunc: func() core.Style {
				return core.Style{Background: ui.Alpha(colors.Text(), 0.06)}
			},
			Children: []core.Node{
				bodyText(eng.Accelerator, 10, ui.Medium, colors.TextMuted),
			},
		})
	}
	if eng.Recommended {
		titleRowChildren = append(titleRowChildren, core.View{
			Style: core.Style{Padding: core.Symmetric(1.5, 6), CornerRadius: 5},
			StyleFunc: func() core.Style {
				return core.Style{Background: colors.AccentTint()}
			},
			Children: []core.Node{
				bodyText(a.tr("推荐", "Recommended"), 10, ui.Semibold, colors.AccentText),
			},
		})
	}

	radioIndicator := core.View{
		Style: core.Style{
			Width:          core.Pt(16),
			Height:         core.Pt(16),
			CornerRadius:   radiusPill,
			BorderWidth:    1.5,
			AlignItems:     core.AlignCenter,
			JustifyContent: core.JustifyCenter,
			FlexShrink:     core.NoShrink,
		},
		StyleFunc: func() core.Style {
			if selected {
				return core.Style{BorderColor: colors.Accent(), Background: colors.Accent()}
			}
			return core.Style{BorderColor: colors.BorderLight()}
		},
		Children: func() []core.Node {
			if !selected {
				return nil
			}
			return []core.Node{
				core.View{
					Style: core.Style{Width: core.Pt(6), Height: core.Pt(6), CornerRadius: radiusPill},
					StyleFunc: func() core.Style {
						return core.Style{Background: colors.OnAccent()}
					},
				},
			}
		}(),
	}

	rowStyle := core.Style{
		Direction:      core.Row,
		AlignItems:     core.AlignCenter,
		JustifyContent: core.JustifySpaceBetween,
		Padding:        core.Symmetric(11, 14),
		Gap:            12,
		Width:          core.Pct(100),
	}
	if topBorder {
		rowStyle.Borders = core.Edges{Top: 1}
	}

	return base.Button{
		TestID:   "asr-engine-" + engID,
		Label:    eng.Name,
		Selected: func() bool { return selected },
		OnPress:  func(core.PressEvent) { a.setASREngine(engID) },
		Style:    rowStyle,
		StyleFunc: func() core.Style {
			s := core.Style{
				BorderColor: colors.Border(),
				Hover:       &core.Style{Background: ui.Alpha(colors.Text(), 0.04)},
			}
			if selected {
				s.Background = ui.Alpha(colors.Accent(), 0.08)
			}
			return s
		},
		Children: []core.Node{
			core.View{
				Style: core.Style{
					Direction:  core.Row,
					AlignItems: core.AlignCenter,
					Gap:        11,
					FlexGrow:   1,
					FlexShrink: core.Shrink(1),
					MinWidth:   core.Pt(0),
				},
				Children: []core.Node{
					radioIndicator,
					core.View{
						Style: core.Style{Gap: 2, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
						Children: []core.Node{
							core.View{
								Style:    core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Wrap: core.Wrap, Gap: 6},
								Children: titleRowChildren,
							},
							bodyText(a.asrEngineDescription(eng), 11.5, ui.Regular, colors.TextMuted),
						},
					},
				},
			},
			core.View{
				TestID: "asr-engine-status-" + engID,
				Style:  core.Style{Padding: core.Symmetric(2.5, 8), CornerRadius: radiusPill, FlexShrink: core.NoShrink},
				StyleFunc: func() core.Style {
					return core.Style{Background: statusBgFn()}
				},
				Children: []core.Node{
					bodyText(statusLabel, 10.5, ui.Medium, statusFgFn),
				},
			},
		},
	}
}

func (a *AppState) settingsToolsCategory(cx *core.Scope, colors ThemeTokens) ui.SettingsCategory {
	toolchainList := region(cx, func() string {
		a.track()
		var b strings.Builder
		fmt.Fprintf(&b, "%v|%s|", a.updatingYTDLP, a.settings.UILanguage)
		for _, t := range a.toolsStatus {
			fmt.Fprintf(&b, "%s:%v:%s;", t.Name, t.Installed, t.Version)
		}
		return b.String()
	}, func(cx *core.Scope) core.Node {
		var rows []core.Node
		for i, tool := range a.toolsStatus {
			tInfo := tool
			var rightControls []core.Node
			if tInfo.CanUpdate {
				rightControls = append(rightControls, ui.Button{
					TestID:    "update-ytdlp-btn",
					Text:      a.tr("更新", "Update"),
					BusyLabel: a.tr("更新中…", "Updating…"),
					Icon:      lucide.RefreshCw,
					Variant:   ui.ButtonSecondary,
					Size:      ui.SizeSmall,
					Busy: func() bool {
						a.track()
						return a.updatingYTDLP
					},
					OnPress: a.updateYTDLP,
				})
			}
			installed := tInfo.Installed
			statusText := a.tr("已安装", "Installed")
			if !installed {
				statusText = a.tr("缺失", "Missing")
			}
			rightControls = append(rightControls, core.View{
				Style: core.Style{Padding: core.Symmetric(2.5, 8), CornerRadius: radiusPill},
				StyleFunc: func() core.Style {
					if installed {
						return core.Style{Background: colors.SuccessTint()}
					}
					return core.Style{Background: colors.ErrorTint()}
				},
				Children: []core.Node{
					bodyText(statusText, 10.5, ui.Medium, func() core.Color {
						if installed {
							return colors.Success()
						}
						return colors.Error()
					}),
				},
			})

			rowStyle := core.Style{
				Direction:      core.Row,
				AlignItems:     core.AlignCenter,
				JustifyContent: core.JustifySpaceBetween,
				Padding:        core.Symmetric(10, 14),
				Gap:            12,
				Width:          core.Pct(100),
			}
			if i > 0 {
				rowStyle.Borders = core.Edges{Top: 1}
			}

			var nameRow []core.Node
			nameRow = append(nameRow, monoText(tInfo.Name, 12.5, ui.Semibold, colors.Text))
			if tInfo.Version != "" {
				nameRow = append(nameRow, monoText(tInfo.Version, 11.5, ui.Regular, colors.TextMuted))
			}

			rows = append(rows, core.View{
				TestID: "tool-row-" + tInfo.Name,
				Style:  rowStyle,
				StyleFunc: func() core.Style {
					return core.Style{BorderColor: colors.Border()}
				},
				Children: []core.Node{
					core.View{
						Style: core.Style{Gap: 2, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
						Children: []core.Node{
							core.View{
								Style:    core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8},
								Children: nameRow,
							},
							bodyText(a.toolDescription(tInfo), 11.5, ui.Regular, colors.TextMuted),
						},
					},
					core.View{
						Style:    core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8, FlexShrink: core.NoShrink},
						Children: rightControls,
					},
				},
			})
		}

		return core.View{
			TestID: "settings-toolchain-list",
			Style: core.Style{
				Width:        core.Pct(100),
				CornerRadius: 10,
				BorderWidth:  1,
				Overflow:     core.Hidden,
			},
			StyleFunc: func() core.Style {
				return core.Style{
					Background:  colors.Surface2(),
					BorderColor: colors.Border(),
				}
			},
			Children: rows,
		}
	})

	cookieBrowserSelect := ui.Select[string]{
		TestID: "settings-cookie-browser",
		Label:  a.tr("Cookie 浏览器", "Cookie Browser"),
		Value: func() string {
			a.track()
			return a.draftSettings.CookieBrowser
		},
		OnChange: func(v string) {
			a.setCookieBrowser(v)
		},
		Options: []ui.Option[string]{
			{Value: "", Label: a.tr("不自动读取", "None"), TestID: "cookie-browser-none"},
			{Value: "chrome", Label: "Chrome", TestID: "cookie-browser-chrome"},
			{Value: "safari", Label: "Safari", TestID: "cookie-browser-safari"},
			{Value: "edge", Label: "Edge", TestID: "cookie-browser-edge"},
			{Value: "firefox", Label: "Firefox", TestID: "cookie-browser-firefox"},
			{Value: "brave", Label: "Brave", TestID: "cookie-browser-brave"},
		},
		Style: core.Style{Width: core.Pt(168), MaxWidth: core.Pct(100)},
	}

	cookieFileControl := core.View{
		Style: core.Style{
			Direction:  core.Row,
			AlignItems: core.AlignCenter,
			Gap:        8,
			Width:      core.Pct(100),
		},
		Children: []core.Node{
			a.settingsTextInput(
				"settings-cookie-file",
				a.tr("cookies.txt 路径", "cookies.txt Path"),
				a.backend.DefaultCookiePath(),
				a.draftCookieFile,
				false,
				true,
				0,
			),
			ui.Button{
				TestID:  "settings-cookie-browse-btn",
				Text:    a.tr("选择文件…", "Choose…"),
				Variant: ui.ButtonSecondary,
				OnPress: a.pickCookieFile,
			},
		},
	}

	proxyTabs := ui.Tabs[string]{
		TestID:  "proxy-mode-tabs",
		Variant: ui.TabsSegmented,
		Size:    ui.SizeSmall,
		Label:   a.tr("网络代理", "Network Proxy"),
		Value: func() string {
			a.track()
			if a.draftCustomProxy {
				return "custom"
			}
			return "system"
		},
		OnChange: func(v string) {
			a.setCustomProxyMode(v == "custom")
		},
		Options: []ui.Option[string]{
			{Value: "system", Label: a.tr("跟随系统", "System"), TestID: "proxy-mode-system"},
			{Value: "custom", Label: a.tr("自定义", "Custom"), TestID: "proxy-mode-custom"},
		},
	}

	proxyURLRow := core.Show{
		When: func() bool {
			a.track()
			return a.draftCustomProxy
		},
		Then: func(cx *core.Scope) core.Node {
			return core.View{
				Style: core.Style{
					Direction:      core.Row,
					AlignItems:     core.AlignCenter,
					JustifyContent: core.JustifySpaceBetween,
					Wrap:           core.Wrap,
					Gap:            12,
					Width:          core.Pct(100),
					Padding:        core.Edges{Top: 14},
					Margin:         core.Edges{Top: 14},
					Borders:        core.Edges{Top: 1},
				},
				StyleFunc: func() core.Style {
					return core.Style{BorderColor: colors.Border()}
				},
				Children: []core.Node{
					bodyText(a.tr("代理地址", "Proxy URL"), 13, ui.Regular, colors.Text),
					a.settingsTextInput("settings-proxy-url", a.tr("代理地址", "Proxy URL"), "http://127.0.0.1:7890", a.draftProxyURL, false, true, 276),
				},
			}
		},
	}

	proxyContent := core.View{
		Style: core.Style{Width: core.Pct(100)},
		Children: []core.Node{
			core.View{
				Style: core.Style{
					Direction:      core.Row,
					AlignItems:     core.AlignCenter,
					JustifyContent: core.JustifySpaceBetween,
					Wrap:           core.Wrap,
					Gap:            12,
					Width:          core.Pct(100),
				},
				Children: []core.Node{
					bodyText(a.tr("网络代理", "Network Proxy"), 13, ui.Regular, colors.Text),
					proxyTabs,
				},
			},
			proxyURLRow,
		},
	}

	return ui.SettingsCategory{
		ID:    "tools",
		Title: a.tr("媒体工具", "Media Tools"),
		Icon:  lucide.Wrench,
		Groups: []ui.SettingsGroup{
			{
				ID:    "toolchain",
				Title: a.tr("托管工具链", "Managed Toolchain"),
				Items: []ui.SettingsItem{
					{
						ID:       "binaries",
						Title:    a.tr("媒体工具链", "Toolchain"),
						Keywords: []string{"yt-dlp", "ffmpeg", "deno", "crispasr", "update", "binary", "tool", "工具", "更新", "语音"},
						Content:  toolchainList,
					},
				},
			},
			{
				ID:    "cookies",
				Title: a.tr("站点登录态", "Cookies"),
				Items: []ui.SettingsItem{
					{
						ID:          "cookie-browser",
						Title:       a.tr("Cookie 浏览器", "Cookie Browser"),
						Description: a.tr("受限站点自动读取所选浏览器的登录态", "Auto-read cookies from this browser for gated sites"),
						Keywords:    []string{"cookie", "browser", "chrome", "safari", "edge", "firefox", "brave", "登录", "浏览器"},
						Control:     cookieBrowserSelect,
					},
					{
						ID:       "cookie-file",
						Title:    a.tr("cookies.txt 路径", "cookies.txt Path"),
						Keywords: []string{"cookie", "cookies.txt", "file", "path", "文件", "路径"},
						Control:  cookieFileControl,
						Stacked:  true,
					},
				},
			},
			{
				ID:    "network",
				Title: a.tr("网络", "Network"),
				Items: []ui.SettingsItem{
					{
						ID:       "proxy",
						Title:    a.tr("网络代理", "Network Proxy"),
						Keywords: []string{"proxy", "http", "socks", "network", "代理", "网络"},
						Content:  proxyContent,
					},
				},
			},
		},
	}
}

func (a *AppState) toolDescription(t ToolStatusInfo) string {
	switch t.Name {
	case "yt-dlp":
		return a.tr("音视频元数据探测、字幕提取与音频下载", "Media metadata, subtitles, and audio download")
	case "ffmpeg":
		return a.tr("音频重采样 16kHz 单声道与分片处理", "16kHz mono audio resampling and chunking")
	case "deno":
		return a.tr("YouTube JS 签名挑战运行时", "JavaScript runtime for YouTube extraction")
	case "crispasr":
		return a.tr("多模型本地语音转录引擎（SenseVoice / Qwen3-ASR / X-ASR / Whisper）", "Unified local ASR engine (SenseVoice / Qwen3-ASR / X-ASR / Whisper)")
	default:
		return t.Detail
	}
}

func (a *AppState) settingsGeneralCategory(cx *core.Scope, _ ThemeTokens) ui.SettingsCategory {
	appearanceTabs := ui.Tabs[string]{
		TestID:  "settings-theme-tabs",
		Variant: ui.TabsSegmented,
		Size:    ui.SizeSmall,
		Label:   a.tr("外观", "Appearance"),
		Value: func() string {
			a.track()
			if a.settings.Theme == "" {
				return "system"
			}
			return a.settings.Theme
		},
		OnChange: func(v string) {
			a.setTheme(v)
		},
		Options: []ui.Option[string]{
			{Value: "system", Label: a.tr("跟随系统", "System"), TestID: "settings-theme-system"},
			{Value: "light", Label: a.tr("浅色", "Light"), TestID: "settings-theme-light"},
			{Value: "dark", Label: a.tr("深色", "Dark"), TestID: "settings-theme-dark"},
		},
	}

	uiLangTabs := ui.Tabs[string]{
		TestID:  "settings-uilang-tabs",
		Variant: ui.TabsSegmented,
		Size:    ui.SizeSmall,
		Label:   a.tr("界面语言", "Interface Language"),
		Value: func() string {
			a.track()
			if a.settings.UILanguage == "" {
				return "zh"
			}
			return a.settings.UILanguage
		},
		OnChange: func(v string) {
			a.setUILanguage(v)
		},
		Options: []ui.Option[string]{
			{Value: "zh", Label: "中文", TestID: "settings-uilang-zh"},
			{Value: "en", Label: "English", TestID: "settings-uilang-en"},
		},
	}

	defaultLangSelect := ui.Select[string]{
		TestID: "settings-default-lang",
		Label:  a.tr("默认摘要语言", "Default Summary Language"),
		Value: func() string {
			a.track()
			if a.settings.OutputLanguage == "" {
				return "zh"
			}
			return a.settings.OutputLanguage
		},
		OnChange: func(v string) {
			a.setOutputLanguage(v)
		},
		Options: []ui.Option[string]{
			{Value: "zh", Label: "中文", TestID: "settings-default-lang-zh"},
			{Value: "en", Label: "English", TestID: "settings-default-lang-en"},
			{Value: "ja", Label: "日本語", TestID: "settings-default-lang-ja"},
			{Value: "ko", Label: "한국어", TestID: "settings-default-lang-ko"},
		},
		Style: core.Style{Width: core.Pt(168), MaxWidth: core.Pct(100)},
	}

	summaryModeTabs := ui.Tabs[string]{
		TestID:  "settings-mode-tabs",
		Variant: ui.TabsSegmented,
		Size:    ui.SizeSmall,
		Label:   a.tr("默认摘要模式", "Default Summary Mode"),
		Value: func() string {
			a.track()
			if a.settings.SummaryMode == "" {
				return "standard"
			}
			return a.settings.SummaryMode
		},
		OnChange: func(v string) {
			a.setSummaryMode(v)
		},
		Options: []ui.Option[string]{
			{Value: "standard", Label: a.tr("标准摘要", "Standard"), TestID: "settings-mode-standard"},
			{Value: "two_step", Label: a.tr("两步深度", "Two-Step"), TestID: "settings-mode-two-step"},
		},
	}

	return ui.SettingsCategory{
		ID:    "general",
		Title: a.tr("通用", "General"),
		Icon:  lucide.Settings2,
		Groups: []ui.SettingsGroup{
			{
				ID:    "appearance",
				Title: a.tr("外观与语言", "Appearance & Language"),
				Items: []ui.SettingsItem{
					{
						ID:       "theme",
						Title:    a.tr("外观", "Appearance"),
						Keywords: []string{"theme", "appearance", "dark", "light", "system", "主题", "外观", "深色", "浅色", "系统"},
						Control:  appearanceTabs,
					},
					{
						ID:       "ui-language",
						Title:    a.tr("界面语言", "Interface Language"),
						Keywords: []string{"language", "locale", "chinese", "english", "语言", "中文", "英文"},
						Control:  uiLangTabs,
					},
				},
			},
			{
				ID:    "summary-defaults",
				Title: a.tr("默认整理偏好", "Default Summary"),
				Items: []ui.SettingsItem{
					{
						ID:       "default-lang",
						Title:    a.tr("默认摘要语言", "Summary Language"),
						Keywords: []string{"summary", "output", "language", "zh", "en", "ja", "ko", "摘要", "输出语言"},
						Control:  defaultLangSelect,
					},
					{
						ID:       "summary-mode",
						Title:    a.tr("默认摘要模式", "Summary Mode"),
						Keywords: []string{"summary", "mode", "standard", "two-step", "摘要", "模式", "标准", "两步"},
						Control:  summaryModeTabs,
					},
				},
			},
		},
	}
}
