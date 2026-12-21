package cli

import (
	"testing"
)

func TestConfig_PersonalIdentity(t *testing.T) {
	for _, user := range []string{"{id: a}", "{role: viewer}", "{id: a, role: admin}", "{id: a, role: operator}", "{id: a, role: unknown}"} {
		if _, err := readConfig(writeConfig(t, "user: "+user)); err == nil {
			t.Fatal(user)
		}
	}
	cfg, err := readConfig(writeConfig(t, "user: {id: researcher, role: user}\nnodes: {a: {id: work, ssh: alice@gpu, account: alice, storage: [{mount: /data, path: /data/jobs}]}}"))
	if err != nil || cfg.Nodes["a"].Storage[0].OwnerID != "researcher" || cfg.Nodes["a"].Account != "alice" {
		t.Fatalf("%+v %v", cfg, err)
	}
	if (personalPolicy{}).authorize(cfg.identity(), "unknown", resource{NodeID: "work", OwnerID: "researcher"}) == nil {
		t.Fatal("unexpected permission")
	}
}
