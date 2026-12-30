package workspace

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestHandler_MonitorOnly(t *testing.T) {
	t.Parallel()
	h := Handler(nil, slog.New(slog.DiscardHandler), nil)
	for _, endpoint := range []string{"session", "register", "password", "accounts", "users", "projects", "environments", "datasets", "login", "logout", "runner/register", "runner/poll", "preparations", "targets", "runner/runs", "runs", "runs/preview"} {
		w := httptest.NewRecorder()
		method := http.MethodGet
		if endpoint == "login" || endpoint == "logout" || endpoint == "register" || endpoint == "password" {
			method = http.MethodPost
		}
		h.ServeHTTP(w, httptest.NewRequest(method, Prefix+endpoint, nil))
		if endpoint == "session" {
			var view sessionView
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &view) != nil || view.Enabled || view.User != nil {
				t.Fatal(w.Body)
			}
		} else if w.Code != http.StatusServiceUnavailable {
			t.Fatal(endpoint, w.Code)
		}
		if w.Header().Get("Cache-Control") != "no-store" || len(w.Result().Cookies()) != 0 {
			t.Fatal(w.Header())
		}
	}
}

func TestHandler_RejectsUnsafeRequests(t *testing.T) {
	t.Parallel()
	h := Handler(&Store{}, slog.New(slog.DiscardHandler), nil)
	for _, tc := range []struct {
		path, origin, marker, content, data string
		want                                int
	}{
		{"login", "http://untrusted.invalid", "workspace", "application/json", "{}", 403},
		{"login", "", "", "application/json", "{}", 403},
		{"login", "", "workspace", "application/x-www-form-urlencoded", "", 415},
		{"login", "", "workspace", "application/json", `{"username":"test","role":"user"}`, 400},
		{"login", "", "workspace", "application/json", `{"username":"test","password":"  "}`, 400},
		{"login", "", "workspace", "application/json", `{"username":"test","password":"` + strings.Repeat("密", 24) + `x"}`, 400},
		{"login", "", "workspace", "application/json", `{}{}`, 400},
		{"login", "", "workspace", "application/json", strings.Repeat(" ", 17000) + "{}", 400},
		{"logout", "http://example.com:99", "workspace", "application/json", "{}", 403},
		{"projects", "http://example.com", "workspace", "application/json", "{}", 401},
		{"datasets", "http://example.com", "workspace", "application/json", "{}", 401},
		{"environments", "http://example.com", "workspace", "application/json", "{}", 401},
		{"datasets", "http://other.invalid", "workspace", "application/json", "{}", 403},
	} {
		r := httptest.NewRequest(http.MethodPost, "http://example.com"+Prefix+tc.path, strings.NewReader(tc.data))
		r.Header.Set("Origin", tc.origin)
		r.Header.Set("X-LabHerd-Request", tc.marker)
		r.Header.Set("Content-Type", tc.content)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Errorf("%s %s: got %d, want %d", tc.path, tc.origin, w.Code, tc.want)
		}
	}
}

func TestLoginLimit(t *testing.T) {
	t.Parallel()
	h := new(handler)
	now := time.Now()
	for range 10 {
		if !h.allowLogin("127.0.0.1:1", now) {
			t.Fatal("unexpected limit")
		}
	}
	if h.allowLogin("127.0.0.1:2", now) || !h.allowLogin("127.0.0.2:2", now) ||
		!h.allowLogin("127.0.0.1:2", now.Add(time.Minute)) {
		t.Fatal("incorrect IP window")
	}
}

func TestSessionCookie(t *testing.T) {
	t.Parallel()
	for _, scheme := range []string{"http", "https"} {
		r := httptest.NewRequest(http.MethodGet, scheme+"://example.com/", nil)
		w := httptest.NewRecorder()
		value := strings.Repeat("x", 43)
		setCookie(w, r, value, 12*time.Hour)
		c := w.Result().Cookies()[0]
		if !c.HttpOnly || c.Secure != (scheme == "https") || c.SameSite != http.SameSiteStrictMode ||
			c.Path != Prefix || c.MaxAge != 43200 || c.Domain != "" {
			t.Fatal(c)
		}
		r.AddCookie(c)
		if sessionToken(r) != value {
			t.Fatal("missing session")
		}
		r.AddCookie(c)
		if sessionToken(r) != "" {
			t.Fatal("duplicate credentials accepted")
		}
		w = httptest.NewRecorder()
		setCookie(w, r, value, 0)
		c = w.Result().Cookies()[0]
		if c.MaxAge != 0 || !c.Expires.After(time.Now().AddDate(10, 0, 0)) || !c.HttpOnly ||
			c.Secure != (scheme == "https") || c.SameSite != http.SameSiteStrictMode || c.Path != Prefix {
			t.Fatalf("missing persistent cookie: %v", c)
		}
		w = httptest.NewRecorder()
		setCookie(w, r, "", 0)
		if c := w.Result().Cookies()[0]; c.MaxAge >= 0 || c.Value != "" || c.Path != Prefix {
			t.Fatal("logout did not clear cookie")
		}
	}
}

