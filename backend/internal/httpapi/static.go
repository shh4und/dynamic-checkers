package httpapi

import (
	"bytes"
	"embed"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

//go:embed fallback/*
var embeddedFallbackFS embed.FS

func newStaticHandler(staticDir string) http.Handler {
	embeddedSub, err := fs.Sub(embeddedFallbackFS, "fallback")
	if err != nil {
		panic("httpapi: falha ao carregar fallback embutido: " + err.Error())
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		activeFS := embeddedSub
		if hasDiskIndex(staticDir) {
			activeFS = os.DirFS(staticDir)
		}

		serveSPAFromFS(w, r, activeFS)
	})
}

func hasDiskIndex(staticDir string) bool {
	trimmed := strings.TrimSpace(staticDir)
	if trimmed == "" {
		return false
	}
	st, err := os.Stat(filepath.Join(trimmed, "index.html"))
	return err == nil && !st.IsDir()
}

func serveSPAFromFS(w http.ResponseWriter, r *http.Request, root fs.FS) {
	cleaned := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	target := cleaned
	if target == "" || target == "." {
		target = "index.html"
	}

	if !fs.ValidPath(target) {
		target = "index.html"
	} else if st, err := fs.Stat(root, target); err != nil {
		target = "index.html"
	} else if st.IsDir() {
		dirIndex := path.Join(target, "index.html")
		if idxSt, idxErr := fs.Stat(root, dirIndex); idxErr == nil && !idxSt.IsDir() {
			target = dirIndex
		} else {
			target = "index.html"
		}
	}

	data, err := fs.ReadFile(root, target)
	if err != nil {
		http.NotFound(w, r)
		return
	}

	if strings.HasPrefix(target, "assets/") {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "no-cache")
	}

	modTime := time.Time{}
	if st, statErr := fs.Stat(root, target); statErr == nil {
		modTime = st.ModTime()
	}
	http.ServeContent(w, r, path.Base(target), modTime, bytes.NewReader(data))
}
