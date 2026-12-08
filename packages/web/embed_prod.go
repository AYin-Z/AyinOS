//go:build cockpit_embed

package web

import (
	"embed"
	"io/fs"
	"net/http"
)

//go:embed all:webdist
var cockpitDist embed.FS

func cockpitAssets() http.Handler {
	dist, err := fs.Sub(cockpitDist, "webdist")
	if err != nil {
		panic(err)
	}
	return http.FileServerFS(dist)
}
