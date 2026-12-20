// Command mediabrief runs the cross-platform NSGo desktop UI for MediaBrief · NSGo Agent.
package main

import (
	"log"

	"github.com/EvilIrving/mediabrief/internal/runtimekit"
	"github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
)

const (
	windowWidth, windowHeight       = 1280, 820
	minWindowWidth, minWindowHeight = 960, 640
)

func main() {
	dirs, err := runtimekit.ResolveDirs(runtimekit.DefaultAppName)
	if err != nil {
		log.Fatal(err)
	}
	if err := dirs.EnsureAll(); err != nil {
		log.Fatal(err)
	}

	backend := createBackend()
	defer backend.Close()
	app := NewAppState(backend)
	app.autoPrewarmASR = true
	options := []nsgo.Option{
		nsgo.DataDir(dirs.DataDir),
		nsgo.WindowSize(windowWidth, windowHeight),
		nsgo.WindowConstraints(core.WindowConstraints{
			MinWidth:  minWindowWidth,
			MinHeight: minWindowHeight,
		}),
		nsgo.WindowTitleBar(core.TitleBarHidden, ui.HeaderHeight),
		nsgo.WindowMaterial(core.WindowMaterialSidebar),
		nsgo.Appearance(themeAppearance(app.settings.Theme)),
	}
	nsgo.Run(app.root, options...)
}
