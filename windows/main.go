package main

import (
	"embed"
	"io/fs"
	"log"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/windows"
)

//go:embed all:frontend
var rawAssets embed.FS

func main() {
	frontendFS, err := fs.Sub(rawAssets, "frontend")
	if err != nil {
		logError("main", err)
		log.Fatal(err)
	}

	app := NewApp()
	err = wails.Run(&options.App{
		Title:            "My Translator",
		Width:            840,
		Height:           640,
		MinWidth:         640,
		MinHeight:        400,
		BackgroundColour: options.NewRGB(20, 22, 26),
		AssetServer: &assetserver.Options{
			Assets:  frontendFS,
			Handler: newModelFileHandler(),
		},
		OnStartup:  app.startup,
		OnShutdown: app.shutdown,
		Bind: []interface{}{
			app,
		},
		Windows: &windows.Options{
			Theme: windows.Dark,
		},
	})
	if err != nil {
		logError("main", err)
		log.Fatal(err)
	}
}
