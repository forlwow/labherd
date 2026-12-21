package webui

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestWithReleases_SwitchAndFallback(t *testing.T) {
	base := t.TempDir()
	root, err := os.OpenRoot(base)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	h := WithReleases(root, ".", testFS())
	check := func(url, body, source string) {
		t.Helper()
		rec := get(t, h, http.MethodGet, url)
		if rec.Code != http.StatusOK || rec.Body.String() != body || rec.Header().Get("X-LabHerd-Web") != source {
			t.Fatalf("%s: code=%d body=%q source=%q", url, rec.Code, rec.Body, rec.Header().Get("X-LabHerd-Web"))
		}
	}
	check("/", "<html>app</html>", "embedded")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"first", "second"} {
		must(root.MkdirAll(id+"/assets", 0o750))
		must(root.WriteFile(id+"/index.html", []byte(id), 0o600))
		must(root.WriteFile(id+"/assets/"+id+".js", []byte(id), 0o600))
		must(root.Symlink(id, "next"))
		must(root.Rename("next", "current"))
		check("/nodes/test", id, "current")
		check("/assets/"+id+".js", id, "current")
	}
	must(root.Symlink("first", "previous"))
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("If-Modified-Since", "Sun, 06 Nov 2095 08:49:37 GMT")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Body.String() != "second" {
		t.Fatalf("stale index after switch: code=%d body=%q", rec.Code, rec.Body)
	}
	other := WithReleases(root, "other", testFS())
	if got := get(t, other, http.MethodGet, "/").Body.String(); got != "<html>app</html>" {
		t.Fatalf("different controller version served %q", got)
	}
	check("/assets/first.js", "first", "previous")
	check("/assets/app-1a2b.js", "console.log(1)", "embedded")
	must(root.Symlink("../first/index.html", "second/escape.txt"))
	for _, url := range []string{"/assets/missing.js", "/escape.txt", "/previous/index.html"} {
		if rec := get(t, h, http.MethodGet, url); rec.Code != http.StatusNotFound {
			t.Fatalf("%s: code=%d", url, rec.Code)
		}
	}
	must(root.Remove("second/index.html"))
	check("/", "<html>app</html>", "embedded")
	must(root.Remove("current"))
	must(root.WriteFile("first/assets/app-1a2b.js", []byte("older"), 0o600))
	check("/", "<html>app</html>", "embedded")
	check("/assets/app-1a2b.js", "console.log(1)", "embedded")
	check("/assets/first.js", "first", "previous")
	must(os.Symlink(filepath.Join(base, "first"), filepath.Join(base, "current")))
	check("/", "<html>app</html>", "embedded")
}
