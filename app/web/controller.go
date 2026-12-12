// Package web serves the trader UI: static files embedded in the binary that
// call the public rules, alerts and backtest API on the same origin.
package web

import (
	"embed"
	"io/fs"
	"net/http"

	"github.com/gin-gonic/gin"
)

// assetsPrefix is where the UI's scripts and styles are served.
const assetsPrefix = "/ui"

var (
	//go:embed static
	files embed.FS
	//go:embed static/index.html
	index []byte
)

// Register mounts the UI at GET / and its assets under /ui/.
func Register(r gin.IRouter) {
	static, err := fs.Sub(files, "static")
	if err != nil {
		panic(err) // unreachable: the directory is embedded at build time
	}
	r.GET("/", func(c *gin.Context) { c.Data(http.StatusOK, "text/html; charset=utf-8", index) })
	r.StaticFS(assetsPrefix, http.FS(static))
}
