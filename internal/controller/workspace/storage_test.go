package workspace

import (
	"errors"
	"testing"

	"github.com/forlwow/labherd/internal/runner"
)

func TestStorageView_ChangedAuthorization(t *testing.T) {
	t.Parallel()
	asset := runner.Asset{ID: "data", Kind: "dataset"}
	source := runner.Location{Asset: asset, Node: "train", Mount: "/disk", Root: "/disk/jobs", Copy: "copy"}
	root := runner.Directory{Path: source.Root, Mount: source.Mount}
	worker := &runner.Registration{Nodes: []runner.Node{{ID: source.Node, Storage: []runner.Directory{root}}}}
	v := &storageView{Runner: worker, Assets: []*item{{Asset: asset}}, Locations: []observation{{ID: "id", Location: source}}}
	req := storageRequest{Action: "clean", ID: "id"}
	_, preview, err := v.plan(req, "user", "runner")
	if err != nil || preview == nil {
		t.Fatalf("expected a preview, got %v", err)
	}
	req.Confirm = preview.Confirm
	for _, dir := range []runner.Directory{
		{Path: root.Path, Mount: "/"},
		{Path: root.Path, Mount: root.Mount, Uses: []string{"code"}},
		{Path: "/disk/other", Mount: root.Mount},
	} {
		worker.Nodes[0].Storage[0] = dir
		if _, _, err := v.plan(req, "user", "runner"); !errors.Is(err, errPreview) {
			t.Fatalf("accepted a stale source %#v, error %v", dir, err)
		}
	}
}
