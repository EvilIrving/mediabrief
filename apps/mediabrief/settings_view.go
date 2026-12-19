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

// settingsDialog renders the native macOS System Settings modal sheet with
// instant-save, sidebar navigation, search filtering, and progressive disclosure.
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
		a.settingsToolsCategory(cx, colors),
		a.settingsGeneralCategory(cx, colors),
	}
}

// settingsTextInput creates a right-aligned native NSGo text input that commits
// immediately on blur or Enter without remounting during typing.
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

// Category 1: Models (模型服务)
func (a *AppState) settingsModelCategory(cx *core.Scope, colors ThemeTokens) ui.SettingsCategory {
	presetTabs := ui.Tabs[string]{
		TestID:  "provider-preset-tabs",
		Variant: ui.TabsSegmented,
		Size:    ui.SizeSmall,
		Label:   a.tr("服务预设", "Provider"),
		Value: func() string {
			a.track()
			return a.activeProviderPreset()
		},
		OnChange: func(v string) {
			a.applyProviderPreset(v)
		},
		Options: []ui.Option[string]{
			{Value: "openai", Label: "OpenAI", TestID: "provider-preset-openai"},
			{Value: "deepseek", Label: "DeepSeek", TestID: "provider-preset-deepseek"},
			{Value: "anthropic", Label: "Anthropic", TestID: "provider-preset-anthropic"},
			{Value: "custom", Label: a.tr("自定义", "Custom"), TestID: "provider-preset-custom"},
		},
	}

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
				Label:   a.tr("API 协议", "API Protocol"),
				Value: func() string {
					a.track()
					if a.draftSettings.LLMProtocol == "" {
						return "openai"
					}
					return a.draftSettings.LLMProtocol
				},
				OnChange: func(v string) {
					a.setLLMProtocol(v)
				},
				Options: []ui.Option[string]{
					{Value: "openai", Label: a.tr("OpenAI 兼容", "OpenAI Compatible"), TestID: "protocol-openai"},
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
					Padding:        core.Edges{Top: 14},
					Margin:         core.Edges{Top: 14},
					Borders:        core.Edges{Top: 1},
				},
				StyleFunc: func() core.Style {
					return core.Style{BorderColor: colors.Border()}
				},
				Children: []core.Node{
					bodyText(a.tr("API 协议", "API Protocol"), 13, ui.Regular, colors.Text),
					protocolTabs,
				},
			}
		},
	}

	providerContent := core.View{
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
					bodyText(a.tr("服务预设", "Provider"), 13, ui.Regular, colors.Text),
					presetTabs,
				},
			},
			protocolRow,
		},
	}

	testConnectionContent := region(cx, func() string {
		a.track()
		return fmt.Sprintf("%v|%v|%s|%s", a.testingLLM, a.llmTestOK, a.llmTestStatus, a.settings.UILanguage)
	}, func(cx *core.Scope) core.Node {
		var rightNodes []core.Node
		if a.llmTestStatus != "" {
			statusText := a.llmTestStatus
			ok := a.llmTestOK
			rightNodes = append(rightNodes, core.View{
				TestID: "settings-test-llm-status",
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
					bodyText(statusText, 11.5, ui.Medium, func() core.Color {
						if ok {
							return colors.Success()
						}
						return colors.Error()
					}),
				},
			})
		}
		rightNodes = append(rightNodes, ui.Button{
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
		})
		return core.View{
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
				core.View{
					Style:    core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Wrap: core.Wrap, Gap: 8},
					Children: rightNodes,
				},
			},
		}
	})

	return ui.SettingsCategory{
		ID:    "model",
		Title: a.tr("模型服务", "Models"),
		Icon:  lucide.SlidersHorizontal,
		Groups: []ui.SettingsGroup{
			{
				ID:    "provider",
				Title: a.tr("服务与协议", "Provider"),
				Items: []ui.SettingsItem{
					{
						ID:       "preset",
						Title:    a.tr("服务预设", "Provider"),
						Keywords: []string{"provider", "preset", "openai", "deepseek", "anthropic", "custom", "protocol", "api", "协议", "服务预设", "自定义", "模型"},
						Content:  providerContent,
					},
				},
			},
			{
				ID:    "credentials",
				Title: a.tr("接口配置", "Credentials"),
				Items: []ui.SettingsItem{
					{
						ID:       "base-url",
						Title:    "Base URL",
						Keywords: []string{"base", "url", "endpoint", "host", "api", "接口", "地址"},
						Control:  a.settingsTextInput("settings-base-url", "Base URL", "https://api.openai.com/v1", a.draftBaseURL, false, true, 276),
					},
					{
						ID:       "api-key",
						Title:    "API Key",
						Keywords: []string{"api", "key", "token", "secret", "password", "密钥", "认证"},
						Control:  a.settingsTextInput("settings-api-key", "API Key", "sk-...", a.draftAPIKey, true, true, 276),
					},
					{
						ID:       "model-name",
						Title:    a.tr("模型名称", "Model"),
						Keywords: []string{"model", "llm", "gpt", "claude", "deepseek", "模型"},
						Control:  a.settingsTextInput("settings-model", a.tr("模型名称", "Model"), "gpt-5-mini", a.draftModel, false, true, 276),
					},
					{
						ID:       "test-connection",
						Title:    a.tr("测试连接", "Test Connection"),
						Keywords: []string{"test", "connection", "verify", "ping", "测试", "连接"},
						Content:  testConnectionContent,
					},
				},
			},
		},
	}
}

// Category 2: Transcription (语音转录)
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

func (a *AppState) settingsModelChip(colors ThemeTokens, testID, label string, active bool, onPress func()) core.Node {
	return base.Button{
		TestID:  testID,
		Label:   label,
		OnPress: func(core.PressEvent) { onPress() },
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
		return a.tr("macOS 零 Python 原生加速（CoreML + Metal）", "Zero-Python macOS native acceleration (CoreML + Metal)")
	case "windows-whisper-vulkan":
		return a.tr("Windows GPU 加速（Vulkan），本地离线高精度", "Windows Vulkan GPU acceleration for offline speech")
	case "windows-whisper-cuda":
		return a.tr("Windows NVIDIA CUDA 独显加速，适合长视频", "Windows NVIDIA CUDA acceleration for long media")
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

// Category 3: Media Tools (媒体工具)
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
						Keywords: []string{"yt-dlp", "ffmpeg", "deno", "update", "binary", "tool", "工具", "更新"},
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
	default:
		return t.Detail
	}
}

// Category 4: General (通用)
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
