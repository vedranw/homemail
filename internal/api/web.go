package api

import (
	"io/fs"
	"mime"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

// appCSP is the Content-Security-Policy of the interface itself. Scripts,
// styles and frames come only from this server, and none may be written into
// the page (no inline script or style): even if text from a mail ever got
// into the page as HTML, it could not run. The mail's HTML is framed from
// /api/messages/:id/html, which has its own, stricter policy.
const appCSP = "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; " +
	"frame-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"

// Go knows the types of the usual files by their extension, but not this
// one; a browser wants the manifest of an installable app as this type.
func init() {
	_ = mime.AddExtensionType(".webmanifest", "application/manifest+json")
}

// webFiles serves the browser interface from files: index.html for /, and
// the other files by name. Everything under /api/ stays the API's, and only
// GET and HEAD are files.
func webFiles(files fs.FS) gin.HandlerFunc {
	fileServer := http.FileServerFS(files)
	return func(c *gin.Context) {
		method := c.Request.Method
		if strings.HasPrefix(c.Request.URL.Path, "/api/") || (method != http.MethodGet && method != http.MethodHead) {
			abortWithError(c, http.StatusNotFound, "not found")
			return
		}
		c.Header("Content-Security-Policy", appCSP)
		c.Header("X-Content-Type-Options", "nosniff")
		// Links out of the interface, such as the wizard's to a provider's
		// app password page, do not tell where this server is.
		c.Header("Referrer-Policy", "no-referrer")
		// Always ask the server again, so a new version shows at once.
		c.Header("Cache-Control", "no-cache")
		fileServer.ServeHTTP(c.Writer, c.Request)
	}
}
