package providerrt

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// 机器不见了时的原因（`<JobErrorCode>: <原因>: <说明>` 的第二段），客户端按它显示一句话；取值见 docs/protocol.md。
const (
	// 暂时查不到
	reasonRuntimeDown      = "runtime_unreachable"   // 容器运行时没有应答
	reasonStatusTimeout    = "status_timeout"        // 查询状态超时
	reasonStoreMismatch    = "store_mismatch"        // 数据目录不是这台 orb 上次所在的那个
	reasonStoreUnverified  = "store_unverified"      // 旧版 Docker 的 ID 不随数据目录变，也没有别的 orb 可以佐证
	reasonNotRecorded      = "not_recorded"          // 这个 provider 没有这台 orb 的记录
	reasonFilesRemain      = "files_remain"          // Docker 说没有这个容器，但它的文件还在
	reasonRemoving         = "removing"              // Docker 正在删除它
	reasonRescuing         = "rescuing"              // 正在从损坏的容器里救出文件
	reasonRescueNoSpace    = "rescue_no_space"       // 磁盘放不下救出来的文件
	reasonStateUnreadable  = "state_unreadable"      // provider 自己的记录读不出来
	reasonMissing          = "missing"               // 确认不在了
	reasonMissingUnchecked = "missing_files_unknown" // 确认不在了，但没有权限检查是否有残留文件
	reasonDeadEmpty        = "dead_empty"            // 容器已损坏，里面的文件已经没了
	reasonDeadUnreadable   = "dead_unreadable"       // 容器已损坏，文件取不出来；容器保留着
	reasonDiskOnly         = "disk_only"             // 磁盘文件还在，但缺了启动它需要的信息
)

// machineError 是「机器不见了」的结论，文本以 apigen.JobErrorCode 开头。
type machineError struct {
	code   apigen.JobErrorCode
	reason string
	detail string
}

func (e *machineError) Error() string { return string(e.code) + ": " + e.reason + ": " + e.detail }

func unavailable(reason, format string, a ...any) error {
	return &machineError{code: apigen.OrbUnavailable, reason: reason, detail: fmt.Sprintf(format, a...)}
}

func lost(reason, format string, a ...any) error {
	return &machineError{code: apigen.OrbLost, reason: reason, detail: fmt.Sprintf(format, a...)}
}

// orbRecord 是 provider 记下的一台 orb：它上次在哪个数据目录、是哪个容器。
type orbRecord struct {
	Store     string `json:"store"`
	Container string `json:"container,omitempty"`
	// Rescue 是抢救之后保留着的原容器；Purge 是新容器第一次启动时要删掉的文件。
	Rescue *apigen.JobRescue `json:"rescue,omitempty"`
	Purge  []string          `json:"purge,omitempty"`
}

// orbLedger 记着这个 provider 建过哪些 orb，每台一个文件。机器查不到时，有记录、数据目录又对得上，才能说它真的不在了。
// dir 为空时没有记录。
type orbLedger struct{ dir string }

const ledgerSince = ".since"

func (l orbLedger) path(orbID string) string { return filepath.Join(l.dir, orbID+".json") }

func (l orbLedger) load(orbID string) (orbRecord, bool, error) {
	var r orbRecord
	if l.dir == "" {
		return r, false, nil
	}
	ok, err := readJSONFile(l.path(orbID), &r)
	return r, ok, err
}

// save 写入记录；内容没变就不写。
func (l orbLedger) save(orbID string, r orbRecord) error {
	if l.dir == "" {
		return nil
	}
	if cur, ok, err := l.load(orbID); err == nil && ok && reflect.DeepEqual(cur, r) {
		return nil
	}
	if err := os.MkdirAll(l.dir, 0o700); err != nil {
		return err
	}
	return writeJSONFile(l.path(orbID), r)
}

func (l orbLedger) drop(orbID string) error {
	if l.dir == "" {
		return nil
	}
	return removeIfExists(l.path(orbID))
}

// begin 在现有 orb 都补记过之后调用一次：从此新建的 orb 一定有记录。
func (l orbLedger) begin(now time.Time) error {
	if l.dir == "" {
		return nil
	}
	if err := os.MkdirAll(l.dir, 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(l.dir, ledgerSince), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = f.WriteString(now.UTC().Format(time.RFC3339Nano) + "\n")
	return errors.Join(err, f.Close())
}

// mustExist 报告这次 spawn 能不能新建机器。新版控制面直接给出；旧版控制面不给，按自己的记录判断：建成过的不能新建；
// 开始记录之后才创建、又没记过的是首次创建；开始记录之前创建的说不准，不新建。
func (l orbLedger) mustExist(orbID string, p *apigen.JobSpawnParams) (bool, error) {
	if p.MustExist != nil {
		return *p.MustExist, nil
	}
	if l.dir == "" {
		return false, nil
	}
	rec, ok, err := l.load(orbID)
	if err != nil {
		return true, err
	}
	if ok {
		return rec.Container != "", nil // 没有容器 id：正在新建，或上次没建成
	}
	b, err := os.ReadFile(filepath.Join(l.dir, ledgerSince))
	if errors.Is(err, fs.ErrNotExist) {
		return true, nil
	}
	if err != nil {
		return true, err
	}
	since, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(string(b)))
	if err != nil {
		return true, err
	}
	id, err := ulid.ParseStrict(strings.ToUpper(strings.TrimPrefix(orbID, "orb-")))
	if err != nil {
		return false, nil // 不是控制面生成的编号，看不出创建时间
	}
	return ulid.Time(id.Time()).Before(since.Truncate(time.Millisecond)), nil
}
