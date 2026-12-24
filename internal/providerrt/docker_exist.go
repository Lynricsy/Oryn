package providerrt

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

const (
	// dockerStatusTimeout 是查询一个容器状态的时限：磁盘停顿时宁可晚些再问，也不能占住整个任务的时间。
	dockerStatusTimeout = 90 * time.Second
	// dockerProbeTimeout 是确认 dockerd 还在应答的时限。
	dockerProbeTimeout = 10 * time.Second
	// dockerLegacyWait 是旧版控制面的任务在 dockerd 没有应答时最多等多久：它不认识「暂时查不到」，三次失败就标成失败。
	dockerLegacyWait = 4 * time.Minute
)

// dockerEngine 是正在应答的 dockerd：id 随数据目录变（旧版的 id 来自 /etc/docker/key.json，不随它变）。
type dockerEngine struct{ id, root string }

var engineUUID = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

// perStore 报告 id 是否由数据目录决定。
func (e dockerEngine) perStore() bool { return engineUUID.MatchString(e.id) }

func (d *Docker) engine(ctx context.Context) (dockerEngine, error) {
	ctx, cancel := context.WithTimeout(ctx, dockerStatusTimeout)
	defer cancel()
	var stdout bytes.Buffer
	if err := d.exec(ctx, &stdout, io.Discard, nil, "info", "--format", "{{.ID}}|{{.DockerRootDir}}"); err != nil {
		return dockerEngine{}, err
	}
	id, root, _ := strings.Cut(strings.TrimSpace(stdout.String()), "|")
	if id == "" {
		return dockerEngine{}, errors.New("docker info 没有给出 ID")
	}
	return dockerEngine{id: id, root: root}, nil
}

// SetStateDir 设置保存 orb 记录的目录；不设时没有记录，查不到的机器一律当作暂时查不到。
func (d *Docker) SetStateDir(dir string) {
	if dir != "" {
		d.ledger.dir = filepath.Join(dir, "docker-orbs")
	}
}

// remember 记下 orb 的容器与所在的数据目录。容器没换时不问 dockerd。
func (d *Docker) remember(ctx context.Context, orbID string, out io.Writer) {
	if d.ledger.dir == "" {
		return
	}
	err := func() error {
		cid, err := d.containerID(ctx, orbID, out)
		if err != nil {
			return err
		}
		rec, ok, _ := d.ledger.load(orbID)
		if ok && rec.Container == cid {
			return nil
		}
		e, err := d.engine(ctx)
		if err != nil {
			return err
		}
		rec.Store, rec.Container = e.id, cid
		return d.ledger.save(orbID, rec)
	}()
	if err != nil {
		slog.Warn("记录 orb 的容器失败，下次启动时再记", "orb", orbID, "err", err)
	}
}

func (d *Docker) containerID(ctx context.Context, name string, out io.Writer) (string, error) {
	var stdout bytes.Buffer
	err := d.exec(ctx, &stdout, out, nil, "container", "inspect", "--format", "{{.Id}}", name)
	return strings.TrimSpace(stdout.String()), err
}

// rememberAll 为现有的 orb 容器补记录，之后才算「开始记录」。dockerd 换过数据目录时，同一个容器会记到新的 ID 下。
func (d *Docker) rememberAll(ctx context.Context) error {
	if d.ledger.dir == "" {
		return nil
	}
	e, err := d.engine(ctx)
	if err != nil {
		return err
	}
	now := time.Now()
	var stdout bytes.Buffer
	if err := d.exec(ctx, &stdout, io.Discard, nil, "ps", "-a", "--no-trunc", "--filter", "label=oryn-orb=1", "--format", "{{.Names}}|{{.ID}}"); err != nil {
		return err
	}
	for line := range strings.Lines(stdout.String()) {
		name, cid, ok := strings.Cut(strings.TrimSpace(line), "|")
		if !ok || isRescueName(name) {
			continue
		}
		rec, _, _ := d.ledger.load(name)
		rec.Store, rec.Container = e.id, cid
		if err := d.ledger.save(name, rec); err != nil {
			return err
		}
	}
	return d.ledger.begin(now)
}

