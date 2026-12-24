package providerrt

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"path"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"golang.org/x/sys/unix"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// 损坏（dead）的容器启动不了，也不能 commit，但文件通常还读得出来。抢救：用同一个镜像另建一个容器，把两边的文件逐个比对，
// 补齐不同的、删掉多出来的，再完整核对一遍，通过后才换上名字。原容器改名保留 rescueKeep。
//
// 做到一半停下（provider 重启、磁盘不够）时，新容器仍叫 <orb>-rescue，没有人会用它；下次接着比对，已经一样的不再写。

const (
	// rescueKeep 是原容器在抢救成功之后保留的时长。
	rescueKeep = 7 * 24 * time.Hour
	// rescueWait 是一次任务等抢救多久：小的环境一次就能完成，大的在后台继续，任务先以「正在抢救」返回。
	rescueWait = 20 * time.Second
	// rescueMinFree 是控制面没有给出留空要求时，磁盘至少留出的空间。
	rescueMinFree = int64(2) << 30

	rescueSuffix   = "-rescue"
	deadInfix      = "-dead-"
	labelRescuedOf = "oryn-rescued-from"
)

func isRescueName(name string) bool {
	return strings.HasSuffix(name, rescueSuffix) || strings.Contains(name, deadInfix)
}

type rescueOp struct {
	cancel context.CancelFunc
	done   chan struct{}
	err    error
	purge  []string // 镜像里有、原容器里已经删掉的
	copied atomic.Int64
	total  atomic.Int64
}

// rescue 从 orb 名下损坏的容器里救出文件。完成后 orb 名下是新容器（可能还没启动）。调用方持有 lockOrb。
func (d *Docker) rescue(ctx context.Context, j Job, out io.Writer) error {
	if d.ledger.dir == "" {
		return unavailable(reasonStateUnreadable, "container %s is damaged, and this provider has no state directory to keep track of a rescue", j.OrbID)
	}
	dead, err := d.containerID(ctx, j.OrbID, out)
	if err != nil {
		return err
	}
	d.rescueMu.Lock()
	op := d.rescues[j.OrbID]
	if op == nil {
		bg, cancel := context.WithCancel(context.Background())
		op = &rescueOp{cancel: cancel, done: make(chan struct{})}
		if d.rescues == nil {
			d.rescues, d.rescueSem = map[string]*rescueOp{}, make(chan struct{}, 1)
		}
		d.rescues[j.OrbID] = op
		go func() {
			defer close(op.done)
			defer cancel()
			select {
			case d.rescueSem <- struct{}{}: // 一次只救一台：要读遍并可能写满一整份
				defer func() { <-d.rescueSem }()
			case <-bg.Done():
				op.err = bg.Err()
				return
			}
			slog.Info("开始从损坏的容器里救出文件", "orb", j.OrbID, "container", dead)
			op.err = d.checkEngine(bg, d.copyDead(bg, op, j, dead))
			slog.Info("抢救结束", "orb", j.OrbID, "container", dead, "bytes", op.copied.Load(), "err", op.err)
		}()
	}
	d.rescueMu.Unlock()
	select {
	case <-op.done:
	case <-ctx.Done():
	case <-time.After(rescueWait):
	}
	select {
	case <-op.done:
	default:
		return unavailable(reasonRescuing, "container %s is damaged; copying its files to a new one (%d of %d MiB written)", j.OrbID, op.copied.Load()>>20, op.total.Load()>>20)
	}
	d.rescueMu.Lock()
	delete(d.rescues, j.OrbID)
	d.rescueMu.Unlock()
	if op.err != nil {
		return op.err
	}
	return d.promoteRescue(ctx, j.OrbID, dead, op.purge, out)
}

// cancelRescue 停下进行中的抢救并等它退出（删除 orb 时）。
func (d *Docker) cancelRescue(orbID string) {
	d.rescueMu.Lock()
	op := d.rescues[orbID]
	delete(d.rescues, orbID)
	d.rescueMu.Unlock()
	if op != nil {
		op.cancel()
		<-op.done
	}
}

