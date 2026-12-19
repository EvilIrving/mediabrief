package main

import (
	"math"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
)

const (
	effortBarHeight  core.Points = 18
	effortLabelGap   core.Points = 8
	effortLabelH     core.Points = 16
	effortPanelPad   core.Points = 14
	effortMinGap     core.Points = 12
	effortPanelMinW  core.Points = 260
	effortDragSlop               = 3.0
)

var (
	effortBarSpring = core.SpringConfig{
		Stiffness: 460,
		Damping:   34,
		Mass:      1,
	}
	effortPopupTransition = core.Transition{
		Duration:   130 * time.Millisecond,
		Easing:     core.EaseOut,
		Properties: core.TransitionOpacity | core.TransitionTransform,
	}
	effortPopupStarting = core.Style{
		Opacity:   core.Alpha(0),
		Transform: core.Transform{Scale: 0.96, TranslateY: 3},
	}
	effortPopupEnding = core.Style{
		Opacity:   core.Alpha(0),
		Transform: core.Transform{Scale: 0.96},
	}
)

type effortLevelOption struct {
	ID    string
	Label string
}

// reasoningEffortPicker preserves the original pill-bar visual design
// ("推理强度" header, violet-to-fuchsia gradient pill bar, edge-to-edge level
// labels underneath) while replacing the heavy Metal shader clock and discrete
// slider with a native compositor-driven spring bar (120Hz TranslateX, 1:1
// continuous pointer tracking, zero shaders, zero idle timers).
type reasoningEffortPicker struct {
	TestID   string
	Label    string
	Levels   []effortLevelOption
	Selected func() string
	OnChange func(id string)
}

func (p reasoningEffortPicker) Render(cx *core.Scope) core.Node {
	n := len(p.Levels)
	if n == 0 {
		return nil
	}

	colors := themeOf(cx)
	open := core.NewSignal(cx, false)

	selectedIndex := func() int {
		if p.Selected != nil {
			v := p.Selected()
			for i, lvl := range p.Levels {
				if lvl.ID == v {
					return i
				}
			}
		}
		return 0
	}

	levelLabel := func() string {
		return p.Levels[selectedIndex()].Label
	}

	strengthOf := func(idx int) float32 {
		if n <= 1 {
			return 1
		}
		return float32(clampEffortIndex(idx, n)) / float32(n-1)
	}

	effortInk := func(idx int) core.Color {
		s := strengthOf(idx)
		if cx.Dark() {
			return ui.Mix(core.RGB(0xA78BFA), core.RGB(0xE879F9), 0.55*s)
		}
		return ui.Mix(core.RGB(0x7C3AED), core.RGB(0xC026D3), 0.55*s)
	}

	iconInk := func() core.Color {
		s := strengthOf(selectedIndex())
		return ui.Mix(colors.TextMuted(), effortInk(selectedIndex()), min(1, 0.35+s*1.15))
	}

	triggerFace := core.Group([]core.Node{
		core.View{
			Style: core.Style{
				Width:          core.Pt(14),
				Height:         core.Pt(14),
				FlexShrink:     core.NoShrink,
				AlignItems:     core.AlignCenter,
				JustifyContent: core.JustifyCenter,
			},
			Children: []core.Node{
				ui.Icon(lucide.Brain, 12, iconInk),
			},
		},
		func() core.Node {
			lbl := ui.Textf(levelLabel, 12.5, ui.Regular, colors.TextMuted)
			lbl.MaxLines = 1
			lbl.Style.MinWidth = core.Pt(0)
			lbl.Style.FlexShrink = core.Shrink(1)
			lbl.StyleFunc = func() core.Style {
				if open.Get() {
					return core.Style{Color: colors.Text()}
				}
				return core.Style{Color: colors.TextMuted()}
			}
			return lbl
		}(),
		core.View{
			Style: core.Style{FlexShrink: core.NoShrink},
			Children: []core.Node{
				ui.Icon(lucide.ChevronDown, 10.5, func() core.Color {
					return ui.Alpha(colors.TextMuted(), 0.72)
				}),
			},
		},
	})

	triggerStyle := core.Style{
		Direction:    core.Row,
		Height:       core.Pt(26),
		FlexShrink:   core.NoShrink,
		Padding:      core.Symmetric(0, 7),
		CornerRadius: 6,
		AlignItems:   core.AlignCenter,
		Gap:          6,
		Cursor:       core.CursorPointer,
		Disabled:     &core.Style{Opacity: core.Alpha(0.7)},
	}

	triggerStates := func() core.Style {
		bg := core.Color(0)
		if open.Get() {
			bg = colors.SurfaceHover()
		}
		return core.Style{
			Background:   bg,
			Hover:        &core.Style{Background: colors.SurfaceHover()},
			Pressed:      &core.Style{Background: colors.SurfacePressed()},
			FocusVisible: ui.FocusRing(cx, 2),
		}
	}

	tooltip := core.View{
		Style: core.Style{
			CornerRadius: ui.RadiusSmall,
			Padding:      core.Symmetric(4, 8),
			MaxWidth:     core.Pt(240),
		},
		StyleFunc: func() core.Style {
			return core.Style{
				Background: colors.Text(),
				Shadows:    ui.FinOf(cx).Raised().Shadows,
			}
		},
		Children: []core.Node{
			core.Text{
				Content:   p.Label,
				Style:     ui.TypeCaption,
				StyleFunc: ui.Colored(colors.Bg),
			},
		},
	}

	return base.Popover{
		Open:         open.Get,
		OnOpenChange: func(v bool, _ base.Reason) { open.Set(v) },
		Placement:    core.PlaceTop,
		Align:        core.AlignStart,
		Offset:       6,
		Margin:       8,
		Label:        p.Label,
		TestID:       p.TestID,
		Style:        triggerStyle,
		StyleFunc:    triggerStates,
		Trigger:      triggerFace,
		Tooltip:      tooltip,
		PopupStyle: core.Style{
			Padding:    core.All(0),
			MaxWidth:   core.Pt(480),
			Transition: effortPopupTransition,
		},
		PopupStyleFunc: func() core.Style {
			return ui.FinOf(cx).Menu().Over(core.Style{
				CornerRadius: ui.RadiusCard,
				BorderWidth:  1,
				BorderColor:  colors.BorderLight(),
				Color:        colors.Text(),
			})
		},
		StartingStyle: effortPopupStarting,
		EndingStyle:   effortPopupEnding,
		Children: []core.Node{
			core.Func(func(cx *core.Scope) core.Node {
				return p.panel(cx, colors, open, selectedIndex, effortInk)
			}),
		},
	}
}