func TestOpen_OptionalExpiry(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		session, preview         string
		wantSession, wantPreview time.Duration
	}{
		{"", "", 0, 0},
		{"0", "0s", 0, 0},
		{"12h", "0", 12 * time.Hour, 0},
		{"", "30m", 0, 30 * time.Minute},
		{"45s", "1h", 45 * time.Second, time.Hour},
	} {
		s, err := Open("postgres://localhost/example", tc.session, tc.preview)
		if err != nil {
			t.Fatal(err)
		}
		s.Close()
		if s.sessionTTL != tc.wantSession || s.previewTTL != tc.wantPreview {
			t.Fatalf("unexpected limits for %+v", tc)
		}
	}
	for _, value := range []string{"-1s", "100ms", "1.5s", "24", "oops"} {
		if _, err := Open("postgres://localhost/example", value, ""); err == nil || !strings.Contains(err.Error(), "LABHERD_SESSION_TTL") {
			t.Fatalf("accepted session limit %q", value)
		}
		if _, err := Open("postgres://localhost/example", "", value); err == nil || !strings.Contains(err.Error(), "LABHERD_PREVIEW_TTL") {
			t.Fatalf("accepted preview limit %q", value)
		}
	}
}

func TestProjectValidation(t *testing.T) {
	t.Parallel()
	p := projectInput{Name: " alpha ", SourcePath: "/data/代码", Command: "python train.py"}
	if p.validate() != "" || p.Name != "alpha" {
		t.Fatal(p)
	}
	for _, bad := range []string{"../src", "/", "/dir/../x", "/src//file", "/src\nfile"} {
		p.DatasetPath = bad
		if p.validate() == "" {
			t.Fatal(bad)
		}
	}
}

func TestAdmin_BadConfig(t *testing.T) {
	t.Parallel()
	if _, err := Open("postgres://secret@%", "", ""); err == nil || strings.Contains(err.Error(), "secret") {
		t.Fatal("invalid configuration accepted or leaked")
	}
	s := &Store{}
	for _, item := range []struct{ user, role, password string }{
		{"demo", "admin", "long-enough-password"},
		{"demo", "user", ""},
		{"demo", "user", " \t\r\n"},
		{"demo", "user", "a\x00b"},
		{"demo", "user", strings.Repeat("x", 73)},
		{"demo", "user", strings.Repeat("密", 24) + "x\n"},
		{"demo", "user", "multiple\nlines"},
		{"", "user", "long-enough-password"},
	} {
		if err := s.Admin(t.Context(), "create-user", item.user, item.role, strings.NewReader(item.password)); err == nil {
			t.Fatal("invalid account accepted")
		}
	}
}

func TestResourceValidation(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		kind  resourceKind
		input resourceInput
		valid bool
	}{
		{environments, resourceInput{Name: "  vision  "}, true},
		{environments, resourceInput{Name: " "}, false},
		{environments, resourceInput{Name: "vision", Path: "/images"}, false},
		{environments, resourceInput{Name: strings.Repeat("a", 129)}, false},
		{datasets, resourceInput{Name: "images", Path: "/数据/标注"}, true},
		{datasets, resourceInput{Name: "images"}, false},
		{datasets, resourceInput{Name: "images", Path: "/"}, false},
		{datasets, resourceInput{Name: "images", Path: "/data/../images"}, false},
		{datasets, resourceInput{Name: "images", Path: "/images", Description: "bad\nvalue"}, false},
	} {
		if got := tc.input.validate(tc.kind); (got == "") != tc.valid {
			t.Errorf("%s %+v: %q", tc.kind, tc.input, got)
		}
	}
}

func TestProjectValidation_ResourceLinks(t *testing.T) {
	t.Parallel()
	id := "42206972-b84f-4adb-9221-3e74c0cee904"
	empty, bad := "", "wrong"
	p := projectInput{Name: "train", SourcePath: "/repo", EnvironmentID: &id, DatasetID: &id}
	if msg := p.validate(); msg != "" {
		t.Fatal(msg)
	}
	p.DatasetID = &bad
	if p.validate() == "" {
		t.Error("accepted invalid id")
	}
	p.DatasetID = &empty
	p.Environment = "override"
	if p.validate() == "" {
		t.Error("accepted two environment sources")
	}
	p.EnvironmentID = &empty
	if msg := p.validate(); msg != "" {
		t.Fatal(msg)
	}
}

func TestPathConflict(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		data, output string
		want         error
	}{
		{"", "", nil},
		{"/data/train/data", "/data/train/out", nil},
		{"/data/train/data", "/data/train/data2", nil},
		{"/data/训练", "/data/tr", nil},
		{"", "/data/train", errOutputSource},
		{"", "/data", errOutputSource},
		{"/data/train", "", errDataSource},
		{"/data", "", errDataSource},
		{"/images", "/images", errDataOutput},
		{"/images", "/images/tmp", errDataOutput},
		{"/images/%_data", "/images", errDataOutput},
	} {
		if got := pathConflict("/data/train", tc.data, tc.output); !errors.Is(got, tc.want) {
			t.Errorf("dataset %q, output %q: got %v, want %v", tc.data, tc.output, got, tc.want)
		}
	}
}
