package main

import (
	"net/http"
	"path"
	"regexp"
	"strings"
)

var hashedAsset = regexp.MustCompile(`-[A-Z0-9]{8}\.(js|css|woff2|svg|png)$`)

// webFiles serves the Angular build. Addresses such as /settings/account belong to
// the app's own router, so they get the entry page.
func webFiles(root string) http.Handler {
	dir := http.Dir(root)
	files := http.FileServer(dir)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Revalidate everything but hashed assets, so upgrades load the current ones.
		w.Header().Set("Cache-Control", "no-cache")
		name := path.Clean("/" + r.URL.Path)
		if file, err := dir.Open(name); err == nil {
			info, err := file.Stat()
			file.Close()
			if err == nil && !info.IsDir() {
				if hashedAsset.MatchString(name) {
					w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
				}
				files.ServeHTTP(w, r)
				return
			}
		}
		if strings.Contains(path.Base(name), ".") {
			http.NotFound(w, r)
			return
		}
		entry := r.Clone(r.Context())
		entry.URL.Path = "/"
		files.ServeHTTP(w, entry)
	})
}

func (a *app) health(w http.ResponseWriter, r *http.Request) {
	var one int
	if err := a.db.QueryRowContext(r.Context(), `SELECT 1`).Scan(&one); err != nil {
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	_, _ = w.Write([]byte("ok\n"))
}
