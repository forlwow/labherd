package cli

import (
	"context"
	"errors"
	"slices"
)

// budget 由可信的配额与预约记录提供。未查询到配额与剩余配额为零要分别处理。
type budget struct {
	QuotaRemaining *uint64 `json:"quota_remaining_bytes,omitempty"`
	Committed      uint64  `json:"committed_bytes,omitempty"`
	Unavailable    bool    `json:"unavailable,omitempty"`
}

type budgetReader interface {
	budgetFor(context.Context, resource) (budget, error)
}

type policies struct {
	authorizer
	budgets budgetReader
}

func (r root) resource(nodeID string) resource {
	return resource{NodeID: nodeID, OwnerID: r.OwnerID, Mount: r.Mount, Path: r.Path}
}

func validPurpose(p string) bool {
	switch p {
	case "code", "dataset", "environment", "cache", "output":
		return true
	}
	return false
}

func (p policies) prepare(ctx context.Context, user principal, t target, o options) (target, error) {
	candidates := t.Storage
	t.Storage = nil
	for _, r := range candidates {
		if o.storage != "" && r.Path != o.storage {
			continue
		}
		if o.purpose != "" && len(r.Uses) != 0 && !slices.Contains(r.Uses, o.purpose) {
			continue
		}
		t.Storage = append(t.Storage, r)
	}
	if (o.storage != "" || o.purpose != "") && len(t.Storage) == 0 {
		return t, errors.New("未登记符合指定目录和用途的存储位置")
	}
	if err := authorizeProbe(p.authorizer, user, t, o); err != nil {
		return t, err
	}
	if p.budgets != nil {
		for i := range t.Storage {
			r := &t.Storage[i]
			b, err := p.budgets.budgetFor(ctx, r.resource(t.ID))
			if err != nil {
				b = budget{Unavailable: true}
			}
			r.Budget = b
		}
	}
	return t, ctx.Err()
}
