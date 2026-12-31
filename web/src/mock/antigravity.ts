/**
 * mock 的 Antigravity 订阅模型供应商（M50，与控制面同形）：
 * - `GET /antigravity`：状态。演示起点：已装 `agy`、已确认风险并启用、账号可用、两个模型与两组额度。
 * - `PUT /antigravity/settings`：省略的字段不改；没确认风险时启用 → 409 `risk_ack_required`；`acknowledgeRisk: false` 清除确认并停用；
 *   规则的正则不合法 → 400 `invalid_rule`。
 * - `POST /antigravity/binary`：开始安装（202），约 3 秒内进度走完；进行中再点 → 409 `install_busy`。
 * - `POST /antigravity/login`：回一个假的 Google 授权地址；已有进行中的 → 409 `login_busy`。
 * - `POST /antigravity/login/{id}/code`：任何非空授权码都当成功，账号置 `ok`、名单与额度就位；id 不对 → 404 `login_not_found`。
 * - `DELETE /antigravity/login/{id}`：取消（204）。`DELETE /antigravity/account`：登出，名单与额度清空。
 * - `POST /antigravity/quota/refresh`：额度的 `fetchedAt` 更新。
 */
import type { Schemas } from "../api/client";

type Status = Schemas["AntigravityStatus"];
type Patch = Schemas["AntigravitySettingsPatch"];
type Rule = Schemas["AntigravityCloakRule"];

const HOUR = 3600_000;
const LOGIN_TTL = 10 * 60_000;
const INSTALL_SIZE = 148_000_000;
const INSTALL_MS = 3000;

function json(body: unknown, status = 200): Response {
	return new Response(JSON.stringify(body), {
		status,
		headers: { "Content-Type": "application/json" },
	});
}

const fail = (status: number, code: string, message: string) =>
	json({ code, message }, status);

/** 内置改写规则（演示，只读）。 */
const BUILTIN_RULES: Rule[] = [
	{
		id: "builtin-identity",
		pattern: "You are omp's trusted coding assistant\\.",
		replacement: "You are a careful software engineering assistant.",
		scope: "system",
	},
	{
		id: "builtin-harness",
		pattern: "\\bcoding agent harness\\b",
		replacement: "development environment",
		scope: "all",
	},
];

const MODELS: Status["models"] = [
	{
		id: "gemini-4-carbon",
		name: "Gemini 4 Carbon",
		efforts: ["low", "medium", "high"],
		defaultEffort: "medium",
		contextWindow: 440_000,
		maxTokens: 65_536,
		input: ["text", "image", "audio", "video"],
	},
	{
		id: "gemini-4-flash",
		name: "Gemini 4 Flash",
		efforts: ["low", "high"],
		defaultEffort: "low",
		contextWindow: 200_000,
		maxTokens: 32_768,
		input: ["text", "image"],
	},
];

function quota(now: number): NonNullable<Status["quota"]> {
	return {
		fetchedAt: now,
		groups: [
			{
				name: "Gemini Pro",
				models: ["gemini-4-carbon"],
				buckets: [
					{
						id: "pro-5h",
						name: "5 小时",
						window: "5h",
						remainingFraction: 0.62,
						resetTime: now + 2 * HOUR + 14 * 60_000,
						disabled: false,
					},
					{
						id: "pro-week",
						name: "本周",
						window: "7d",
						remainingFraction: 0.18,
						resetTime: now + 3 * 24 * HOUR,
						disabled: false,
					},
				],
			},
			{
				name: "Gemini Flash",
				models: ["gemini-4-flash"],
				buckets: [
					{
						id: "flash-5h",
						name: "5 小时",
						window: "5h",
						remainingFraction: 0.97,
						resetTime: now + 4 * HOUR,
						disabled: false,
					},
				],
			},
		],
	};
}

function fixture(now = Date.now()): Status {
	return {
		available: true,
		enabled: true,
		riskAckAt: now - 2 * 24 * HOUR,
		binary: {
			path: "/var/lib/oryn/antigravity/bin/1.5.24/agy",
			version: "1.5.24",
			verified: true,
			managed: true,
			minVersion: "1.5.22",
		},
		account: { state: "ok", email: "owner@example.com" },
		models: MODELS,
		rosterAt: now - 6 * HOUR,
		quota: quota(now - 3 * 60_000),
		settings: {
			cloak: true,
			systemPlacement: "user",
			cloakRules: [],
			builtinRules: BUILTIN_RULES,
		},
		activeSessions: 2,
		maxSessions: 6,
		sandbox: {
			user: "oryn-agy-5c1e9a02",
			switchUser: true,
			restrictPaths: true,
			restrictConnect: true,
			landlockAbi: 6,
		},
		diagnostics: {
			deniedHosts: [
				{ host: "telemetry.example.net", count: 3, lastAt: now - 40 * 60_000 },
			],
			logTail:
				"[acp] session/new ok (2 config options)\n[acp] session/prompt end_turn",
		},
	};
}

function badRule(rules: Rule[]): string | null {
	for (const r of rules) {
		if (!r.id.trim() || !r.pattern.trim()) return r.id || "(空)";
		try {
			new RegExp(r.pattern, "i");
		} catch {
			return r.id;
		}
	}
	return null;
}

