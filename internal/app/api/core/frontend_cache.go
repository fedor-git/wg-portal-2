package core

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"net/http"
	"path"
	"regexp"
	"strings"
)

const (
	// Vite puts content-hashed bundles under assets/: a new build gets new names,
	// so a cached copy never goes stale.
	cacheImmutable = "public, max-age=31536000, immutable"
	// Everything else (index.html, favicons, img/) keeps its name across builds:
	// the browser revalidates with the ETag and gets 304 while it is unchanged.
	cacheRevalidate = "no-cache"
)

// hashedAssetName matches Vite's default output name: <name>-<8 char hash>.<ext>.
// Only such files are cached as immutable; an unhashed file under assets/ keeps
// its name across builds and must be revalidated like everything else.
var hashedAssetName = regexp.MustCompile(`-[A-Za-z0-9_-]{8}\.[A-Za-z0-9]+$`)

// frontendHandler serves the embedded frontend under prefix with cache headers.
// Embedded files have no modification time, so http.FileServer sends neither
// Last-Modified nor ETag, and browsers download every file again on each visit.
// Strong ETags (content hashes computed once at startup) fix that:
// http.ServeContent answers If-None-Match with 304 when ETag is set beforehand.
type frontendHandler struct {
	prefix string // without trailing slash, e.g. "/app"
	next   http.Handler
	etags  map[string]string // path relative to the FS root, e.g. "assets/index-x.js"
}

func newFrontendHandler(prefix string, root fs.FS) (http.Handler, error) {
	etags := make(map[string]string)
	err := fs.WalkDir(root, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := fs.ReadFile(root, name)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		etags[name] = `"` + hex.EncodeToString(sum[:16]) + `"`
		return nil
	})
	if err != nil {
		return nil, err
	}

	prefix = strings.TrimSuffix(prefix, "/")
	return &frontendHandler{
		prefix: prefix,
		next:   http.StripPrefix(prefix, http.FileServer(http.FS(root))),
		etags:  etags,
	}, nil
}

func (h *frontendHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// r.URL.Path still carries the prefix here; StripPrefix removes it later.
	if rel, ok := h.lookup(r.URL.Path); ok {
		w.Header().Set("ETag", h.etags[rel])
		if strings.HasPrefix(rel, "assets/") && hashedAssetName.MatchString(path.Base(rel)) {
			w.Header().Set("Cache-Control", cacheImmutable)
		} else {
			w.Header().Set("Cache-Control", cacheRevalidate)
		}
	}
	h.next.ServeHTTP(w, r)
}

// lookup maps a request path to an embedded file the file server will serve as
// is. Directory requests resolve to index.html, as http.FileServer does.
func (h *frontendHandler) lookup(urlPath string) (string, bool) {
	rel, found := strings.CutPrefix(urlPath, h.prefix+"/")
	if !found {
		return "", false
	}
	switch {
	case rel == "" || strings.HasSuffix(rel, "/"):
		rel += "index.html"
	case rel == "index.html" || strings.HasSuffix(rel, "/index.html"):
		// http.FileServer redirects explicit index.html requests to the directory.
		return "", false
	}
	_, ok := h.etags[rel]
	return rel, ok
}
