package httpserver

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"net/http"
	"strings"
	"time"
)

const (
	indexFile           = "index.html"
	assetsPrefix        = "assets/"
	cacheForever        = "public, max-age=31536000, immutable"
	revalidateEveryTime = "no-cache"
)

func frontendHandler(dist fs.FS) http.Handler {
	files := http.FileServerFS(dist)
	index := readIndex(dist)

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

		index.serve(w, r)
	})
}

// indexPage is the frontend's index.html, read once: the embedded frontend never changes while the server runs.
type indexPage struct {
	content []byte
	etag    string
}

func readIndex(dist fs.FS) indexPage {
	content, err := fs.ReadFile(dist, indexFile)
	if err != nil {
		return indexPage{}
	}

	sum := sha256.Sum256(content)
	return indexPage{content: content, etag: `"` + hex.EncodeToString(sum[:16]) + `"`}
}

// serve sends index.html for every page of the app. Browsers check it again on each visit (no-cache), and the
// ETag lets an unchanged page answer 304 without a body.
func (i indexPage) serve(w http.ResponseWriter, r *http.Request) {
	if i.content == nil {
		http.Error(w, "The frontend has not been built. Run `make web`.", http.StatusServiceUnavailable)
		return
	}

	w.Header().Set("Cache-Control", revalidateEveryTime)
	w.Header().Set("ETag", i.etag)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	http.ServeContent(w, r, indexFile, time.Time{}, bytes.NewReader(i.content))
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
