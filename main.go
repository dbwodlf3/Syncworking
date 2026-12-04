package main

import (
	"embed"
	"io/fs"
	"log"

	"github.com/dbwodlf3/Syncworking/internal/desktop"
	"github.com/wailsapp/wails/v3/pkg/application"
)

//go:embed frontend/*
var assets embed.FS

//go:embed frontend/icon.png
var appIcon []byte

//go:embed stignore.template
var ignoreTemplate string

// The Windows release workflow sets this to its release tag at link time.
var releaseVersion string

// Desktop keeps the main.Desktop method names used by the frontend.
type Desktop struct{ *desktop.Desktop }

func main() {
	frontend, err := fs.Sub(assets, "frontend")
	if err != nil {
		log.Fatal(err)
	}
	app, service, err := desktop.NewApplication(frontend, appIcon, ignoreTemplate, releaseVersion)
	if err != nil {
		log.Fatal(err)
	}
	app.RegisterService(application.NewService(&Desktop{service}))
	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}