func deadName(orbID, cid string) string { return orbID + deadInfix + cid[:min(12, len(cid))] }

// promoteRescue 换名字：原容器让出 orb 的名字，新容器接上。先记下要删的文件与原容器的保留期；两次改名之间中断的，
// finishRescue 接着做第二次。
func (d *Docker) promoteRescue(ctx context.Context, orbID, dead string, purge []string, out io.Writer) error {
	cid, err := d.containerID(ctx, orbID+rescueSuffix, out)
	if err != nil {
		return err
	}
	e, err := d.engine(ctx)
	if err != nil {
		return err
	}
	rec := orbRecord{Store: e.id, Container: cid, Purge: purge,
		Rescue: &apigen.JobRescue{Container: deadName(orbID, dead), Until: apigen.TimestampMs(time.Now().Add(rescueKeep).UnixMilli())}}
	if err := d.ledger.save(orbID, rec); err != nil {
		return unavailable(reasonStateUnreadable, "%v", err)
	}
	if err := d.run(ctx, out, nil, "rename", dead, deadName(orbID, dead)); err != nil {
		return err
	}
	return d.run(ctx, out, nil, "rename", cid, orbID)
}

// finishRescue 接着做完中断在两次改名之间的抢救：orb 的名字空着，核对过的新容器还叫 <orb>-rescue。返回是否接上了。
func (d *Docker) finishRescue(ctx context.Context, orbID string, out io.Writer) (bool, error) {
	rec, ok, err := d.ledger.load(orbID)
	if err != nil {
		return false, unavailable(reasonStateUnreadable, "%v", err)
	}
	if !ok || rec.Rescue == nil {
		return false, nil
	}
	cid, err := d.containerID(ctx, orbID+rescueSuffix, out)
	if isNoSuch(err) || err == nil && cid != rec.Container {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, d.run(ctx, out, nil, "rename", cid, orbID)
}

// dropRescued 删除保留期已过的原容器。
func (d *Docker) dropRescued(ctx context.Context) {
	var stdout bytes.Buffer
	if err := d.exec(ctx, &stdout, io.Discard, nil, "ps", "-a", "--filter", "label=oryn-orb=1", "--format", "{{.Names}}"); err != nil {
		return
	}
	for name := range strings.FieldsSeq(stdout.String()) {
		orbID, _, ok := strings.Cut(name, deadInfix)
		if !ok {
			continue
		}
		unlock := d.lockOrb(orbID)
		rec, _, err := d.ledger.load(orbID)
		if err == nil && rec.Rescue != nil && rec.Rescue.Container == name && time.Now().UnixMilli() > int64(rec.Rescue.Until) && d.rescuedInUse(ctx, orbID, rec) {
			if err := d.exec(ctx, io.Discard, io.Discard, nil, "rm", "-f", name); err != nil {
				slog.Warn("删除抢救完的旧容器失败，下一轮再试", "container", name, "err", err)
			} else {
				rec.Rescue = nil
				_ = d.ledger.save(orbID, rec)
			}
		}
		unlock()
	}
}

// rescuedInUse 报告救出来的新容器确实接替了原容器：orb 名下就是它、没有损坏，并且启动过（镜像里多出来的文件已经删掉）。
// 抢救时有文件取不出来的根本不会换名，也就没有保留期，原容器一直留着。
func (d *Docker) rescuedInUse(ctx context.Context, orbID string, rec orbRecord) bool {
	var stdout bytes.Buffer
	if err := d.exec(ctx, &stdout, io.Discard, nil, "container", "inspect", "--format", "{{.Id}} {{.State.Status}} {{.State.StartedAt}}", orbID); err != nil {
		return false
	}
	f := strings.Fields(stdout.String())
	return len(f) == 3 && f[0] == rec.Container && f[1] != "dead" && f[1] != "removing" && !strings.HasPrefix(f[2], "0001-") && len(rec.Purge) == 0
}

// dropRescueContainers 删除 orb 的抢救用容器与保留的原容器（删除 orb 时）。
func (d *Docker) dropRescueContainers(ctx context.Context, orbID string, out io.Writer) error {
	var stdout bytes.Buffer
	if err := d.exec(ctx, &stdout, out, nil, "ps", "-a", "--filter", "name="+orbID, "--format", "{{.Names}}"); err != nil {
		return err
	}
	for name := range strings.FieldsSeq(stdout.String()) {
		if rest, ok := strings.CutPrefix(name, orbID); ok && (rest == rescueSuffix || strings.HasPrefix(rest, deadInfix)) {
			if err := d.run(ctx, out, nil, "rm", "-f", name); err != nil && !isNoSuch(err) {
				return err
			}
		}
	}
	return nil
}

// treeEntry 是一个文件的内容与属性；两边相等就不用再写。
type treeEntry struct {
	typ      byte
	mode     int64
	uid, gid int
	size     int64
	mtime    int64 // 目录不比较
	link     string
	sum      [sha256.Size]byte
}

// rescueSkip 是每个容器自己的文件，由 Docker 生成。
var rescueSkip = map[string]bool{"/": true, "/.dockerenv": true, "/etc/hosts": true, "/etc/hostname": true, "/etc/resolv.conf": true, "/sbin/docker-init": true, "/usr/bin/docker-init": true}

// eachFile 依次读出容器里的全部文件，跳过 rescueSkip、/dev 与挂载点里的内容。
func (d *Docker) eachFile(ctx context.Context, container string, mounts []string, fn func(name string, h *tar.Header, r io.Reader) error) error {
	s, err := d.execStream(ctx, "cp", "-a", container+":/", "-")
	if err != nil {
		return err
	}
	mounts = append([]string{"/dev"}, mounts...)
	tr := tar.NewReader(s)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return s.Wait()
		}
		if err != nil {
			return errors.Join(err, s.Wait())
		}
		name := path.Clean("/" + h.Name)
		if rescueSkip[name] || slices.ContainsFunc(mounts, func(m string) bool { return name == m || strings.HasPrefix(name, m+"/") }) {
			continue
		}
		if err := fn(name, h, tr); err != nil {
			_ = s.Close()
			return err
		}
	}
}

