package providerrt

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"strings"
	"time"
)

// ImagePullTimeout 是一次 `docker pull` 基础镜像的时限（镜像解压后约 10 GB）。
const ImagePullTimeout = time.Hour

// orbImageSourceLabel 是 scripts/build-orb-image.sh 给 orb 镜像打的来源标签；清理被替换下来的旧基础镜像时只认它。
const orbImageSourceLabel = "org.opencontainers.image.source=https://github.com/Lynricsy/Oryn"

// pullLoop 每 docker.pull_interval 刷新一次基础镜像（启动时先刷新一次），ctx 结束即返回；间隔为 0 时只等 ctx。
func (d *Docker) pullLoop(ctx context.Context) {
	every := d.Cfg.PullInterval.D()
	if every <= 0 || d.Cfg.Image == "" {
		<-ctx.Done()
		return
	}
	for {
		d.refreshImage(ctx)
		select {
		case <-ctx.Done():
			return
		case <-time.After(every):
		}
	}
}

// refreshImage 从仓库重新拉取 docker.image：标签指向了新构建时，之后 spawn 的 `docker create` 用新镜像，
// 已有容器不受影响；同时让 baseImageId 缓存失效，下一次 hello 上报新 id（项目快照按它失效重建）。
// 本机构建、从没拉取过的镜像（RepoDigests 为空，如 make image 的 oryn-orb:dev）不去仓库查。
// 每次拉取成功后清理带 orb 来源标签、已无标签也无容器引用的旧基础镜像（docker image prune 只删悬空镜像，
// 快照镜像有自己的名字，仍被容器或子镜像引用的旧镜像也不会被删）。失败只记日志，下一轮重试。
func (d *Docker) refreshImage(ctx context.Context) {
	image := d.Cfg.Image
	before, local := d.imageOrigin(ctx, image)
	if local {
		return
	}
	pctx, cancel := context.WithTimeout(ctx, ImagePullTimeout)
	err := d.exec(pctx, io.Discard, io.Discard, nil, "pull", "-q", image)
	cancel()
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("拉取基础镜像失败，下一轮重试", "image", image, "err", err)
		}
		return
	}
	after, _ := d.imageOrigin(ctx, image)
	if after != before {
		slog.Info("基础镜像已更新，之后新建的 orb 用新镜像", "image", image, "from", before, "to", after)
		d.baseMu.Lock()
		d.baseID, d.baseAt = "", time.Time{}
		d.baseMu.Unlock()
	}
	if err := d.exec(ctx, io.Discard, io.Discard, nil, "image", "prune", "-f", "--filter", "label="+orbImageSourceLabel); err != nil && ctx.Err() == nil {
		slog.Warn("清理被替换的旧基础镜像失败", "err", err)
	}
}

// imageOrigin 返回本机镜像 id，以及它是否只在本机构建（存在且没有 RepoDigests）；镜像不存在或读取失败时 id 为空、local 为 false。
func (d *Docker) imageOrigin(ctx context.Context, image string) (id string, local bool) {
	var stdout bytes.Buffer
	if err := d.exec(ctx, &stdout, io.Discard, nil, "image", "inspect", "--format", "{{.Id}} {{len .RepoDigests}}", image); err != nil {
		return "", false
	}
	id, digests, _ := strings.Cut(strings.TrimSpace(stdout.String()), " ")
	return id, digests == "0"
}
