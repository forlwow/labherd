package workspace

import (
	"errors"
	"path"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The browser can supply project metadata, never an owner, account or runner.
type projectInput struct {
	Name          string  `json:"name"`
	SourcePath    string  `json:"source_path"`
	Environment   string  `json:"environment"`
	EnvironmentID *string `json:"environment_id"`
	DatasetID     *string `json:"dataset_id"`
	DatasetPath   string  `json:"dataset_path"`
	OutputPath    string  `json:"output_path"`
	Command       string  `json:"command"`
	Archived      bool    `json:"archived"`
	Revision      int64   `json:"revision"`
}

func validText(value string, maxLen int) bool {
	return utf8.RuneCountInString(value) <= maxLen && strings.IndexFunc(value, unicode.IsControl) == -1
}

func validDirectory(dir string) bool {
	return path.IsAbs(dir) && dir != "/" && dir == path.Clean(dir) && validText(dir, 1024)
}

// Compare complete path components on the development machine. The Controller
// has no access to that filesystem and must never try to resolve its links.
func containsDir(parent, dir string) bool {
	return parent != "" && (dir == parent || strings.HasPrefix(dir, parent+"/"))
}

func pathConflict(source, data, output string) error {
	switch {
	case containsDir(output, source):
		return errOutputSource
	case containsDir(data, source):
		return errDataSource
	case containsDir(output, data) || containsDir(data, output):
		return errDataOutput
	}
	return nil
}

func validRevision(id string, revision int64, archived bool) bool {
	if id == "" {
		return revision == 0 && !archived
	}
	return idPattern.MatchString(id) && revision > 0
}

func validLink(id *string, manual string) bool {
	return id == nil || *id == "" || (idPattern.MatchString(*id) && manual == "")
}

func (p *projectInput) validate() string {
	p.Name, p.Environment = strings.TrimSpace(p.Name), strings.TrimSpace(p.Environment)
	p.Command = strings.TrimSpace(p.Command)
	if p.Name == "" || !validText(p.Name, 80) {
		return "请填写不超过 80 个字符的项目名称"
	}
	for _, dir := range []string{p.SourcePath, p.DatasetPath, p.OutputPath} {
		if dir != "" && !validDirectory(dir) {
			return "目录须为规范的 Linux 绝对路径，不能使用根目录"
		}
	}
	if p.SourcePath == "" {
		return "请填写源码目录"
	}
	if !validLink(p.EnvironmentID, p.Environment) || !validLink(p.DatasetID, p.DatasetPath) {
		return "请选择已有资源或手动填写，不能同时指定两种来源"
	}
	if !validText(p.Environment, 128) || !validText(p.Command, 2048) {
		return "请检查环境名称和单行启动命令的长度或控制字符"
	}
	return ""
}

var (
	idPattern       = regexp.MustCompile(`^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$`)
	errStale        = errors.New("stale revision")
	errOutputSource = errors.New("输出目录不能等于或包含源码目录")
	errDataSource   = errors.New("数据集目录不能等于或包含源码目录")
	errDataOutput   = errors.New("数据集目录和输出目录不能相同或相互包含")
)
