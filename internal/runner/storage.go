package runner

// Asset identifies one logical input, independently of any copies on disk.
type Asset struct {
	Kind   string `json:"kind"`
	ID     string `json:"asset_id"`
	Name   string `json:"name"`
	Source string `json:"source,omitempty"`
}

// Location is a physical observation. Only managed copies have a copy ID.
type Location struct {
	Asset
	Node       string `json:"node_id"`
	Root       string `json:"root"`
	Mount      string `json:"mount"`
	Path       string `json:"path"`
	Copy       string `json:"copy_id,omitempty"`
	Version    string `json:"version"`
	Bytes      uint64 `json:"bytes"`
	Files      uint64 `json:"files"`
	Current    bool   `json:"current,omitempty"`
	Unverified bool   `json:"unverified,omitempty"`
}

// Report contains observations and partial failures, never file manifests.
type Report struct {
	SnapshotOnly bool              `json:"snapshot_only,omitempty"`
	Locations    []Location        `json:"locations"`
	Errors       map[string]string `json:"errors"`
}

// StorageWork is filled by the Controller. Only Runner-local configuration
// grants filesystem permissions, including access to original files.
type StorageWork struct {
	Owner  string    `json:"owner"`
	Assets []Asset   `json:"assets,omitempty"`
	From   *Location `json:"from,omitempty"`
	// Confirmation binds the queued operation to its source and referencing projects.
	Confirmation string `json:"confirmation,omitempty"`
}
