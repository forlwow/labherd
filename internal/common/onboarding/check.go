package onboarding

import (
	"path"
	"slices"
	"strings"
	"time"
	"unicode"
)

// Check contains only status codes and mount points. Never transmit command
// output, local credentials, or personal directory names in a diagnostic.
type Check struct {
	Local      bool   `json:"local"`
	Connection string `json:"connection"`
	GPU        string `json:"gpu"`
	Docker     string `json:"docker"`
	Rsync      string `json:"rsync"`
	Disks      []Disk `json:"disks"`
}

// Disk describes one authorized mount without disclosing the personal directory.
type Disk struct {
	Mount  string `json:"mount"`
	Status string `json:"status"`
	Code   string `json:"code,omitempty"`
}

// Update binds a check to one revision of the caller’s node mapping.
type Update struct {
	NodeID   string `json:"node_id"`
	Revision string `json:"revision"`
	Check    Check  `json:"check"`
}

// Latest records the server receipt time of the most recent report.
type Latest struct {
	Check     Check     `json:"check"`
	CheckedAt time.Time `json:"checked_at"`
}

func validStatus(s string) bool {
	return s == "pass" || s == "fail" || s == "unknown"
}

// DiskCode restricts raw probe failures to a fixed vocabulary.
func DiskCode(code string) string {
	switch code {
	case "no_space", "quota_exceeded", "permission_denied", "read_only", "io_error", "unsafe_path", "missing_path", "mount_changed", "no_inodes", "cleanup_failed", "short_write", "budget_unavailable", "limit_exceeded":
		return code
	default:
		return "other"
	}
}

// Valid rejects unknown status codes and inconsistent connection results.
func (c Check) Valid() bool {
	if !validStatus(c.Connection) || !validStatus(c.GPU) || !validStatus(c.Docker) || !validStatus(c.Rsync) || len(c.Disks) > 64 || c.Disks == nil {
		return false
	}
	if c.Connection != "pass" && (c.GPU != "unknown" || c.Docker != "unknown" || c.Rsync != "unknown" || len(c.Disks) > 0) {
		return false
	}
	for _, d := range c.Disks {
		if !path.IsAbs(d.Mount) || path.Clean(d.Mount) != d.Mount || len(d.Mount) > 512 || strings.IndexFunc(d.Mount, unicode.IsControl) >= 0 ||
			!slices.Contains([]string{"pass", "fail", "unknown", "access"}, d.Status) || (d.Code != "" && (d.Status != "fail" || DiskCode(d.Code) != d.Code)) {
			return false
		}
	}
	return true
}