// ledgerLoop 反复尝试补记录直到成功，之后定期清理到期的旧容器，ctx 结束即返回。
func (d *Docker) ledgerLoop(ctx context.Context) {
	for wait := 5 * time.Second; ; wait = min(2*wait, time.Minute) {
		err := d.rememberAll(ctx)
		if err == nil {
			break
		}
		slog.Warn("为现有的 orb 补记录失败，稍后重试", "err", err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		d.dropRescued(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// missing 判断一台查不到的 orb 是真的不在了，还是暂时查不到。前后两次看到的是同一个 dockerd、中间那次仍查不到，才往下判断；
// 说不准的一律当作暂时查不到。
func (d *Docker) missing(ctx context.Context, orbID string, out io.Writer) error {
	rec, ok, err := d.ledger.load(orbID)
	if err != nil {
		return unavailable(reasonStateUnreadable, "%v", err)
	}
	if !ok {
		return unavailable(reasonNotRecorded, "Docker has no container named %s, and this provider has no record of it", orbID)
	}
	before, err := d.engine(ctx)
	if err != nil {
		return unavailable(reasonRuntimeDown, "%v", err)
	}
	if _, exists, err := d.status(ctx, orbID, out); err != nil {
		return err
	} else if exists {
		return unavailable(reasonRuntimeDown, "container %s has just come back", orbID)
	}
	after, err := d.engine(ctx)
	if err != nil {
		return unavailable(reasonRuntimeDown, "%v", err)
	}
	if before != after || after.id != rec.Store {
		return unavailable(reasonStoreMismatch, "Docker is using data directory %s with ID %s; %s was last seen under ID %s", after.root, after.id, orbID, rec.Store)
	}
	if !after.perStore() {
		if ok, err := d.otherOrbPresent(ctx, orbID, after.id); err != nil {
			return unavailable(reasonRuntimeDown, "%v", err)
		} else if !ok {
			return unavailable(reasonStoreUnverified, "this Docker version cannot tell whether its data directory %s is the right one, and no other orb is there to confirm it", after.root)
		}
	}
	if rec.Container == "" {
		return lost(reasonMissing, "container %s no longer exists in Docker data directory %s", orbID, after.root)
	}
	_, err = os.Stat(filepath.Join(after.root, "containers", rec.Container))
	switch {
	case err == nil:
		return unavailable(reasonFilesRemain, "Docker does not list container %s, but its files are still in %s", orbID, filepath.Join(after.root, "containers", rec.Container))
	case errors.Is(err, fs.ErrNotExist):
		// 数据目录本身看得到，才能说里面没有
		if _, err := os.ReadDir(filepath.Join(after.root, "containers")); err == nil {
			return lost(reasonMissing, "container %s no longer exists in Docker data directory %s", orbID, after.root)
		}
	}
	return lost(reasonMissingUnchecked, "container %s no longer exists; leftover files in Docker data directory %s were not checked because the provider cannot read it", orbID, after.root)
}

// otherOrbPresent 报告记在同一个 ID 下的其他 orb 里，是否至少有一台现在查得到。
func (d *Docker) otherOrbPresent(ctx context.Context, orbID, store string) (bool, error) {
	var stdout bytes.Buffer
	if err := d.exec(ctx, &stdout, io.Discard, nil, "ps", "-a", "--no-trunc", "--filter", "label=oryn-orb=1", "--format", "{{.Names}}|{{.ID}}"); err != nil {
		return false, err
	}
	for line := range strings.Lines(stdout.String()) {
		name, cid, _ := strings.Cut(strings.TrimSpace(line), "|")
		if name == orbID {
			continue
		}
		if rec, ok, err := d.ledger.load(name); err == nil && ok && rec.Store == store && rec.Container == cid {
			return true, nil
		}
	}
	return false, nil
}

// checkEngine 在命令失败之后确认 dockerd 是否还在应答；不应答时失败与这台 orb 无关，稍后再试即可。
func (d *Docker) checkEngine(ctx context.Context, err error) error {
	var me *machineError
	var ce *cmdError
	if err == nil || errors.As(err, &me) || !errors.As(err, &ce) {
		return err
	}
	pctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), dockerProbeTimeout)
	defer cancel()
	if perr := d.exec(pctx, io.Discard, io.Discard, nil, "version", "--format", "{{.Server.Version}}"); perr != nil {
		return unavailable(reasonRuntimeDown, "%v", err)
	}
	return err
}

// legacySpawn 执行旧版控制面的 spawn。它不认识「暂时查不到」，马上重试三次就标成失败：dockerd 没有应答时先在这里等一等。
func (d *Docker) legacySpawn(ctx context.Context, j Job, out io.Writer) (*apigen.JobResult, error) {
	deadline := time.Now().Add(dockerLegacyWait)
	for {
		res, err := d.spawn(ctx, j, out)
		err = d.checkEngine(ctx, err)
		var me *machineError
		if !errors.As(err, &me) || time.Now().After(deadline) {
			return res, err
		}
		switch me.reason {
		case reasonRuntimeDown, reasonStatusTimeout, reasonRescuing, reasonRemoving:
		default:
			return res, err
		}
		fmt.Fprintf(out, "oryn: %v，稍后再试\n", err)
		select {
		case <-ctx.Done():
			return res, err
		case <-time.After(5 * time.Second):
		}
	}
}