func (d *Docker) tree(ctx context.Context, container string, mounts []string) (map[string]treeEntry, error) {
	out := map[string]treeEntry{}
	err := d.eachFile(ctx, container, mounts, func(name string, h *tar.Header, r io.Reader) error {
		e := treeEntry{typ: h.Typeflag, mode: h.Mode, uid: h.Uid, gid: h.Gid, size: h.Size, link: h.Linkname}
		if h.Typeflag == tar.TypeReg {
			e.mtime = h.ModTime.Unix()
			sum := sha256.New()
			if _, err := io.Copy(sum, r); err != nil {
				return err
			}
			sum.Sum(e.sum[:0])
		}
		out[name] = e
		return nil
	})
	return out, err
}

func (d *Docker) mounts(ctx context.Context, container string) ([]string, error) {
	var stdout bytes.Buffer
	if err := d.exec(ctx, &stdout, io.Discard, nil, "container", "inspect", "--format", `{{range .Mounts}}{{.Destination}}{{"\n"}}{{end}}`, container); err != nil {
		return nil, err
	}
	return strings.Fields(stdout.String()), nil
}

func (d *Docker) copyDead(ctx context.Context, op *rescueOp, j Job, dead string) error {
	mounts, err := d.mounts(ctx, dead)
	if err != nil {
		return err
	}
	src, err := d.tree(ctx, dead, mounts)
	if err != nil {
		return d.rescueReadErr(ctx, j.OrbID, err)
	}
	// 就绪过的 orb 一定有 orbd 的状态或 setup 日志目录；都没有就是 Docker 已经删到一半，写过的东西没了
	_, state := src[path.Join(OrbHome, path.Dir(OrbTokenFile))]
	_, logs := src[path.Join(OrbHome, ".cache/oryn")]
	if !state && !logs {
		return lost(reasonDeadEmpty, "container %s is damaged and everything written to it is already gone", j.OrbID)
	}
	name := j.OrbID + rescueSuffix
	var stdout bytes.Buffer
	err = d.exec(ctx, &stdout, io.Discard, nil, "container", "inspect", "--format", `{{index .Config.Labels "`+labelRescuedOf+`"}}`, name)
	if err != nil && !isNoSuch(err) {
		return err
	}
	if from := strings.TrimSpace(stdout.String()); err != nil || from != dead {
		if err == nil {
			if err := d.exec(ctx, io.Discard, io.Discard, nil, "rm", "-f", name); err != nil {
				return err
			}
		}
		image, err := d.imageOf(ctx, dead)
		if err != nil {
			return lost(reasonDeadUnreadable, "container %s is damaged and the image it was created from is gone: %v", j.OrbID, err)
		}
		if err := d.create(ctx, j, createSpec{name: name, image: image, args: []string{"--label", labelRescuedOf + "=" + dead, "--volumes-from", dead}}, io.Discard); err != nil {
			return err
		}
	}
	minFree := rescueMinFree
	if p := j.Spawn.MinFreeBytes; p != nil {
		minFree = *p
	}
	// 第一轮补齐，之后只剩核对；第二轮仍不一致就不是写漏，而是读写本身有问题
	for pass := 0; ; pass++ {
		dst, err := d.tree(ctx, name, mounts)
		if err != nil {
			return err
		}
		todo, need := map[string]bool{}, int64(0)
		for p, e := range src {
			if dst[p] != e {
				todo[p] = true
				need += e.size
			}
		}
		var extra []string
		for p := range dst {
			if _, ok := src[p]; !ok {
				extra = append(extra, p)
			}
		}
		if len(todo) == 0 {
			op.purge = topmost(extra)
			return nil
		}
		if pass == 2 {
			return lost(reasonDeadUnreadable, "container %s is damaged and %d files could not be copied intact (%s); the damaged container was kept",
				j.OrbID, len(todo), strings.Join(slices.Sorted(maps.Keys(todo))[:min(5, len(todo))], ", "))
		}
		op.total.Store(op.copied.Load() + need)
		if free, ok := d.diskFree(); ok && free-need < minFree {
			return unavailable(reasonRescueNoSpace, "container %s is damaged; copying its files needs %d MiB, the disk has %d MiB free and must keep %d MiB", j.OrbID, need>>20, free>>20, minFree>>20)
		}
		if err := d.copyFiles(ctx, op, dead, name, mounts, todo, minFree); err != nil {
			return err
		}
	}
}

