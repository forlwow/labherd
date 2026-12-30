package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Local policy for optional, project-specific build and smoke-test programs.
// Both run inside a constrained container on the selected target.
type runCommands struct {
	Build []string `yaml:"build" json:"build"`
	Test  []string `yaml:"test" json:"test"`
}

type config struct {
	WorkspaceID string `yaml:"workspace_id,omitempty"`
	digests     *digestCache
	transfers   bool                   // Negotiated with the Controller at Runner registration.
	pullRate    uint64                 // Per-transfer bytes/sec, set only by the local Runner.
	Experiments map[string]runCommands `yaml:"experiments"`
	Controller  string                 `yaml:"controller"`
	User        *principal             `yaml:"user"`
	Nodes       map[string]target      `yaml:"nodes"`
}

type origin struct {
	Kind  string `yaml:"kind" json:"kind"`
	Name  string `yaml:"name" json:"name"`
	Path  string `yaml:"path" json:"path"`
	Mount string `yaml:"mount" json:"mount"`
}

type target struct {
	ManagedKey bool `yaml:"labherd_key,omitempty"`
	keyFile    string
	Image      string   `yaml:"image"`
	Libraries  []string `yaml:"libraries"`
	Origins    []origin `yaml:"origins"`
	ID         string   `yaml:"id"`
	SSH        string   `yaml:"ssh"`
	Local      bool     `yaml:"local"`
	Account    string   `yaml:"account"`
	Storage    []root   `yaml:"storage"`
}

type root struct {
	Path          string   `yaml:"path" json:"path"`
	Mount         string   `yaml:"mount" json:"mount"`
	OwnerID       string   `yaml:"owner_id" json:"-"`
	Uses          []string `yaml:"uses" json:"-"`
	MaxWrite      string   `yaml:"max_write" json:"-"`
	MaxWriteBytes *uint64  `yaml:"-" json:"max_write_bytes,omitempty"`
	Budget        budget   `yaml:"-" json:"budget"`
	Reserve       string   `yaml:"reserve" json:"-"`
	ReserveBytes  uint64   `yaml:"-" json:"reserve_bytes"`
}

