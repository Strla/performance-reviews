package httpserver

import (
	"io/fs"
	"net/http"
	"strings"
)

const (
	indexFile           = "index.html"
	assetsPrefix        = "assets/"
	cacheForever        = "public, max-age=31536000, immutable"
	revalidateEveryTime = "no-cache"
)

func frontendHandler(dist fs.FS) http.Handler {
	files := http.FileServerFS(dist)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/")

		if name != "" && name != indexFile && isFile(dist, name) {
			if strings.HasPrefix(name, assetsPrefix) {
				w.Header().Set("Cache-Control", cacheForever)
			}

			files.ServeHTTP(w, r)
			return
		}

		if strings.HasPrefix(name, assetsPrefix) {
			http.NotFound(w, r)
			return
		}

		serveIndex(w, dist)
	})
}

func serveIndex(w http.ResponseWriter, dist fs.FS) {
	index, err := fs.ReadFile(dist, indexFile)
	if err != nil {
		http.Error(w, "The frontend has not been built. Run `make web`.", http.StatusServiceUnavailable)
		return
	}

	w.Header().Set("Cache-Control", revalidateEveryTime)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(index)
}

func isFile(dist fs.FS, name string) bool {
	if !fs.ValidPath(name) || isHidden(name) {
		return false
	}

	info, err := fs.Stat(dist, name)

	return err == nil && !info.IsDir()
}

func isHidden(name string) bool {
	for segment := range strings.SplitSeq(name, "/") {
		if strings.HasPrefix(segment, ".") {
			return true
		}
	}

	return false
}
