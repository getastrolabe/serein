package main

import (
	"net/http"
	"net/http/httputil"
	"net/url"
	"path/filepath"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// newWindow prepares the window that shows the page. When serein is already
// open, it brings that window forward and this process ends here.
func newWindow(dir, listen string) *application.App {
	var w application.Window
	a := application.New(application.Options{
		Name:   "Serein",
		Assets: application.AssetOptions{Handler: windowHandler(listen)},
		SingleInstance: &application.SingleInstanceOptions{
			UniqueID: "app.astrolabe.serein",
			OnSecondInstanceLaunch: func(application.SecondInstanceData) {
				if w != nil {
					w.UnMinimise()
					w.Focus()
				}
			},
		},
		Mac:     application.MacOptions{ApplicationShouldTerminateAfterLastWindowClosed: true},
		Windows: application.WindowsOptions{WebviewUserDataPath: filepath.Join(dir, "webview")},
	})
	o := application.WebviewWindowOptions{
		Title: "Serein", Width: 900, Height: 790, MinWidth: 420, MinHeight: 320,
		BackgroundColour: application.NewRGB(0xee, 0xf1, 0xf4),
	}
	if a.Env.IsDarkMode() {
		o.BackgroundColour = application.NewRGB(0x10, 0x16, 0x1d)
	}
	if minimized() {
		o.StartState = application.WindowStateMinimised
	}
	w = a.Window.NewWithOptions(o)
	return a
}

// windowHandler gives the page to the window, and hands the rest to the
// regulation: the page shows even while that one starts again.
func windowHandler(listen string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", servePage)
	mux.Handle("/api/", &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) { r.SetURL(&url.URL{Scheme: "http", Host: listen}) },
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
			w.WriteHeader(http.StatusBadGateway)
		},
	})
	return mux
}