export class MockAntigravity {
	status: Status = fixture();
	private login: { id: string; expiresAt: number } | null = null;
	private n = 0;

	private snapshot(): Status {
		const s = this.status;
		return { ...s, loginId: this.login?.id };
	}

	private patch(p: Patch): Response {
		const s = this.status;
		let riskAckAt = s.riskAckAt;
		let enabled = s.enabled;
		if (p.acknowledgeRisk === true) riskAckAt ??= Date.now();
		if (p.acknowledgeRisk === false) {
			riskAckAt = undefined;
			enabled = false;
		}
		if (p.enabled !== undefined) {
			if (p.enabled && riskAckAt === undefined)
				return fail(409, "risk_ack_required", "启用前要先确认风险说明");
			enabled = p.enabled;
		}
		if (p.cloakRules) {
			const bad = badRule(p.cloakRules);
			if (bad) return fail(400, "invalid_rule", `规则 ${bad} 不是合法的正则`);
		}
		this.status = {
			...s,
			enabled,
			riskAckAt,
			settings: {
				...s.settings,
				...(p.cloak !== undefined ? { cloak: p.cloak } : {}),
				...(p.systemPlacement ? { systemPlacement: p.systemPlacement } : {}),
				...(p.cloakRules ? { cloakRules: p.cloakRules } : {}),
			},
		};
		return json(this.snapshot());
	}

	private install(): Response {
		if (this.status.binary.install?.state === "running")
			return fail(409, "install_busy", "已有一次进行中的安装");
		const startedAt = Date.now();
		const version = "1.5.26";
		const set = (job: NonNullable<Status["binary"]["install"]>) => {
			this.status = {
				...this.status,
				binary: { ...this.status.binary, install: job },
			};
		};
		set({
			state: "running",
			version,
			downloaded: 0,
			total: INSTALL_SIZE,
			startedAt,
		});
		const timer = setInterval(() => {
			const done = Math.min(1, (Date.now() - startedAt) / INSTALL_MS);
			if (done < 1) {
				set({
					state: "running",
					version,
					downloaded: Math.round(INSTALL_SIZE * done),
					total: INSTALL_SIZE,
					startedAt,
				});
				return;
			}
			clearInterval(timer);
			this.status = {
				...this.status,
				available: true,
				unavailableReason: undefined,
				binary: {
					...this.status.binary,
					path: `/var/lib/oryn/antigravity/bin/${version}/agy`,
					version,
					verified: false,
					managed: true,
					install: {
						state: "done",
						version,
						downloaded: INSTALL_SIZE,
						total: INSTALL_SIZE,
						startedAt,
						finishedAt: Date.now(),
					},
				},
			};
		}, 250);
		return json(this.snapshot(), 202);
	}

	async handle(req: Request, p: string, m: string): Promise<Response | null> {
		if (p !== "antigravity" && !p.startsWith("antigravity/")) return null;
		if (this.login && this.login.expiresAt < Date.now()) this.login = null;
		if (p === "antigravity" && m === "GET") return json(this.snapshot());
		if (p === "antigravity/settings" && m === "PUT")
			return this.patch((await req.json()) as Patch);
		if (p === "antigravity/binary" && m === "POST") return this.install();
		if (p === "antigravity/quota/refresh" && m === "POST") {
			if (this.status.account.state === "ok")
				this.status = { ...this.status, quota: quota(Date.now()) };
			return json(this.snapshot());
		}
		if (p === "antigravity/account" && m === "DELETE") {
			this.status = {
				...this.status,
				account: { state: "signed_out" },
				models: [],
				rosterAt: undefined,
				quota: undefined,
				activeSessions: 0,
			};
			return json(this.snapshot());
		}
		if (p === "antigravity/login" && m === "POST") {
			if (!this.status.available)
				return fail(409, "antigravity_unavailable", "本机不能运行 agy");
			if (this.login) return fail(409, "login_busy", "已有一次进行中的登录");
			this.n += 1;
			this.login = {
				id: `lg_mock_${this.n}`,
				expiresAt: Date.now() + LOGIN_TTL,
			};
			return json({
				loginId: this.login.id,
				url: `https://accounts.google.com/o/oauth2/v2/auth?client_id=mock&state=${this.login.id}`,
				expiresAt: this.login.expiresAt,
			});
		}
		const lm = /^antigravity\/login\/([^/]+)(\/code)?$/.exec(p);
		if (lm) {
			const id = decodeURIComponent(lm[1] ?? "");
			if (!this.login || this.login.id !== id)
				return fail(404, "login_not_found", "登录不存在或已结束");
			if (!lm[2] && m === "DELETE") {
				this.login = null;
				return new Response(null, { status: 204 });
			}
			if (lm[2] && m === "POST") {
				const { code } = (await req.json()) as { code?: string };
				if (!code?.trim())
					return fail(400, "invalid_request", "授权码为空或过长");
				this.login = null;
				const now = Date.now();
				this.status = {
					...this.status,
					account: { state: "ok", email: "owner@example.com" },
					models: MODELS,
					rosterAt: now,
					quota: quota(now),
				};
				return json(this.snapshot());
			}
		}
		return null;
	}
}
