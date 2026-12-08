package core

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"

	"github.com/go-pkgz/routegroup"
)

func newTestFrontend(t *testing.T) http.Handler {
	t.Helper()
	root := fstest.MapFS{
		"index.html":               {Data: []byte("<html>index</html>")},
		"favicon.ico":              {Data: []byte("icon")},
		"img/logo.png":             {Data: []byte("logo")},
		"assets/index-abc.js":      {Data: []byte("console.log(1)")},
		"assets/index-def.css":     {Data: []byte("body{}")},
		"assets/index-D6Kawags.js": {Data: []byte("hashed js")},
		"assets/af-tPgUcn__.svg":   {Data: []byte("<svg/>")},
	}
	h, err := newFrontendHandler("/app", root)
	if err != nil {
		t.Fatal(err)
	}
	// Mount it the way the server does, so mux redirects and prefix handling match.
	mux := routegroup.New(http.NewServeMux())
	mux.Handle("/app/", h)
	return mux
}

func get(t *testing.T, h http.Handler, path string, hdr map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestFrontendCacheHeaders(t *testing.T) {
	h := newTestFrontend(t)

	cases := []struct {
		path, wantBody, wantCache string
	}{
		{"/app/assets/index-D6Kawags.js", "hashed js", cacheImmutable},
		{"/app/assets/af-tPgUcn__.svg", "<svg/>", cacheImmutable},
		// under assets/ but without a content hash: must not be immutable
		{"/app/assets/index-abc.js", "console.log(1)", cacheRevalidate},
		{"/app/assets/index-def.css", "body{}", cacheRevalidate},
		{"/app/", "<html>index</html>", cacheRevalidate},
		{"/app/favicon.ico", "icon", cacheRevalidate},
		{"/app/img/logo.png", "logo", cacheRevalidate},
	}
	for _, c := range cases {
		t.Run(c.path, func(t *testing.T) {
			rec := get(t, h, c.path, nil)
			if rec.Code != http.StatusOK || rec.Body.String() != c.wantBody {
				t.Fatalf("code=%d body=%q, want 200 %q", rec.Code, rec.Body.String(), c.wantBody)
			}
			if got := rec.Header().Get("Cache-Control"); got != c.wantCache {
				t.Errorf("Cache-Control = %q, want %q", got, c.wantCache)
			}
			if rec.Header().Get("ETag") == "" {
				t.Error("ETag missing")
			}
		})
	}
}

func TestFrontendConditionalGet(t *testing.T) {
	h := newTestFrontend(t)

	for _, path := range []string{"/app/", "/app/assets/index-D6Kawags.js", "/app/favicon.ico"} {
		t.Run(path, func(t *testing.T) {
			etag := get(t, h, path, nil).Header().Get("ETag")
			rec := get(t, h, path, map[string]string{"If-None-Match": etag})
			if rec.Code != http.StatusNotModified || rec.Body.Len() != 0 {
				t.Fatalf("code=%d body=%d bytes, want 304 and empty body", rec.Code, rec.Body.Len())
			}
			stale := get(t, h, path, map[string]string{"If-None-Match": `"stale"`})
			if stale.Code != http.StatusOK {
				t.Fatalf("stale ETag: code=%d, want 200", stale.Code)
			}
		})
	}
}

func TestFrontendETagChangesWithContent(t *testing.T) {
	a, err := newFrontendHandler("/app", fstest.MapFS{"index.html": {Data: []byte("v1")}})
	if err != nil {
		t.Fatal(err)
	}
	b, err := newFrontendHandler("/app", fstest.MapFS{"index.html": {Data: []byte("v2")}})
	if err != nil {
		t.Fatal(err)
	}
	ea := get(t, a, "/app/", nil).Header().Get("ETag")
	eb := get(t, b, "/app/", nil).Header().Get("ETag")
	if ea == "" || ea == eb {
		t.Fatalf("ETags %q and %q, want different non-empty values", ea, eb)
	}
}

func TestFrontendUnknownPathsGetNoCacheHeaders(t *testing.T) {
	h := newTestFrontend(t)

	for _, path := range []string{"/app/assets/missing.js", "/app/nope", "/app/index.html"} {
		t.Run(path, func(t *testing.T) {
			rec := get(t, h, path, nil)
			if rec.Code == http.StatusOK {
				t.Fatalf("code=200, want 404 or redirect")
			}
			if cc := rec.Header().Get("Cache-Control"); cc != "" {
				t.Errorf("Cache-Control = %q on a non-file response, want none", cc)
			}
		})
	}
}

func TestFrontendEmbeddedBuild(t *testing.T) {
	root := fsMust(fs.Sub(frontendStatics, "frontend-dist"))
	entries, err := fs.ReadDir(root, "assets")
	if err != nil || len(entries) == 0 {
		t.Skipf("frontend not built into this tree: %v", err)
	}
	h, err := newFrontendHandler("/app", root)
	if err != nil {
		t.Fatal(err)
	}
	mux := routegroup.New(http.NewServeMux())
	mux.Handle("/app/", h)

	if cc := get(t, mux, "/app/", nil).Header().Get("Cache-Control"); cc != cacheRevalidate {
		t.Errorf("index.html Cache-Control = %q, want %q", cc, cacheRevalidate)
	}
	immutable := 0
	for _, e := range entries {
		rec := get(t, mux, "/app/assets/"+e.Name(), nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("assets/%s: code=%d", e.Name(), rec.Code)
		}
		if rec.Header().Get("Cache-Control") == cacheImmutable {
			immutable++
		}
	}
	if immutable == 0 {
		t.Fatal("no embedded asset is cached as immutable; Vite file naming may have changed")
	}
	t.Logf("%d of %d embedded assets cached as immutable", immutable, len(entries))
}
