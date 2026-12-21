package webui

import (
	"io/fs"
	"net/http"
	"os"
	"path"
	"strings"
)

// WithReleases 每次请求重新解析 current，在原子切换目录后立即提供新页面。
// 仅允许读取选中的构建目录，禁止通过软链接访问挂载点外的文件。
func WithReleases(root *os.Root, version string, files fs.FS) http.Handler {
	embedded := Handler(files, files != nil)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		asset := strings.HasPrefix(name, "assets/")
		if serveRelease(w, r, root, version+"/current", name, asset) {
			return
		}
		// 切回内嵌页面后，同名资源也要来自内嵌构建。旧标签页仍可
		// 从 previous 加载只在上一版出现的哈希资源。
		if asset && (files == nil || !isFile(files, name)) && serveRelease(w, r, root, version+"/previous", name, true) {
			return
		}
		w.Header().Set("X-LabHerd-Web", "embedded")
		embedded.ServeHTTP(w, r)
	})
}

func serveRelease(w http.ResponseWriter, r *http.Request, root *os.Root, link, name string, asset bool) bool {
	dir, err := root.OpenRoot(link)
	if err != nil {
		return false
	}
	defer func() { _ = dir.Close() }()
	files := dir.FS()
	if !isFile(files, "index.html") || (asset && !isFile(files, name)) {
		return false
	}
	w.Header().Set("X-LabHerd-Web", path.Base(link))
	Handler(files, true).ServeHTTP(w, r)
	return true
}
