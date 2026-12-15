/**
 * 浏览器内 1Password 代填演示：起初没有 `op`、没连接账号。
 * 主密码为 `wrong` 或 Secret Key 不以 `A3-` 开头时按 `op` 的原话回 422 `signin_failed`。
 */
import type { Schemas } from "../api/client";

const PINNED = "2.43.0";

const fail = (status: number, code: string, message: string) =>
	Response.json({ code, message }, { status });

export class MockOnePassword {
	status: Schemas["OnePasswordStatus"] = {
		cli: { managed: false, installable: true, pinnedVersion: PINNED },
	};
	/** 安装耗时：演示「进行中」，测试可调短 */
	installDelayMs = 1500;

	async handle(req: Request, p: string, m: string): Promise<Response | null> {
		if (
			p !== "passwords/onepassword" &&
			!p.startsWith("passwords/onepassword/")
		)
			return null;
		const { cli } = this.status;
		if (p === "passwords/onepassword" && m === "GET")
			return Response.json(this.status);
		if (p === "passwords/onepassword" && m === "PUT") {
			const body: Schemas["OnePasswordAccountInput"] = await req.json();
			if (!cli.path)
				return fail(409, "op_not_installed", "op is not installed");
			if (!body.address || !body.email || !body.secretKey || !body.password)
				return fail(400, "invalid_request", "missing sign-in details");
			if (body.password === "wrong" || !body.secretKey.startsWith("A3-"))
				return fail(
					422,
					"signin_failed",
					"Couldn't sign in. Check your sign-in details then try again.",
				);
			this.status.account = {
				address: body.address,
				email: body.email,
				signedIn: true,
				loginCount: 42,
				checkedAt: Date.now(),
			};
			return Response.json(this.status);
		}
		if (p === "passwords/onepassword" && m === "DELETE") {
			this.status.account = undefined;
			return Response.json(this.status);
		}
		if (p === "passwords/onepassword/install" && m === "POST") {
			if (!cli.installable)
				return fail(
					409,
					"unsupported_platform",
					"no op package for this platform",
				);
			await new Promise((r) => setTimeout(r, this.installDelayMs));
			this.status.cli = {
				...cli,
				path: "/var/lib/oryn/onepassword/op",
				version: PINNED,
				managed: true,
			};
			return Response.json(this.status);
		}
		return null;
	}
}