func (p reasoningEffortPicker) panel(
	cx *core.Scope,
	colors ThemeTokens,
	open *core.Signal[bool],
	selectedIndex func() int,
	effortInk func(int) core.Color,
) core.Node {
	n := len(p.Levels)

	// Reserve each label's semibold width so selecting a level never shifts others.
	slots := make([]core.Points, n)
	total := core.Points(0)
	for i, lvl := range p.Levels {
		slots[i] = core.Points(math.Ceil(float64(cx.MeasureText(lvl.Label, core.Font{Size: 11.5, Weight: ui.Semibold}).Width))) + 2
		total += slots[i]
	}

	width := max(effortPanelMinW, total+core.Points(n-1)*effortMinGap+2*effortPanelPad)
	inner := width - 2*effortPanelPad
	innerPx := float64(inner)

	gap := core.Points(0)
	if n > 1 {
		gap = (inner - total) / core.Points(n-1)
	}

	// Each level's fill reaches the right edge of its label (min 18% so the
	// rounded pill cap stays clean on the first level).
	ends := make([]float64, n)
	labelStarts := make([]float64, n)
	labelEnds := make([]float64, n)
	u := core.Points(0)
	for i := range n {
		labelStarts[i] = float64(u)
		labelEnds[i] = float64(u + slots[i])
		ends[i] = float64(u+slots[i]) / innerPx
		u += slots[i] + gap
	}
	if n > 0 && ends[0] < 0.18 {
		ends[0] = 0.18
	}
	ends[n-1] = 1.0

	offsetFor := func(frac float64) float64 {
		// Slide a full-width rounded gradient pill from -innerPx (0%) to 0 (100%)
		// inside the clipped pill track: 100% native compositor, zero relayout.
		f := clampFloat(frac, 0.08, 1.0)
		return -(1.0 - f) * innerPx
	}

	indexForX := func(x float64) int {
		if n <= 1 || innerPx <= 0 {
			return 0
		}
		x = clampFloat(x, 0, innerPx)
		// Clicking directly on a label's horizontal span picks that exact level.
		for i := range n {
			if x >= labelStarts[i]-4 && x <= labelEnds[i]+4 {
				return i
			}
		}
		// Otherwise snap to the nearest visual fill stop by midpoint.
		frac := x / innerPx
		best := 0
		bestDist := math.Abs(frac - ends[0])
		for i := 1; i < n; i++ {
			if d := math.Abs(frac - ends[i]); d < bestDist {
				bestDist = d
				best = i
			}
		}
		return best
	}

	reduceMotion := ui.ReduceMotion(cx)
	initIdx := core.Untracked(cx, selectedIndex)
	fillX := core.NewAnimatedValue(cx, offsetFor(ends[initIdx]))

	previewIdx := core.NewSignal(cx, -1)
	hovered := core.NewSignal(cx, false)
	dragging := core.NewSignal(cx, false)

	activeIdx := func() int {
		if idx := previewIdx.Get(); idx >= 0 {
			return idx
		}
		return selectedIndex()
	}

	animateTo := func(idx int) {
		target := offsetFor(ends[clampEffortIndex(idx, n)])
		if reduceMotion {
			fillX.Set(target)
			return
		}
		cx.StartAnimation(core.Spring(fillX, target, effortBarSpring), nil)
	}

	commit := func(idx int) {
		idx = clampEffortIndex(idx, n)
		if idx != core.Untracked(cx, selectedIndex) && p.OnChange != nil {
			p.OnChange(p.Levels[idx].ID)
		}
	}

	// Keep the spring bar synced when selection changes via keyboard or external state.
	cx.Effect(func() {
		idx := selectedIndex()
		if !dragging.Get() {
			animateTo(idx)
		}
	})

	// Keyboard navigation while popover is open.
	stepBy := func(delta int) {
		cur := core.Untracked(cx, selectedIndex)
		next := clampEffortIndex(cur+delta, n)
		commit(next)
		animateTo(next)
	}
	cx.OnKeyWith("left", core.KeyOptions{When: core.KeyAlways}, func() { stepBy(-1) })
	cx.OnKeyWith("right", core.KeyOptions{When: core.KeyAlways}, func() { stepBy(1) })
	cx.OnKeyWith("home", core.KeyOptions{When: core.KeyAlways}, func() {
		commit(0)
		animateTo(0)
	})
	cx.OnKeyWith("end", core.KeyOptions{When: core.KeyAlways}, func() {
		commit(n - 1)
		animateTo(n - 1)
	})
	cx.OnKeyWith("enter", core.KeyOptions{When: core.KeyAlways}, func() { open.Set(false) })

	// Unified click + 1:1 continuous drag gesture over both the bar and labels.
	var (
		dragStartX float64
		moved      bool
	)

	responder := &core.Responder{
		Keep: true,
		Claims: []core.TouchClaim{{
			Ask: func(core.ResponderEvent) bool { return true },
		}},
		OnGrant: func(e core.ResponderEvent) {
			x := clampFloat(float64(e.Position.X), 0, innerPx)
			dragStartX = x
			moved = false
			hit := indexForX(x)
			previewIdx.Set(hit)
			dragging.Set(true)
			commit(hit)
			animateTo(hit)
		},
		OnMove: func(e core.ResponderEvent) {
			dx := float64(e.Gesture.Delta.X)
			if !moved && math.Abs(dx) < effortDragSlop {
				return
			}
			moved = true
			x := clampFloat(dragStartX+dx, 0, innerPx)
			fillX.Set(offsetFor(x / innerPx))
			idx := indexForX(x)
			if previewIdx.GetUntracked() != idx {
				previewIdx.Set(idx)
			}
		},
		OnRelease: func(core.ResponderEvent) {
			finalIdx := core.Untracked(cx, activeIdx)
			dragging.Set(false)
			previewIdx.Set(-1)
			commit(finalIdx)
			animateTo(finalIdx)
		},
		OnTerminate: func(core.ResponderEvent) {
			finalIdx := core.Untracked(cx, activeIdx)
			dragging.Set(false)
			previewIdx.Set(-1)
			commit(finalIdx)
			animateTo(finalIdx)
		},
	}

	// Header row: "推理强度" left, active level right in violet-to-fuchsia ink.
	title := ui.Text(p.Label, 13, ui.Medium, colors.Text)
	title.MaxLines = 1
	title.Style.FlexGrow = 1
	title.Style.FlexShrink = core.Shrink(1)
	title.Style.MinWidth = core.Pt(0)

	valueText := ui.Textf(func() string {
		return p.Levels[activeIdx()].Label
	}, 13, ui.Semibold, func() core.Color {
		return effortInk(activeIdx())
	})
	valueText.Style.FlexShrink = core.NoShrink

	header := core.View{
		Style: core.Style{
			Direction:  core.Row,
			AlignItems: core.AlignCenter,
			Gap:        8,
			MinWidth:   core.Pt(0),
		},
		Children: []core.Node{title, valueText},
	}

	// Native gradient fill capsule sliding at 120Hz via compositor TranslateX.
	gradientFill := core.View{
		PointerEvents: core.PointerEventsNone,
		Style: core.Style{
			Position:     core.Absolute,
			Top:          core.Pt(0),
			Left:         core.Pt(0),
			Width:        core.Pt(inner),
			Height:       core.Pt(effortBarHeight),
			CornerRadius: effortBarHeight / 2,
			Animated: &core.AnimatedStyle{
				TranslateX: fillX,
			},
		},
		StyleFunc: func() core.Style {
			if cx.Dark() {
				return core.Style{
					Gradients: []core.Gradient{
						core.LinearGradient(90, core.RGB(0x6366F1), core.RGB(0x8B5CF6), core.RGB(0xD946EF)),
					},
				}
			}
			return core.Style{
				Gradients: []core.Gradient{
					core.LinearGradient(90, core.RGB(0x6366F1), core.RGB(0x8B5CF6), core.RGB(0xC026D3)),
				},
			}
		},
	}

	barTrack := core.View{
		PointerEvents: core.PointerEventsNone,
		Style: core.Style{
			Width:        core.Pt(inner),
			Height:       core.Pt(effortBarHeight),
			CornerRadius: effortBarHeight / 2,
			Overflow:     core.Hidden,
		},
		StyleFunc: func() core.Style {
			alpha := float32(0.08)
			if hovered.Get() || dragging.Get() {
				alpha = 0.12
			}
			return core.Style{
				Background: ui.Alpha(colors.Text(), alpha),
			}
		},
		Children: []core.Node{gradientFill},
	}

	// Edge-to-edge level labels directly beneath the bar.
	names := make([]core.Node, n)
	for i, lvl := range p.Levels {
		segIdx := i
		align := core.TextAlignCenter
		switch i {
		case 0:
			align = core.TextAlignStart
		case n - 1:
			align = core.TextAlignEnd
		}
		names[i] = core.Text{
			Content:  lvl.Label,
			MaxLines: 1,
			Style: core.Style{
				Width:      core.Pt(slots[i]),
				FontSize:   11.5,
				LineHeight: effortLabelH,
				TextAlign:  align,
			},
			StyleFunc: func() core.Style {
				if activeIdx() == segIdx {
					return core.Style{
						Color:      colors.Text(),
						FontWeight: ui.Semibold,
					}
				}
				return core.Style{
					Color:      colors.TextMuted(),
					FontWeight: ui.Regular,
				}
			},
		}
	}

	labelsRow := core.View{
		PointerEvents: core.PointerEventsNone,
		Style: core.Style{
			Width:          core.Pt(inner),
			Height:         core.Pt(effortLabelH),
			Direction:      core.Row,
			JustifyContent: core.JustifySpaceBetween,
			AlignItems:     core.AlignCenter,
		},
		Children: names,
	}

	trackTestID := ""
	if p.TestID != "" {
		trackTestID = p.TestID + "-track"
	}
	control := core.View{
		TestID:       trackTestID,
		Responder:    responder,
		OnMouseEnter: func(core.MouseEvent) { hovered.Set(true) },
		OnMouseLeave: func(core.MouseEvent) { hovered.Set(false) },
		Style: core.Style{
			Width:  core.Pt(inner),
			Height: core.Pt(effortBarHeight + effortLabelGap + effortLabelH),
			Gap:    effortLabelGap,
			Cursor: core.CursorPointer,
		},
		Children: []core.Node{barTrack, labelsRow},
	}

	panelTestID := ""
	if p.TestID != "" {
		panelTestID = p.TestID + "-panel"
	}
	return core.View{
		TestID: panelTestID,
		Style: core.Style{
			Width:   core.Pt(width),
			Padding: core.All(effortPanelPad),
			Gap:     10,
		},
		Children: []core.Node{header, control},
	}
}

func clampEffortIndex(idx, n int) int {
	if n <= 0 {
		return 0
	}
	if idx < 0 {
		return 0
	}
	if idx >= n {
		return n - 1
	}
	return idx
}

func clampFloat(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
