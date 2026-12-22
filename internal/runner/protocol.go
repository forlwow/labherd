// Package runner defines the personal preparation protocol and runs the worker loop.
package runner

import "time"

// Target pins identifiers. Empty storage and GPU request a recommendation.
type Target struct {
	Node    string            `json:"node_id"`
	Storage string            `json:"storage"`
	GPU     string            `json:"gpu_uuid"`
	Paths   map[string]string `json:"paths,omitempty"`
}

// Directory is a user-authorized candidate, without SSH or login details.
type Directory struct {
	Path  string   `json:"path"`
	Mount string   `json:"mount"`
	Uses  []string `json:"uses,omitempty"`
}

// Node advertises a personal name and allowed directories.
type Node struct {
	ID      string      `json:"node_id"`
	Alias   string      `json:"alias"`
	Storage []Directory `json:"storage"`
}

// Registration contains the public capabilities of this instance.
type Registration struct {
	StorageOps bool   `json:"storage_ops,omitempty"`
	Name       string `json:"name"`
	Nodes      []Node `json:"nodes"`
}

// Request is the limited user-controlled portion of a preparation.
type Request struct {
	ProjectID string `json:"project_id"`
	Revision  int64  `json:"revision"`
	Target    Target `json:"target"`
	Action    string `json:"action"`
	Preview   string `json:"preview_id,omitempty"`
}

// Work freezes the resolved project paths. No training command is sent.
type Work struct {
	ProjectName string       `json:"project_name,omitempty"`
	StorageWork *StorageWork `json:"storage_work,omitempty"`
	Inputs      []string     `json:"input_paths,omitempty"`
	Request
	Source   string `json:"source_path"`
	Dataset  string `json:"dataset_path"`
	Output   string `json:"output_path"`
	Digest   string `json:"digest,omitempty"`
	Selected string `json:"selected,omitempty"`
}

// Result is a bounded summary. Large manifests stay on the two hosts.
type Result struct {
	Inventory *Report  `json:"inventory,omitempty"`
	Message   string   `json:"message"`
	Storage   string   `json:"storage,omitempty"`
	GPU       string   `json:"gpu_uuid,omitempty"`
	Free      bool     `json:"gpu_free"`
	Usable    uint64   `json:"usable_bytes"`
	Bytes     uint64   `json:"snapshot_bytes"`
	Transfer  uint64   `json:"transfer_bytes"`
	Shortfall uint64   `json:"shortfall_bytes,omitempty"`
	Added     int      `json:"added"`
	Changed   int      `json:"changed"`
	Deleted   int      `json:"deleted"`
	Changes   []string `json:"changes,omitempty"`
	Digest    string   `json:"digest,omitempty"`
	Snapshot  string   `json:"snapshot,omitempty"`
	Report    string   `json:"report,omitempty"`
	Status    string   `json:"status,omitempty"`
}

// Job is a preparation and its lifecycle.
type Job struct {
	ID      string    `json:"id"`
	State   string    `json:"state"`
	Request Work      `json:"request"`
	Result  *Result   `json:"result,omitempty"`
	Created time.Time `json:"created_at"`
	// Confirmable is evaluated by the Controller when listing previews, using the database clock.
	Confirmable bool `json:"confirmable,omitempty"`
}

// Overview contains only the authenticated user's data.
type Overview struct {
	Runner *Registration `json:"runner"`
	Jobs   []Job         `json:"jobs"`
}

// Poll renews the lease, claims work or acknowledges a finished job.
type Poll struct {
	ID     string  `json:"id,omitempty"`
	Result *Result `json:"result,omitempty"`
	Failed bool    `json:"failed,omitempty"`
	Stop   bool    `json:"stop,omitempty"`
}
