/**
 * 接入一台机器要在终端里执行的命令（设置 → 运行节点的新建对话框）。步骤与 docs/deploy.md 第 5、11 节一致：
 * 控制面是正式版本时从同一个 Release 下载程序；自行编译的版本没有可下载的包，只给启动的部分。
 */
const RELEASES = "https://github.com/Lynricsy/Oryn/releases/download";
const RAW = "https://raw.githubusercontent.com/Lynricsy/Oryn";

export const PROVIDER_DOC =
	"https://github.com/Lynricsy/Oryn/blob/main/docs/deploy.md#5-本机-docker-provider";

/** `/healthz` 报的版本里的正式版本号（`v0.5.0` → `0.5.0`）；自行编译的（带提交后缀）为 null。 */
export function releaseVersion(version: string | undefined): string | null {
	return /^v?(\d+\.\d+\.\d+)$/.exec(version ?? "")?.[1] ?? null;
}

/** 用本机地址打开的控制面：节点上的容器连不到它，要另给 docker 网桥上的地址（docs/deploy.md 第 5 节）。 */
export function isLoopback(origin: string): boolean {
	return /^(localhost|127\..*|\[::1\])$/.test(new URL(origin).hostname);
}

const LINUX_ARCH = "$(uname -m | sed 's/x86_64/x64/;s/aarch64/arm64/')";

/** 在一台 Linux 服务器上接入 Docker 节点。 */
export function providerCommand(
	origin: string,
	token: string,
	release: string | null,
): string {
	const pkg = `oryn-server_${release}_linux-${LINUX_ARCH}`;
	return [
		...(release
			? [
					`pkg="${pkg}"`,
					`curl -fL "${RELEASES}/v${release}/$pkg.tar.gz" | sudo tar -xz -C /usr/local/bin --strip-components=1 "$pkg/oryn"`,
					`sudo curl -fLo /etc/systemd/system/oryn-provider.service ${RAW}/v${release}/deploy/systemd/oryn-provider.service`,
				]
			: []),
		`sudo install -D -m 600 /dev/stdin /etc/oryn/provider.token <<< '${token}'`,
		"sudo tee /etc/oryn/provider.yaml > /dev/null <<'EOF'",
		`url: "${origin}"`,
		'token_file: "/etc/oryn/provider.token"',
		...(isLoopback(origin)
			? [`orb_url: "http://172.17.0.1:${new URL(origin).port || "7600"}"`]
			: []),
		"driver: docker",
		"docker:",
		`  image: "${release ? `ghcr.io/lynricsy/oryn-orb:${release}` : "oryn-orb:dev"}"`,
		"EOF",
		"sudo systemctl daemon-reload",
		"sudo systemctl enable oryn-provider",
		"sudo systemctl restart oryn-provider",
	].join("\n");
}

/** 在自己的 Linux / macOS 电脑上装 `orbd`；没有可下载的包时为 null。 */
export function runnerInstallCommand(release: string | null): string | null {
	if (!release) return null;
	return [
		`if [ "$(uname -s)" = Darwin ]; then pkg=orbd_${release}_darwin-arm64; else pkg="oryn-server_${release}_linux-${LINUX_ARCH}"; fi`,
		"mkdir -p ~/.local/bin",
		`curl -fL "${RELEASES}/v${release}/$pkg.tar.gz" | tar -xz -C ~/.local/bin --strip-components=1 "$pkg/orbd"`,
	].join("\n");
}

/** 启动 runner：在要让 agent 工作的文件夹里以普通用户执行（`--dir` 可重复）。 */
export function runnerCommand(
	origin: string,
	token: string,
	release: string | null,
): string {
	const orbd = release ? "~/.local/bin/orbd" : "orbd";
	return `ORYN_URL=${origin} ORYN_RUNNER_TOKEN=${token} ${orbd} run --runner --dir "$PWD"`;
}
