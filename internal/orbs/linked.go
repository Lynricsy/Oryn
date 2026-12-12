package orbs

// LinkedMount 是要挂到一台 orb 上的一个关联仓库（M53）：关联项目与它在 ~/workspace/linked/ 下的目录名。
type LinkedMount struct {
	ProjectID string
	MountName string
}
