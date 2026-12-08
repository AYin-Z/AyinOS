//go:build !cockpit_embed

package web

import "net/http"

func cockpitAssets() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if _, err := w.Write([]byte("<!doctype html><title>AyinOS Cockpit</title><h1>AyinOS Cockpit</h1>")); err != nil {
			panic(http.ErrAbortHandler)
		}
	})
}
