package workspace

import (
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/forlwow/labherd/internal/runner"
)

func TestValidFileRequest_BoundedAndScoped(t *testing.T) {
	t.Parallel()
	for _, r := range []runner.FileRequest{
		{Action: "read", Path: "train.log", Area: "logs", Tail: 10000, Limit: 256 << 10},
		{Action: "files", Path: "steps/120", Limit: 200, Cursor: "page"},
		{Action: "stat"},
		{Action: "pull", Overwrite: true},
		{Action: "clean"},
	} {
		if !validFileRequest(r) {
			t.Errorf("rejected %+v", r)
		}
	}
	for _, r := range []runner.FileRequest{
		{Action: "read", Path: "/etc/passwd"},
		{Action: "read", Path: "a/../b"},
		{Action: "read", Path: "a", Offset: 1, Tail: 1},
		{Action: "read", Path: "a", Limit: 256<<10 + 1},
		{Action: "read", Path: "a", Offset: -1},
		{Action: "read", Path: "a", Area: "work"},
		{Action: "files", Limit: 201},
		{Action: "stat", Cursor: "x"},
		{Action: "clean", Area: "logs"},
		{Action: "clean", Path: "tmp"},
		{Action: "clean", Overwrite: true},
		{Action: "pull", Version: "bypass"},
		{Action: "pull", Path: "file\n"},
	} {
		if validFileRequest(r) {
			t.Errorf("accepted %+v", r)
		}
	}
}

func TestReadQueue_LeaseAndCache(t *testing.T) {
	t.Parallel()
	var q readQueue
	req := runner.FileRequest{Action: "files"}
	for range maxPendingReads {
		if _, err := q.enqueue("owner", "lease", runner.Run{}, req); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := q.enqueue("owner", "lease", runner.Run{}, req); !errors.Is(err, errResultBusy) {
		t.Fatal("unbounded pending reads")
	}
	p := runner.ResultPoll{ReadSlots: 1}
	first := q.poll("owner", "lease", p)[0]
	if first.Run == nil || q.poll("owner", "lease", p)[0].ID != first.ID {
		t.Fatal("lost reply was not reissued")
	}
	if _, ok := q.get("other", first.ID); ok || len(q.poll("other", "lease", p)) != 0 {
		t.Fatal("disclosed a different owner's read")
	}
	p.Active = []string{first.ID}
	if q.poll("owner", "lease", p)[0].ID == first.ID {
		t.Fatal("duplicated active read")
	}
	if len(q.poll("owner", "replacement", p)) != 0 {
		t.Fatal("reassigned a read across leases")
	}
	if got, ok := q.get("owner", first.ID); !ok || got.State != "failed" || got.Run != nil {
		t.Fatal("failed to invalidate and release the previous claim")
	}
	q.prune(time.Now().Add(2 * time.Minute))
	if _, ok := q.get("owner", first.ID); ok {
		t.Fatal("retained a stale response")
	}
}

func TestValidResultPoll_RejectsOversizedResponses(t *testing.T) {
	t.Parallel()
	const id = "410166b8-4928-4623-9df8-9dd2e46c713b"
	for _, f := range []runner.FileResult{
		{Data: make([]byte, 256<<10+1)},
		{Entries: make([]runner.FileEntry, 201)},
		{Entry: &runner.FileEntry{Kind: "file", Name: strings.Repeat("x", 1025)}},
	} {
		u := runner.ResultUpdate{ID: id, State: "done", Result: &f}
		if validResultPoll(runner.ResultPoll{Updates: []runner.ResultUpdate{u}}) {
			t.Fatal("accepted oversized response")
		}
	}
}

func TestHistoryQuery_FilterBounds(t *testing.T) {
	t.Parallel()
	for _, q := range []string{
		"limit=0", "limit=101", "offset=-1", "state=ready", "since=yesterday", "project_id=any",
		"since=2026-04-03T00:00:00Z&before=2026-04-02T00:00:00Z",
	} {
		query, err := url.ParseQuery("history=1&" + q)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := historyQuery(query); ok {
			t.Errorf("accepted %s", q)
		}
	}
}
