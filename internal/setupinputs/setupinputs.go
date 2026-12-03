// Package setupinputs 是决定 setup 产物的仓库内文件清单（S-P2-1、M35）：orbd 用它摘要工作区，判断 repo.update
// 前后是否需要从基础镜像开新血统；控制面用它比较两个基线提交，判断快照能否增量复用。两边必须是同一份，所以单独成包、零依赖。
package setupinputs

// Files 是决定 setup 产物的仓库内文件（相对仓库根）：orbd 摘要工作区、控制面比较基线都用这一份。
var Files = []string{".oryn/setup", ".agents/setup", ".oryn/services.yaml", ".amp/services.yaml"}
