package cli

import (
	"strings"
	"testing"

	"github.com/forlwow/labherd/internal/runner"
)

func TestProgressWriter_Fragments(t *testing.T) {
	var values []runner.Progress
	w := progressWriter{report: func(p runner.Progress) { values = append(values, p) }}
	for _, s := range []string{
		"SSH failed\nLH-PROGRESS {\"stage\":", "\"inspect\"}\nLH-PROGRESS {\"stage\":\"scan\"}" + strings.Repeat(" ", 600) + "\n",
		"LH-PROGRESS {}\nLH-PROGRESS {\"stage\":\"transfer\",\"bytes\":2,\"total_bytes\":1}\n",
		"LH-PROGRESS {\"stage\":\"verify\"}\n",
	} {
		if n, err := w.Write([]byte(s)); err != nil || n != len(s) {
			t.Fatalf("partial write: %d, %v", n, err)
		}
	}
	if len(values) != 2 || values[0].Stage != "inspect" || values[1].Stage != "verify" {
		t.Fatalf("unexpected progress: %+v", values)
	}
}
