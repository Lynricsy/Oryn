/** 浏览器内支付演示：两种 CLI 起初都未安装。按请求时间推进作业，无需后台计时器。 */
import type { Schemas } from "../api/client";

const binaries = {
	alipay: {
		path: "/var/lib/oryn/alipay/.local/bin/alipay-bot",
		version: "1.0.34",
	},
	link: { path: "/var/lib/oryn/link/npm/bin/link-cli", version: "1.7.1" },
};
// 演示图只编码示例链接，不跳到真实授权页。
const qrPng =
	"iVBORw0KGgoAAAANSUhEUgAAAIQAAACEAQMAAABrihHkAAAABlBMVEUAAAD///+l2Z/dAAAAAnRSTlP//8i138cAAAAJcEhZcwAA" +
	"CxIAAAsSAdLdfvwAAADOSURBVEiJ7ZRBEoUwCEO5Qe5/y9yAH1KdX90JLq1Orc+ZlFAw8j7iI1cSEYAeqMWAaAaILDwiEg69A2uH" +
	"EUHEG4TAnBhyLQbEmbfRy1k8Jsf541Ybj0moCLKST5579UjQDln3gLDyBYYujIijRJD23SZVlpLP0saEpMKrykwcTntEC4WHQ3hA" +
	"7FOTPkyIu5YyGqdyj1i78CrONrEi3Ssj4s514+5/yAZZjZt/p32SrHLITblNVAdkTki6/x3ihJTDyr2aZfvXPSe38ZF9/ADrFbDw" +
	"fP4TmQAAAABJRU5ErkJggg==";

const fail = (status: number, code: string, message: string) =>
	Response.json({ code, message }, { status });
const notInstalled = () => fail(409, "not_installed", "请先安装 CLI");

export class MockPayments {
	status: Schemas["PaymentsStatus"] = {
		nodeAvailable: true,
		alipay: { enabled: false, active: false, binary: { managed: true } },
		link: {
			enabled: false,
			active: false,
			binary: { managed: true },
			account: { state: "unknown" },
			server: { state: "stopped", url: "http://127.0.0.1:54321/mcp" },
			serverName: "link",
			conflict: false,
		},
	};
	private bound = false;
	private approveAt = 0;

	private advance(now: number) {
		for (const provider of ["alipay", "link"] as const) {
			const { binary } = this.status[provider];
			const job = binary.install;
			if (job?.state !== "running" || now - job.startedAt < 3000) continue;
			if (provider === "link" && !binary.path)
				this.status.link.account = { state: "signed_out" };
			Object.assign(binary, binaries[provider]);
			job.state = "done";
			job.finishedAt = now;
		}
		const { link } = this.status;
		if (link.login?.state === "pending" && now >= this.approveAt) {
			link.account = { state: "signed_in" };
			link.login = undefined;
		}
	}

	private snapshot(status = 200) {
		const { alipay, link } = this.status;
		alipay.active = alipay.enabled && !!alipay.binary.path;
		const run =
			link.enabled && link.binary.path && link.account.state === "signed_in";
		link.server.state = run ? "running" : "stopped";
		link.active = link.server.state === "running" && !link.conflict;
		return Response.json(this.status, { status });
	}

	private install(provider: keyof typeof binaries) {
		const { binary } = this.status[provider];
		if (!binary.managed && binary.path)
			return fail(409, "path_configured", "已在 orynd.yaml 配置路径");
		if (binary.install?.state === "running")
			return fail(409, "install_busy", "已有进行中的安装");
		binary.install = {
			state: "running",
			startedAt: Date.now(),
			version: binaries[provider].version,
		};
		return this.snapshot(202);
	}

	private wallet({ action, code }: Schemas["AlipayWalletRequest"]) {
		if (!this.status.alipay.binary.path) return notInstalled();
		const result: Schemas["AlipayWalletResult"] = {
			text: "",
			images: [],
			failed: false,
		};
		switch (action) {
			case "status":
				result.text = this.bound
					? "支付宝 AI 钱包已开通。"
					: "支付宝 AI 钱包尚未开通。";
				break;
			case "open":
				result.text =
					"请用支付宝扫码或[开通 AI 付](https://example.com/alipay)，然后输入授权码。";
				result.images.push({ mime: "image/png", data: qrPng });
				break;
			case "bind":
				if (!code || code.length > 128 || /\s/.test(code))
					return fail(400, "invalid_request", "请输入有效的授权码");
				this.bound = true;
				result.text = "已绑定支付宝 AI 钱包。";
				break;
			case "manage":
				result.failed = !this.bound;
				result.text = this.bound
					? "[管理 AI 付](https://example.com/alipay/manage)"
					: "请先开通支付宝 AI 钱包。";
				break;
			default:
				return fail(400, "invalid_request", "未知的钱包操作");
		}
		return Response.json(result);
	}

	async handle(req: Request, p: string, m: string): Promise<Response | null> {
		if (p !== "payments" && !p.startsWith("payments/")) return null;
		this.advance(Date.now());
		const { alipay, link } = this.status;
		if (p === "payments" && m === "GET") return this.snapshot();
		if (p === "payments/settings" && m === "PUT") {
			const patch: Schemas["PaymentsSettingsPatch"] = await req.json();
			if (
				(patch.alipayEnabled && !alipay.binary.path) ||
				(patch.linkEnabled && !link.binary.path)
			)
				return notInstalled();
			alipay.enabled = patch.alipayEnabled ?? alipay.enabled;
			link.enabled = patch.linkEnabled ?? link.enabled;
			return this.snapshot();
		}
		if (p === "payments/alipay/install" && m === "POST")
			return this.install("alipay");
		if (p === "payments/link/install" && m === "POST")
			return this.install("link");
		if (p === "payments/alipay/wallet" && m === "POST")
			return this.wallet(await req.json());
		if (p === "payments/link/login" && m === "POST") {
			if (!link.binary.path) return notInstalled();
			if (link.account.state === "signed_in")
				return fail(409, "already_signed_in", "已经登录 Link");
			if (link.login?.state !== "pending") {
				this.approveAt = Date.now() + 5000;
				link.login = {
					state: "pending",
					verificationUrl: "https://example.com/device/setup?code=mock",
					phrase: "maple-river-cloud-sun",
					expiresAt: Date.now() + 15 * 60_000,
				};
			}
			return this.snapshot();
		}
		if (p === "payments/link/login" && m === "DELETE") {
			link.login = undefined;
			return this.snapshot();
		}
		if (p === "payments/link/account" && m === "DELETE") {
			if (!link.binary.path) return notInstalled();
			link.login = undefined;
			link.account = { state: "signed_out" };
			return this.snapshot();
		}
		return null;
	}
}
