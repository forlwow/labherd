package cli

import (
	"bytes"
	"encoding/json"

	"github.com/forlwow/labherd/internal/runner"
)

// Drain helper stderr without forwarding diagnostics, paths or arbitrary text.
// Writes can span lines or split a UTF-8 or JSON token at any byte.
type progressWriter struct {
	report func(runner.Progress)
	line   []byte
}

func (w *progressWriter) Write(data []byte) (int, error) {
	const limit = 512
	for _, b := range data {
		if b != '\n' {
			if len(w.line) < limit {
				w.line = append(w.line, b)
			}
			continue
		}
		raw, ok := bytes.CutPrefix(w.line, []byte("LH-PROGRESS "))
		var p runner.Progress
		if ok && len(w.line) < limit && w.report != nil && json.Unmarshal(raw, &p) == nil && p.Valid() {
			w.report(p)
		}
		w.line = w.line[:0]
	}
	return len(data), nil
}
