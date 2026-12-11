# 安装二进制与镜像

取得控制面与命令行二进制、同版本的环境镜像，并准备服务用户与目录。

在线版（带截图）：https://docs.oryn.best/admin/install/binaries-and-image/

部署的第一步是在控制面主机上放好 `orynd` 与 `oryn` 两个二进制，并准备执行环境（orb）使用的镜像。二进制与环境镜像按同一个版本号发布，下文的 `<版本>` 是 tag 去掉 `v` 的部分（如 `0.1.0-rc.12`）。有两种来源，二选一。

## 来源一：下载发布包与镜像

在 [GitHub Releases](https://github.com/Lynricsy/Oryn/releases) 下载对应版本的服务端发布包与校验文件。发布包里的二进制已嵌入 Web UI，静态链接。

| 文件 | 内容 |
|---|---|
| `oryn-server_<版本>_linux-x64.tar.gz` | x86_64 Linux 的服务端二进制 |
| `oryn-server_<版本>_linux-arm64.tar.gz` | ARM64 Linux 的服务端二进制 |
| `orbd_<版本>_darwin-arm64.tar.gz` | Apple 芯片 macOS 上的 `orbd`，只用于 [Runner](skill://oryn-docs/guide/environments/runner.md) |
| `oryn-server_<版本>_SHA256SUMS` | 以上全部发布包的 SHA-256 校验和 |

每个发布包解压后是一个与包同名的目录。两个 Linux 服务端包里有：

| 文件 | 用途 |
|---|---|
| `orynd` | 控制面 |
| `orbd` | 环境内守护进程；`--runner` 模式接入个人机器 |
| `oryn` | 命令行客户端与宿主机 Provider 执行器 |
| `decision-rerank` | 把 Hindsight 的 Cohere 重排请求转换为判断模型请求的适配器：`gemini-decision-*` 转给 Gemini Decisions，`jev-*` 转给 TypeSafe Jev |
| `oryn-push-gateway` | 自建推送网关，见[移动推送与自建推送网关](skill://oryn-docs/admin/components/push-gateway.md) |
| `oryn-push-gateway.service` | 推送网关的 systemd 单元 |
| `omp` | 钉定版本的 Oryn Core，供[协调宿主](skill://oryn-docs/admin/components/coordinator.md)使用，已按 `core/source.json` 校验 |

校验并安装控制面与命令行二进制，再拉取同版本的环境镜像（ARM64 主机把 `linux-x64` 换成 `linux-arm64`）：

```bash
sha256sum -c --ignore-missing oryn-server_<版本>_SHA256SUMS
tar -xzf oryn-server_<版本>_linux-x64.tar.gz
sudo install -m 0755 oryn-server_<版本>_linux-x64/{orynd,oryn} /usr/local/bin/
docker pull ghcr.io/lynricsy/oryn-orb:<版本>     # 多架构，与二进制同版本
```

### 镜像标签

GHCR 上的 `oryn-orb:<版本>` 每天重建一次，软件包全部升级到 Arch 当天的最新版本，Oryn 组件（`orbd`、`oryn`、Oryn Core）与该版本的服务端一致；同一个标签会指向新的构建。`<版本>-<UTC 日期>`（如 `0.1.0-rc.12-20261130`）建好后不再变动，要钉定或回滚时用它。

Docker Provider 每隔 `docker.pull_interval`（缺省 1 小时）重新拉取配置的标签，拉到新构建后，之后新建的环境就用新镜像，已有环境不受影响；Provider 上的项目快照随之失效重建（见[快照与预热池](skill://oryn-docs/admin/backends/snapshots-pool.md)），被替换下来、已无容器引用的旧镜像随下一次拉取清理。钉定到日期标签时标签不再变动，拉取不会带来新镜像。

Docker Provider 的 `docker.image` 缺省是 `oryn-orb:dev`（从源码构建的镜像名）。用 GHCR 镜像时，要把它设为 `ghcr.io/lynricsy/oryn-orb:<版本>`，见[接入 Docker Provider](skill://oryn-docs/admin/install/docker-provider.md)。

## 来源二：从源码构建

检出与要安装的版本相同的源码，在源码根目录执行：

```bash
git clone https://github.com/Lynricsy/Oryn.git
cd Oryn
git checkout v<版本>
make web                # 构建 Web 客户端，复制到 internal/webui/dist 以便嵌入
make build              # 产出 bin/orynd bin/orbd bin/oryn（嵌入上一步的前端）
sudo install -m 0755 bin/orynd bin/oryn /usr/local/bin/
scripts/fetch-core.sh   # 按 core/source.json 下载并校验 omp 到 build/core/<架构>/omp
make image              # 构建环境镜像 oryn-orb:dev
```

`make image` 结束时会在断网容器里以非 root 用户跑冒烟测试，通过时输出 `orb 镜像离线冒烟：通过`。Docker Provider 的 `docker.image` 缺省就是 `oryn-orb:dev`。

## 代码编辑器：VSCodium 与官方 VS Code

环境桌面任务栏里的代码编辑器默认是 [VSCodium](https://vscodium.com/)：VS Code 开源代码的 MIT 许可构建，扩展市场是 Open VSX。微软官方 VS Code 的许可不允许分享或发布，所以不进公开镜像。

需要官方版时（例如要用 Pylance、C/C++、Remote 这类只能在官方版里用的微软扩展），在部署机上从源码构建派生镜像，再把 Provider 的 `docker.image` 指向它：

```bash
git checkout v<版本>
BASE=ghcr.io/lynricsy/oryn-orb:<版本> make image-vscode   # 产出 oryn-orb:<版本>-vscode；不给 BASE 时取 oryn-orb:dev
```

派生镜像只换编辑器：`code` 改指 `/opt/vscode`，任务栏显示为 VS Code，VSCodium 仍以 `codium` 保留；构建后重跑同一份离线冒烟。派生镜像只能留在本机，不要推送到任何公开仓库。派生镜像是本机构建的，Provider 不会自动更新它：底镜像更新后（每天重建或升级版本），要重新构建派生镜像。

## 镜像大小与内容

环境镜像解压后约 9.9 GB，官方 VS Code 派生镜像在此之上再加约 1.1 GB。Docker 数据盘要预留相应空间。

镜像内置应用清单 `/usr/local/share/oryn/desktop-apps.json` 与 `desktop-icons/` 图标目录。不含该清单的自定义镜像，在桌面任务栏里只有内置的 Chromium。镜像里预装了什么，见[开发镜像里有什么](skill://oryn-docs/guide/environments/dev-image.md)。

## 创建服务用户与目录

控制面以系统用户 `oryn` 运行，数据目录 `/var/lib/oryn` 只对它可读写：

```bash
sudo useradd --system --home /var/lib/oryn --shell /usr/sbin/nologin oryn
sudo install -d -o oryn -g oryn -m 0700 /var/lib/oryn
sudo install -d -m 0755 /etc/oryn
```

`/etc/oryn` 放下一步写的 `orynd.yaml` 与之后的 `provider.yaml`。

## 安装 git

控制面主机需要 git 2.31 或更高版本，项目仓库镜像与仓库浏览用它。用 `git --version` 查看当前版本。

没有 git 或版本过旧时，`orynd` 照常启动，启动日志记一条「控制面没有可用的 git，仓库浏览停用」，项目页的仓库区块显示原因，其余功能照常。装好 git 后重启 `orynd` 生效。控制面不需要安装 `git-lfs`。

## 限制

| 项 | 值 |
|---|---|
| 服务端发布包的平台 | `linux-x64`、`linux-arm64` |
| 控制面主机的 git 版本 | ≥ 2.31 |
| 环境镜像解压后大小 | 约 9.9 GB；官方 VS Code 派生镜像再加约 1.1 GB |

## 相关

- [配置控制面](skill://oryn-docs/admin/install/control-plane.md)
- [部署总览](skill://oryn-docs/admin/overview.md)
- [升级](skill://oryn-docs/admin/operations/upgrade.md)
- [仓库镜像与托管仓库入口](skill://oryn-docs/admin/components/repos.md)
