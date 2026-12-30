package cli

import "fmt"

// principal 是个人配置中的逻辑身份，不能作为服务端凭据。
type principal struct {
	ID   string `yaml:"id" json:"id"`
	Role string `yaml:"role" json:"role"`
}

const (
	roleViewer = "viewer"
	roleUser   = "user"
)

func (c config) identity() principal {
	if c.User == nil {
		if c.WorkspaceID != "" {
			return principal{ID: c.WorkspaceID, Role: roleUser}
		}
		// 旧配置只在当前人的配置范围内使用。不能把这个占位值当作全局用户 ID。
		return principal{ID: "personal", Role: roleUser}
	}
	return *c.User
}

type action string

const (
	listNodes     action = "nodes.list"
	probeNode     action = "node.probe"
	testGPU       action = "gpu.test"
	checkStorage  action = "storage.check"
	testWrite     action = "storage.write_test"
	syncCode      action = "code.sync"
	runExperiment action = "experiment.run"
	manageReplica action = "storage.manage"
)

type resource struct {
	NodeID  string
	OwnerID string
	Path    string
	Mount   string
}

// 后续执行端可以按已认证的主体和资源归属独立授权。
type authorizer interface {
	authorize(principal, action, resource) error
}

type personalPolicy struct{}

func (personalPolicy) authorize(user principal, op action, r resource) error {
	if user.ID != "" {
		switch op {
		case listNodes:
			if user.Role == roleUser || user.Role == roleViewer {
				return nil
			}
		case probeNode, testGPU:
			if user.Role == roleUser && r.NodeID != "" && r.OwnerID == user.ID {
				return nil
			}
		case checkStorage, testWrite, syncCode, manageReplica, runExperiment:
			if user.Role == roleUser && r.NodeID != "" && r.OwnerID == user.ID && r.Path != "" {
				return nil
			}
		}
	}
	return fmt.Errorf("permission denied for %s", op)
}

func authorizeProbe(policy authorizer, user principal, t target, o options) error {
	node := resource{NodeID: t.ID, OwnerID: user.ID}
	if err := policy.authorize(user, probeNode, node); err != nil {
		return err
	}
	if o.image != "" {
		if err := policy.authorize(user, testGPU, node); err != nil {
			return err
		}
	}
	for _, dir := range t.Storage {
		r := dir.resource(t.ID)
		if err := policy.authorize(user, checkStorage, r); err != nil {
			return err
		}
		if o.write {
			if err := policy.authorize(user, testWrite, r); err != nil {
				return err
			}
		}
	}
	return nil
}
