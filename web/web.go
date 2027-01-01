// Package web serves the dashboard, which is built into the binary.
package web

import (
	"embed"
	"net/http"

	"github.com/gin-gonic/gin"
)

//go:embed static
var files embed.FS

const js = "text/javascript; charset=utf-8"

var types = map[string]string{"index.html": "text/html; charset=utf-8", "portal.html": "text/html; charset=utf-8", "app.js": js, "ui.js": js, "portal.js": js, "app.css": "text/css; charset=utf-8", "icon.svg": "image/svg+xml"}

// File serves one dashboard file. The policy matters because the dashboard shows
// payloads written by strangers: nothing but our own script may run.
func File(name string) gin.HandlerFunc {
	body, err := files.ReadFile("static/" + name)
	if err != nil {
		panic(err)
	}
	return func(c *gin.Context) {
		c.Header("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
		c.Header("X-Content-Type-Options", "nosniff")
		c.Header("Referrer-Policy", "no-referrer")
		c.Header("Cache-Control", "no-cache")
		c.Data(http.StatusOK, types[name], body)
	}
}
