package workspace

import (
	"strings"
	"testing"
)

func TestAdmin_BadConfig(t *testing.T) {
	t.Parallel()
	if _, err := Open("postgres://secret@%"); err == nil || strings.Contains(err.Error(), "secret") {
		t.Fatal("invalid configuration accepted or leaked")
	}
	s := &Store{}
	for _, item := range []struct{ user, role, password string }{
		{"demo", "admin", "long-enough-password"},
		{"demo", "user", "short"},
		{"demo", "user", strings.Repeat("x", 73)},
		{"demo", "user", "multiple\nlines"},
		{"", "user", "long-enough-password"},
	} {
		if err := s.Admin(t.Context(), "create-user", item.user, item.role, strings.NewReader(item.password)); err == nil {
			t.Fatal("invalid account accepted")
		}
	}
}
