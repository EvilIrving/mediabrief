package main

import (
	"strconv"
	"testing"
	"time"

	"github.com/EvilIrving/mediabrief/internal/contracts"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestReasoningEffortPickerClickDragAndKeys(t *testing.T) {
	chosen := "medium"
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.SetTheme(MediaBriefTheme())
		val := core.NewSignal(cx, "medium")
		return reasoningEffortPicker{
			TestID: "effort",
			Label:  "推理强度",
			Levels: []effortLevelOption{
				{ID: "low", Label: "轻量"},
				{ID: "medium", Label: "均衡"},
				{ID: "high", Label: "充分"},
			},
			Selected: val.Get,
			OnChange: func(id string) {
				chosen = id
				val.Set(id)
			},
		}
	}, nsgotest.Size(600, 400), desktopEnv)

	app.Press("id:effort")
	app.WaitFor("id:effort-panel", 2*time.Second)
	track := app.Find("id:effort-track")
	if track == nil {
		t.Fatal("expected effort-track to mount")
	}

	// Drag from the left edge (low) across to the right edge (high).
	w := track.Frame.Size.Width
	y := track.Frame.Size.Height / 2
	touch := app.Touch("view:"+strconv.Itoa(int(track.ID)), core.Point{X: w * 0.15, Y: y})
	touch.Lift()
	if chosen != "low" {
		t.Fatalf("expected click on left third to choose low, got %q", chosen)
	}
	if !app.Exists("id:effort-panel") {
		t.Fatal("panel closed unexpectedly after clicking a level")
	}

	// Continuous drag from left third to right third.
	drag := app.Touch("view:"+strconv.Itoa(int(track.ID)), core.Point{X: w * 0.15, Y: y})
	drag.Move(core.Point{X: w * 0.50, Y: y})
	drag.Move(core.Point{X: w * 0.85, Y: y})
	drag.Lift()
	if chosen != "high" {
		t.Fatalf("expected drag to right third to choose high, got %q", chosen)
	}

	// Keyboard navigation.
	app.Key("left")
	if chosen != "medium" {
		t.Fatalf("expected left key to choose medium, got %q", chosen)
	}
	app.Key("home")
	if chosen != "low" {
		t.Fatalf("expected home key to choose low, got %q", chosen)
	}
	app.Key("end")
	if chosen != "high" {
		t.Fatalf("expected end key to choose high, got %q", chosen)
	}
	app.Key("enter")
	if app.Exists("id:effort-panel") {
		t.Fatal("expected enter key to close popover")
	}
}

func TestReasoningEffortPickerAppIntegrationNoRemount(t *testing.T) {
	backend := NewDemoBackend()
	backend.stepDelay = 0
	state, app := startTestApp(t, backend)

	app.WaitFor("text:Claude Code · 已就绪", 3*time.Second)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if state.agioModel != nil && !state.agioModel.State().Discovering && len(state.agioModel.State().Models()) > 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	app.Settle()
	app.WaitFor("id:empty-effort-picker", 3*time.Second)

	app.Press("id:empty-effort-picker")
	app.WaitFor("id:empty-effort-picker-panel", 2*time.Second)

	revBefore := state.rev.GetUntracked()
	effortRevBefore := state.effortRev.GetUntracked()

	app.Key("right")
	if state.settings.AgioLastEffort != "high" {
		t.Fatalf("expected effort high after right key, got %q", state.settings.AgioLastEffort)
	}
	if !app.Exists("id:empty-effort-picker-panel") {
		t.Fatal("popover unmounted/closed when effort changed")
	}
	if state.rev.GetUntracked() != revBefore {
		t.Fatalf("expected full-app rev to stay %d on effort change, got %d", revBefore, state.rev.GetUntracked())
	}
	if state.effortRev.GetUntracked() <= effortRevBefore {
		t.Fatalf("expected effortRev to advance on effort change")
	}

	app.Key("home")
	if state.settings.AgioLastEffort != "low" {
		t.Fatalf("expected effort low after home key, got %q", state.settings.AgioLastEffort)
	}
	if !app.Exists("id:empty-effort-picker-panel") {
		t.Fatal("popover closed unexpectedly after home key")
	}

	app.Key("enter")
	if app.Exists("id:empty-effort-picker-panel") {
		t.Fatal("expected popover to close on enter key")
	}
}

func TestSettingsAffectAgentHostSkipsEffortChange(t *testing.T) {
	base := contracts.DefaultSettings()
	changedEffort := base.Clone()
	changedEffort.AgioLastEffort = "high"
	changedEffort.AgioLastModel = "openai:gpt-5"
	if settingsAffectAgentHost(base, changedEffort) {
		t.Fatal("changing only AgioLastEffort/AgioLastModel should not trigger agent host rediscovery")
	}

	changedProxy := base.Clone()
	changedProxy.ProxyURL = "http://127.0.0.1:7890"
	if !settingsAffectAgentHost(base, changedProxy) {
		t.Fatal("changing ProxyURL must trigger agent host update")
	}

	changedDisabled := base.Clone()
	changedDisabled.AgioDisabledAgents = []string{"claude"}
	if !settingsAffectAgentHost(base, changedDisabled) {
		t.Fatal("changing AgioDisabledAgents must trigger agent host update")
	}
}
