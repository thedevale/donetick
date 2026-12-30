package frontend

import (
	"embed"
	"io/fs"
	"net/http"
	"strings"

	"donetick.com/core/config"
	"github.com/gin-gonic/gin"
)

//go:embed dist
var embeddedFiles embed.FS

type Handler struct {
	ServeFrontend bool
}

func NewHandler(config *config.Config) *Handler {
	return &Handler{
		ServeFrontend: config.Server.ServeFrontend,
	}
}

func Routes(router *gin.Engine, h *Handler) {
	// this whole logic is walkaround for serving frontend files
	// TODO: figure out better way to improve it. main issue i run into is failing over to index.html when file does not exist

	if h.ServeFrontend {
		router.GET("/service-worker", serviceWorker)
		router.GET("/api/update-app", updateApp)
		// if file exists in dist folder, serve it
		router.Use(staticMiddleware("dist"))
		// if file does not exist in dist folder fallback to index.html
		router.NoRoute(staticMiddlewareNoRoute("dist"))

	}

}

// fork alexdev: these files say which version the browser loads. A copy kept by
// the browser or by a CDN would leave people on the previous one.
func decidesVersion(path string) bool {
	switch path {
	case "/", "/index.html", "/sw.js", "/registerSW.js", "/manifest.webmanifest":
		return true
	}
	return false
}

func neverCache(c *gin.Context) {
	c.Header("Cache-Control", "no-cache, no-store, must-revalidate")
	c.Header("CDN-Cache-Control", "no-store")
	c.Header("Cloudflare-CDN-Cache-Control", "no-store")
}

// fork alexdev: sw.js under an address without extension, which CDNs do not
// cache. /sw.js stays for the pages still on an older version.
func serviceWorker(c *gin.Context) {
	script, err := embeddedFiles.ReadFile("dist/sw.js")
	if err != nil {
		c.String(http.StatusNotFound, "not found")
		return
	}
	neverCache(c)
	c.Data(http.StatusOK, "text/javascript; charset=utf-8", script)
}

// fork alexdev: a way out for a browser held on an older version by its service
// worker, which never handles addresses under /api/. Removes the workers and
// the files they saved, nothing else: the sign-in stays.
func updateApp(c *gin.Context) {
	neverCache(c)
	c.Data(http.StatusOK, "text/html; charset=utf-8", []byte(updateAppPage))
}

const updateAppPage = `<!DOCTYPE html><meta charset="utf-8"><meta name="viewport" content="width=device-width"><title>Donetick</title><p>Donetick…</p>
<script>(async () => {
  try {
    const workers = await navigator.serviceWorker?.getRegistrations() ?? []
    await Promise.all(workers.map(worker => worker.unregister()))
    if (window.caches) await Promise.all((await caches.keys()).map(key => caches.delete(key)))
  } finally {
    location.replace('/')
  }
})()</script>`

func staticMiddleware(root string) gin.HandlerFunc {
	fileServer := http.FileServer(getFileSystem(root))

	return func(c *gin.Context) {
		_, err := fs.Stat(embeddedFiles, "dist"+c.Request.URL.Path)
		if err != nil {
			c.Next()
			return
		}
		// Cache-busted assets (filenames contain content hashes) can be
		// cached indefinitely. Other files like index.html must not be
		// cached so that updates are picked up immediately.
		if strings.HasPrefix(c.Request.URL.Path, "/assets/") {
			c.Header("Cache-Control", "public, max-age=31536000, immutable")
		} else if decidesVersion(c.Request.URL.Path) {
			neverCache(c)
		}
		fileServer.ServeHTTP(c.Writer, c.Request)

	}
}
func staticMiddlewareNoRoute(root string) gin.HandlerFunc {
	fileServer := http.FileServer(getFileSystem(root))

	// always serve index.html for any route does not match:
	return func(c *gin.Context) {
		// fork alexdev: a file of another version is missing, not a page. Answering
		// with index.html would let a CDN keep HTML under the name of a script.
		neverCache(c)
		if strings.HasPrefix(c.Request.URL.Path, "/assets/") {
			c.String(http.StatusNotFound, "not found")
			return
		}
		// Rewrite all requests to serve index.html
		c.Request.URL.Path = "/"
		fileServer.ServeHTTP(c.Writer, c.Request)

	}
}

func getFileSystem(path string) http.FileSystem {
	fs, err := fs.Sub(embeddedFiles, path)
	if err != nil {
		panic(err)
	}
	return http.FS(fs)
}
