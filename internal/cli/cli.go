// Package cli 提供个人资源查询与执行条件诊断，监控接口只用于读取快照。
package cli

type options struct {
	storage, purpose, image string
	write                   bool
}