// rescueReadErr 归类读原容器的失败：dockerd 还在应答，就是文件本身读不出来。
func (d *Docker) rescueReadErr(ctx context.Context, orbID string, err error) error {
	if ctx.Err() != nil {
		return unavailable(reasonRescuing, "the copy was interrupted")
	}
	var me *machineError
	if cerr := d.checkEngine(ctx, err); errors.As(cerr, &me) {
		return cerr
	}
	return lost(reasonDeadUnreadable, "container %s is damaged and its files cannot be read; the damaged container was kept: %v", orbID, err)
}

// imageOf 返回能重建出同样底层文件的镜像：名字仍指向原来那份时用名字（之后据它认出是哪个快照），否则用镜像 id。
func (d *Docker) imageOf(ctx context.Context, container string) (string, error) {
	var stdout bytes.Buffer
	if err := d.exec(ctx, &stdout, io.Discard, nil, "container", "inspect", "--format", "{{.Config.Image}} {{.Image}}", container); err != nil {
		return "", err
	}
	ref, id, _ := strings.Cut(strings.TrimSpace(stdout.String()), " ")
	for _, image := range []string{ref, id} {
		var got bytes.Buffer
		if err := d.exec(ctx, &got, io.Discard, nil, "image", "inspect", "--format", "{{.Id}}", image); err == nil && strings.TrimSpace(got.String()) == id {
			return image, nil
		}
	}
	return "", fmt.Errorf("docker: 镜像 %s（%s）不在了", ref, id)
}

