package runner

import (
	"strings"
	"time"
	"unicode"
)

// ValidArgv checks both direct CLI arguments and a Runner-parsed command.
// Count the terminating NUL of each argument to bound even a list of empty strings.
func ValidArgv(argv []string) bool {
	if len(argv) == 0 || strings.TrimSpace(argv[0]) == "" {
		return false
	}
	size := 0
	for _, arg := range argv {
		size += len(arg) + 1
		if size > 8192 || strings.IndexFunc(arg, unicode.IsControl) != -1 {
			return false
		}
	}
	return true
}

// RunRequest names a project and an explicit single device. Argv preserves CLI
// argument boundaries. A single command is parsed by the Runner without a shell.
type RunRequest struct {
	Name      string   `json:"name,omitempty"`
	ProjectID string   `json:"project_id"`
	Revision  int64    `json:"revision"`
	Target    Target   `json:"target"`
	Command   string   `json:"command,omitempty"`
	Argv      []string `json:"argv,omitempty"`
	Hold      bool     `json:"hold,omitempty"`
}

// RunInput pins the exact source and the content that must be mounted. For a
// copy, CopyID is allocated before confirmation and Root names the target disk.
type RunInput struct {
	From    Location `json:"from"`
	Dest    string   `json:"dest"`
	Root    string   `json:"root"`
	CopyID  string   `json:"copy_id,omitempty"`
	Content string   `json:"content"`
	Copy    bool     `json:"copy"`
}

// RunPlan is the checked preview. Digest identifies source bytes independently
// of the target disk. Binding also covers the mounts and local execution policy.
type RunPlan struct {
	LibrariesDigest string     `json:"libraries_digest"`
	Argv            []string   `json:"argv"`
	Inputs          []RunInput `json:"inputs"`
	Image           string     `json:"image"`
	ImageID         string     `json:"image_id"`
	Digest          string     `json:"digest"`
	SyncDigest      string     `json:"sync_digest"`
	Binding         string     `json:"binding"`
	SnapshotID      string     `json:"snapshot_id"`
	OutputPath      string     `json:"output_path"`
	Bytes           uint64     `json:"snapshot_bytes"`
	Transfer        uint64     `json:"transfer_bytes"`
	CodeBytes       uint64     `json:"code_transfer_bytes"`
	Shortfall       uint64     `json:"shortfall_bytes,omitempty"`
}

// Run retains the original project inputs independently of future edits.
type Run struct {
	LastOutput      *time.Time `json:"last_output_at,omitempty"`
	Name            string     `json:"name,omitempty"`
	Note            string     `json:"note,omitempty"`
	Confirmed       bool       `json:"confirmed,omitempty"`
	Diagnosis       *Diagnosis `json:"diagnosis,omitempty"`
	ID              string     `json:"id"`
	Owner           string     `json:"owner"`
	Work            Work       `json:"work"`
	Environment     string     `json:"environment,omitempty"`
	Command         string     `json:"command,omitempty"`
	Argv            []string   `json:"argv,omitempty"`
	Hold            bool       `json:"hold,omitempty"`
	Assets          []Asset    `json:"assets,omitempty"`
	Locations       []Location `json:"locations,omitempty"`
	Plan            *RunPlan   `json:"plan,omitempty"`
	State           string     `json:"state"`
	Message         string     `json:"message,omitempty"`
	CancelRequested bool       `json:"cancel_requested,omitempty"`
	Progress        *Progress  `json:"progress,omitempty"`
	Container       string     `json:"container,omitempty"`
	ExitCode        *int       `json:"exit_code,omitempty"`
	Operator        string     `json:"operator,omitempty"`
	OutputPath      string     `json:"output_path,omitempty"`
	Created         time.Time  `json:"created_at"`
	Updated         time.Time  `json:"updated_at"`
	Started         *time.Time `json:"started_at,omitempty"`
	Finished        *time.Time `json:"finished_at,omitempty"`
}

// Runs is scoped to the authenticated workspace.
type Runs struct {
	More    bool          `json:"more,omitempty"`
	Results bool          `json:"results,omitempty"`
	Runner  *Registration `json:"runner"`
	Runs    []Run         `json:"runs"`
}

// RunUpdate acknowledges execution or recovery for one durable experiment.
type RunUpdate struct {
	LastOutput *time.Time `json:"last_output_at,omitempty"`
	Diagnosis  *Diagnosis `json:"diagnosis,omitempty"`
	// Docker timestamps from the same target remain useful across an outage.
	Started    *time.Time `json:"started_at,omitempty"`
	Finished   *time.Time `json:"finished_at,omitempty"`
	Inventory  *Report    `json:"inventory,omitempty"`
	ID         string     `json:"id"`
	State      string     `json:"state"`
	Message    string     `json:"message,omitempty"`
	Plan       *RunPlan   `json:"plan,omitempty"`
	Progress   *Progress  `json:"progress,omitempty"`
	Container  string     `json:"container,omitempty"`
	ExitCode   *int       `json:"exit_code,omitempty"`
	Operator   string     `json:"operator,omitempty"`
	OutputPath string     `json:"output_path,omitempty"`
}

// RunPoll is separate from the serial preparation lease.
type RunPoll struct {
	Updates []RunUpdate `json:"updates,omitempty"`
}