var (
	sizePattern = regexp.MustCompile(`^([0-9]+)([KMGT]?)((?:I)?B)?$`)
	namePattern = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_@.:-]*$`)
)

func parseSize(value string) (uint64, error) {
	m := sizePattern.FindStringSubmatch(strings.ToUpper(value))
	if m != nil && (m[2] != "" || m[3] != "IB") {
		shift := 10 * (strings.Index("KMGT", m[2]) + 1)
		if m[2] == "" {
			shift = 0
		}
		if n, err := strconv.ParseUint(m[1], 10, 64-shift); err == nil {
			return n << shift, nil
		}
	}
	return 0, fmt.Errorf("invalid size %q (use e.g. 512M, 20G or 1TiB)", value)
}

func readConfig(path string) (config, error) {
	cfg := config{Controller: "http://127.0.0.1:8080"}
	optional := path == ""
	if optional {
		dir, err := os.UserConfigDir()
		if err != nil {
			return cfg, err
		}
		path = filepath.Join(dir, "labherd", "config.yaml")
	}
	f, err := os.Open(filepath.Clean(path))
	if optional && errors.Is(err, os.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return cfg, err
	}
	defer func() { _ = f.Close() }()
	decoder := yaml.NewDecoder(f)
	decoder.KnownFields(true)
	if err := decoder.Decode(&cfg); err != nil {
		return cfg, fmt.Errorf("read config: %w", err)
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return cfg, errors.New("expected a single YAML document")
	}
	return cfg, cfg.validate()
}

func (c config) validate() error {
	if c.User != nil && (!namePattern.MatchString(c.User.ID) || (c.User.Role != roleUser && c.User.Role != roleViewer)) {
		return errors.New("user requires an id and a personal role (user or viewer)")
	}
	for dir, cmds := range c.Experiments {
		if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir || dir == "/" {
			return errors.New("experiment keys must be absolute project paths")
		}
		for _, argv := range [][]string{cmds.Build, cmds.Test} {
			if len(argv) > 0 && argv[0] == "" || len(argv) > 256 {
				return errors.New("expected a build/test argument vector")
			}
			for _, arg := range argv {
				if strings.ContainsRune(arg, 0) {
					return errors.New("invalid build/test argument")
				}
			}
		}
	}
	ids := map[string]bool{}
	for alias, t := range c.Nodes {
		if !namePattern.MatchString(alias) || t.ID == "" || ids[t.ID] {
			return fmt.Errorf("invalid node alias or missing/duplicate id for %q", alias)
		}
		if _, exists := c.Nodes[t.ID]; exists && alias != t.ID {
			return fmt.Errorf("ambiguous node id %q", t.ID)
		}
		if strings.HasPrefix(t.Image, "-") || strings.ContainsAny(t.Image, " \t\r\n\x00") {
			return fmt.Errorf("%s: invalid run image", alias)
		}
		for _, lib := range t.Libraries {
			if !filepath.IsAbs(lib) || filepath.Clean(lib) != lib || lib == "/" || strings.ContainsAny(lib, ",\r\n\x00") {
				return fmt.Errorf("%s: invalid authorized library path", alias)
			}
		}
		ids[t.ID] = true
		if t.Local == (t.SSH != "") || (!t.Local && !namePattern.MatchString(t.SSH)) {
			return fmt.Errorf("%s: specify either local: true or a trusted ssh target", alias)
		}
		if t.ManagedKey {
			if c.WorkspaceID == "" || t.Local || t.Account == "" {
				return errors.New("专用密钥需要绑定工作区和远端账号")
			}
			home, err := os.UserHomeDir()
			if err != nil {
				return err
			}
			path := keyPath(home, c.WorkspaceID, t)
			if _, err = os.Lstat(path); err == nil {
				t.keyFile = path
			} else if !errors.Is(err, os.ErrNotExist) {
				return err
			}
			c.Nodes[alias] = t
		}
		if t.Account != "" && !namePattern.MatchString(t.Account) {
			return fmt.Errorf("%s: invalid expected account", alias)
		}
		origins := map[string]bool{}
		for _, o := range t.Origins {
			key := o.Kind + "\x00" + o.Path
			if origins[key] {
				return fmt.Errorf("%s: duplicate origin %q", alias, o.Path)
			}
			origins[key] = true
			if (o.Kind != "environment" && o.Kind != "dataset" && o.Kind != "input" && o.Kind != "output") ||
				(o.Kind == "environment" && o.Name == "") || !filepath.IsAbs(o.Path) || o.Path == "/" || filepath.Clean(o.Path) != o.Path ||
				!filepath.IsAbs(o.Mount) || filepath.Clean(o.Mount) != o.Mount || !strings.HasPrefix(o.Path, strings.TrimSuffix(o.Mount, "/")+"/") ||
				strings.ContainsAny(o.Path, "\x00\r\n\t") || strings.Contains(o.Path+"/", "/.labherd/") {
				return fmt.Errorf("%s: invalid read-only origin %q", alias, o.Path)
			}
		}
		seen := map[string]bool{}
		for i := range t.Storage {
			r := &t.Storage[i]
			if !filepath.IsAbs(r.Mount) || filepath.Clean(r.Mount) != r.Mount ||
				!filepath.IsAbs(r.Path) || filepath.Clean(r.Path) != r.Path || seen[r.Path] ||
				r.Path == r.Mount || !strings.HasPrefix(r.Path, strings.TrimSuffix(r.Mount, "/")+"/") ||
				strings.ContainsAny(r.Path, "\x00\r\n\t") {
				return fmt.Errorf("%s: expected a unique absolute path under mount %q", alias, r.Mount)
			}
			for _, o := range t.Origins {
				if strings.HasPrefix(r.Path+"/", o.Path+"/") || strings.HasPrefix(o.Path+"/", r.Path+"/.labherd/") {
					return fmt.Errorf("%s: origin overlaps managed storage %q", alias, r.Path)
				}
			}
			seen[r.Path] = true
			if r.OwnerID == "" {
				r.OwnerID = c.identity().ID
			} else if !namePattern.MatchString(r.OwnerID) {
				return fmt.Errorf("%s: invalid owner_id", alias)
			}
			if r.Reserve != "" {
				n, err := parseSize(r.Reserve)
				if err != nil {
					return fmt.Errorf("%s: reserve: %w", alias, err)
				}
				r.ReserveBytes = n
			}
			if r.MaxWrite != "" {
				n, err := parseSize(r.MaxWrite)
				if err != nil {
					return fmt.Errorf("%s: max_write: %w", alias, err)
				}
				r.MaxWriteBytes = &n
			}
			if r.Uses != nil && len(r.Uses) == 0 {
				return fmt.Errorf("%s: uses cannot be empty", alias)
			}
			uses := map[string]bool{}
			for _, use := range r.Uses {
				if !validPurpose(use) || uses[use] {
					return fmt.Errorf("%s: unknown or duplicate storage purpose %q", alias, use)
				}
				uses[use] = true
			}
		}
	}
	return nil
}