// diskFree 返回 Docker 数据目录所在磁盘的可用字节数；看不到那个目录时返回 false。
func (d *Docker) diskFree() (int64, bool) {
	var st unix.Statfs_t
	if err := unix.Statfs(d.diskPath(), &st); err != nil {
		return 0, false
	}
	return int64(st.Bavail) * int64(st.Bsize), true
}

// copyFiles 把 from 里 want 列出的文件写进 to（没启动的容器）。写的过程中磁盘低于留空要求就停下，已写的下次不用重写。
func (d *Docker) copyFiles(ctx context.Context, op *rescueOp, from, to string, mounts []string, want map[string]bool, minFree int64) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	pr, pw := io.Pipe()
	wrote := make(chan error, 1)
	go func() {
		// 不带 -a：对容器写入时，-a 会把所有者一律改成容器的运行用户，而不是照 tar 里写的
		err := d.execIn(ctx, pr, io.Discard, io.Discard, nil, "cp", "-", to+":/")
		_ = pr.CloseWithError(errors.Join(errors.New("docker cp 已退出"), err))
		wrote <- err
	}()
	tw := tar.NewWriter(pw)
	const checkEvery = 256 << 20
	left := int64(checkEvery)
	rerr := d.eachFile(ctx, from, mounts, func(name string, h *tar.Header, r io.Reader) error {
		if !want[name] {
			return nil
		}
		if left -= h.Size; left < 0 {
			left = checkEvery
			if free, ok := d.diskFree(); ok && free-h.Size < minFree {
				return unavailable(reasonRescueNoSpace, "the disk has %d MiB free and must keep %d MiB", free>>20, minFree>>20)
			}
		}
		h.Name = strings.TrimPrefix(name, "/")
		if h.Typeflag == tar.TypeDir {
			h.Name += "/"
		}
		if err := tw.WriteHeader(h); err != nil {
			return err
		}
		n, err := io.Copy(tw, r)
		op.copied.Add(n)
		return err
	})
	if rerr == nil {
		rerr = tw.Close()
	}
	_ = pw.CloseWithError(rerr) // nil = 正常结束
	werr := <-wrote
	if rerr != nil {
		return errors.Join(rerr, werr)
	}
	return werr
}

// topmost 去掉上级目录已在列的路径。
func topmost(paths []string) []string {
	slices.Sort(paths)
	seen := make(map[string]bool, len(paths))
	return slices.DeleteFunc(paths, func(p string) bool {
		for dir := path.Dir(p); dir != "/"; dir = path.Dir(dir) {
			if seen[dir] {
				return true
			}
		}
		seen[p] = true
		return false
	})
}

// purgeRescued 删掉镜像里有、原容器里早已删掉的文件。只能在运行中的容器里删，所以放在新容器第一次启动之后、下发令牌之前：
// 此时里面的 orbd 拿着作废的令牌，连不上控制面，什么都还没开始跑。
func (d *Docker) purgeRescued(ctx context.Context, orbID string, out io.Writer) error {
	rec, _, err := d.ledger.load(orbID)
	if err != nil {
		return unavailable(reasonStateUnreadable, "%v", err)
	}
	if len(rec.Purge) == 0 {
		return nil
	}
	list := strings.NewReader(strings.Join(rec.Purge, "\x00") + "\x00")
	if err := d.execIn(ctx, list, out, out, nil, "exec", "-i", "-u", "0", orbID, "xargs", "-0", "rm", "-rf", "--"); err != nil {
		return err
	}
	rec.Purge = nil
	return d.ledger.save(orbID, rec)
}
