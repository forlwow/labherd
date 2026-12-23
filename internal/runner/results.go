package runner

import "time"

// Diagnosis describes evidence from the runtime. It never overrides the exit state.
type Diagnosis struct {
	Kind     string `json:"kind"`
	Summary  string `json:"summary"`
	Evidence string `json:"evidence,omitempty"`
}

// FileRequest addresses a relative path inside one experiment's output or logs.
// Only the Controller can bind a confirmed operation to a preview version.
type FileRequest struct {
	Action    string `json:"action"`
	Area      string `json:"area,omitempty"`
	Path      string `json:"path,omitempty"`
	Offset    int64  `json:"offset,omitempty"`
	Limit     int    `json:"limit,omitempty"`
	Tail      int    `json:"tail,omitempty"`
	Cursor    string `json:"cursor,omitempty"`
	Overwrite bool   `json:"overwrite,omitempty"`
	Version   string `json:"version,omitempty"`
}

// Durable distinguishes the two previewable operations from transient reads.
func (r FileRequest) Durable() bool { return r.Action == "pull" || r.Action == "clean" }

// FileEntry describes a directory entry without following symbolic links.
type FileEntry struct {
	Name     string    `json:"name"`
	Kind     string    `json:"kind"`
	Size     int64     `json:"size"`
	Modified time.Time `json:"modified"`
	Version  string    `json:"version,omitempty"`
}

// FileResult carries either one bounded view or a transfer/cleanup summary.
// Data is binary so that byte offsets also work across split UTF-8 sequences.
type FileResult struct {
	Entries     []FileEntry `json:"entries,omitempty"`
	Entry       *FileEntry  `json:"entry,omitempty"`
	Data        []byte      `json:"data,omitempty"`
	NextOffset  int64       `json:"next_offset,omitempty"`
	EOF         bool        `json:"eof,omitempty"`
	Cursor      string      `json:"cursor,omitempty"`
	Reset       bool        `json:"reset,omitempty"`
	Version     string      `json:"version,omitempty"`
	Bytes       uint64      `json:"bytes,omitempty"`
	Files       uint64      `json:"files,omitempty"`
	Destination string      `json:"destination,omitempty"`
	Conflicts   int         `json:"conflicts,omitempty"`
	Message     string      `json:"message,omitempty"`
}

// ResultTask belongs to one experiment. Only Runner claims include the frozen run.
type ResultTask struct {
	ID       string      `json:"id"`
	RunID    string      `json:"run_id"`
	Request  FileRequest `json:"request"`
	State    string      `json:"state"`
	Run      *Run        `json:"run,omitempty"`
	Result   *FileResult `json:"result,omitempty"`
	Progress *Progress   `json:"progress,omitempty"`
	Error    string      `json:"error,omitempty"`
	Created  time.Time   `json:"created_at"`
	Updated  time.Time   `json:"updated_at"`
}

// ResultTasks is a snapshot of recent transfers or a batch of Runner claims.
type ResultTasks struct {
	Tasks []ResultTask `json:"tasks"`
}

// ResultUpdate is acknowledged independently of training and preparation.
type ResultUpdate struct {
	Version  string      `json:"version,omitempty"`
	ID       string      `json:"id"`
	State    string      `json:"state"`
	Result   *FileResult `json:"result,omitempty"`
	Progress *Progress   `json:"progress,omitempty"`
	Error    string      `json:"error,omitempty"`
}

// ResultPoll advertises free capacity. Active prevents lost responses from
// creating duplicate workers while letting unacknowledged claims be reissued.
type ResultPoll struct {
	// ReadsOnly omits the write transaction even when a durable operation
	// is active. Its acknowledgements can only address the memory queue.
	ReadsOnly  bool           `json:"reads_only,omitempty"`
	Active     []string       `json:"active,omitempty"`
	Updates    []ResultUpdate `json:"updates,omitempty"`
	ReadSlots  int            `json:"read_slots"`
	WriteSlots int            `json:"write_slots"`
}

// Notification records a workspace event. It contains no file contents.
type Notification struct {
	ID      string    `json:"id"`
	RunID   string    `json:"run_id"`
	Kind    string    `json:"kind"`
	Message string    `json:"message"`
	Read    bool      `json:"read"`
	Created time.Time `json:"created_at"`
}

// Notifications contains recent messages and the total unread count.
type Notifications struct {
	Notifications []Notification `json:"notifications"`
	Unread        int            `json:"unread"`
}
