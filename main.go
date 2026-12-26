package main

import (
	"context"
	"embed"
	"io/fs"
	"log"
	goruntime "runtime"
	"time"

	"github.com/ewaldj/ewake/core"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/menu"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/runtime"
)

//go:embed frontend
var assets embed.FS

type App struct {
	ctx context.Context
	svc *core.Service
}

// OpenListFile shows the file dialog and returns the text ("" = cancelled).
func (a *App) OpenListFile(title, lists, all string) (string, error) {
	p, err := runtime.OpenFileDialog(a.ctx, runtime.OpenDialogOptions{
		Title: title,
		Filters: []runtime.FileFilter{
			{DisplayName: lists + " (*.txt, *.csv, *.tsv, *.lst)", Pattern: "*.txt;*.csv;*.tsv;*.lst"},
			{DisplayName: all + " (*.*)", Pattern: "*.*"},
		},
	})
	if err != nil || p == "" {
		return "", err
	}
	return core.ReadListFile(p)
}

// OpenKeyFile returns the path of a private SSH key.
func (a *App) OpenKeyFile(title string) (string, error) {
	return runtime.OpenFileDialog(a.ctx, runtime.OpenDialogOptions{Title: title, ShowHiddenFiles: true})
}

// SaveBackupFile asks for a target and writes the backup; it returns the path
// ("" = cancelled).
func (a *App) SaveBackupFile(title, kind string) (string, error) {
	p, err := runtime.SaveFileDialog(a.ctx, runtime.SaveDialogOptions{
		Title: title, DefaultFilename: "ewake-backup-" + time.Now().Format("2006-01-02") + ".json",
		Filters: []runtime.FileFilter{{DisplayName: kind + " (*.json)", Pattern: "*.json"}},
	})
	if err != nil || p == "" {
		return "", err
	}
	return p, a.svc.WriteBackupFile(p)
}

// OpenBackupFile returns the content of the chosen file ("" = cancelled).
func (a *App) OpenBackupFile(title, kind, all string) (string, error) {
	p, err := runtime.OpenFileDialog(a.ctx, runtime.OpenDialogOptions{
		Title: title,
		Filters: []runtime.FileFilter{
			{DisplayName: kind + " (*.json)", Pattern: "*.json"},
			{DisplayName: all + " (*.*)", Pattern: "*.*"}, // also for hosts.json.before-restore-…
		},
	})
	if err != nil || p == "" {
		return "", err
	}
	return core.ReadListFile(p)
}

func main() {
	path, err := core.DefaultPath()
	if err != nil {
		log.Fatal(err)
	}
	svc, err := core.NewService(path)
	if err != nil {
		log.Fatal(err)
	}
	front, err := fs.Sub(assets, "frontend")
	if err != nil {
		log.Fatal(err)
	}
	app := &App{svc: svc}
	opts := &options.App{
		Title: "ewake", Width: 1180, Height: 740, MinWidth: 1020, MinHeight: 460,
		AssetServer: &assetserver.Options{Assets: front},
		OnStartup: func(ctx context.Context) {
			app.ctx = ctx
			core.Run(ctx, svc, func(s core.Status) { runtime.EventsEmit(ctx, "status", s) })
			go runBadge(ctx, svc)
		},
		Bind: []interface{}{app, svc},
	}
	if goruntime.GOOS == "darwin" { // without a menu, ⌘C/⌘V do not work there
		opts.Menu = menu.NewMenuFromItems(menu.AppMenu(), menu.EditMenu(), menu.WindowMenu())
	}
	if err := wails.Run(opts); err != nil {
		log.Fatal(err)
	}
}
