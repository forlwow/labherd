// Package skills shares the standalone LabHerd skill's offline guides with the CLI.
package skills

import "embed"

// Guides contains only public examples. No project instructions or personal settings are read at runtime.
//
//go:embed labherd/references/*.md labherd/assets/agents.md
var Guides embed.FS
