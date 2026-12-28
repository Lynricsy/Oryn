/**
 * M51「Agent 输出里的内嵌与引用」的 mock：演示回合（工具样例线程末尾）、快照 blob 与 `refs/resolve`。
 *
 * - 演示回合：主人发来一张截图（`$$IMG1$$`）与一把命名密钥（`$$SEC1$$`），agent 回复里有快照图片、快照视频、
 *   活读的 SVG（orb 上的 `assets/logo.svg`，相对路径按 orb 工作目录）、文件药丸与卡片、线程药丸与卡片、artifact 卡片、
 *   密钥药丸，以及一个不可用的 box 引用。助手条目带 `embeds`（同 orbd 的快照上报，target 是 agent 写的原文）。
 * - `GET /api/v1/blobs/{sha}`（分享页的公开 blob 同样）：只认这里的演示快照。
 * - `POST /api/v1/threads/{id}/refs/resolve`：按 mock 的线程、项目、artifact、box 解析，`self` / `current` 是别名；
 *   不存在的一律 unavailable。
 */
import type { Entry, Project, Schemas, Thread } from "../api/client";

type ThreadRef = Schemas["ThreadRef"];

const CHART_PNG =
	"iVBORw0KGgoAAAANSUhEUgAAAUAAAACgCAMAAABKfUWuAAAApVBMVEX39fK5sqrz8e716N/z1cTyzbjto3zodjr26uLwt5jr" +
	"jl3039LyzLfxwKb15tzvtJTqhVD27OT38+/upn/slmj28Ovz0b7uqIL02sz15NnqhE7xxaztnnTvsI/14NTxv6TwtpfvrYrs" +
	"mWzpgkvvzLnlekHkiFfmhVHokGHpmnDqpH/rrYzstpjtvqTuxq/w08Lw2Mrx3tLx4tjy5t7y6eLz7Obz7ukcPK+WAAAD/0lE" +
	"QVR42u3baVcaQRCFYRF0cENAQNyyavZ9+/8/Lad6iBVwEMaZ7qpbXe9ng3Oe061XIzs7nud5nud5nud5gnV2pZ8APAdsmAM2" +
	"zAEb5oANc8CGOWDDHLBhDlhZt1dV1Uc64IO6e/tFdVUf7YBLrcdzwI09jueAj7aKt7/nXwO37iFet8a/zhywGR6VMWBzPCpT" +
	"wHbwqAwB28OjMgPst4pH5QXYaxePygrwoGU8KiPA/mHbeFQ+gOX1Pey3/LLZAJbX96D1180EcHF9e81fabU8ACNdXyoLwFjX" +
	"l8oAMN71pewDRry+lHnAmNeXMg4Y9/pStgEjX1/KNGDs60sZBox/fSm7gAmuL2UWMMX1pYwCprm+lE3ARNeXMgmY6vpSBgHT" +
	"XV/KHmDC60uZA0x5fSljgGmvL2ULMPH1pUwBpr6+lCHA9NeXsgMocH0pM4AS15cyAihzfSkbgEcy15cyAdgTur6UBcBjqetL" +
	"GQA8CX4Doc+OD3hKfMOR1KdHBxyfkd9kKvYA4IDTCfmdjeWeABtwNCS/U8lHgAYchG8fJ6LPgAxYzudj2YcABuxJzr/7cAHL" +
	"+Xwk/RiwgLLzmUMFFJ7PHCag+HzmIAHl5zOHCKhgPnOAgBrmM4cHqGI+c3CAOuYzhwaoZD5zYIBa5jOHBahmPnNIgIrmMwcE" +
	"qGk+cziAquYzBwOoaz5zKIDK5jMHAqhtPnMYgOrmMwcBqG8+cwiACuczpx9Q5Xzm1APqnM+cdkCl85lTDqh1PnO6AWda5zOn" +
	"GXB6rnY+c4oB54Xe+cypBRyX75yZSLx1oU5aAS8ug9+V9HNsTCngVeC7vJB+js2pBOxPynfOqF3P/6URsBwvxVz6ObZKH+Bi" +
	"vJxr/eF3JXWAi/Eyk36ObVMGiDJeOF2AMOOFUwWIM144RYBI44XTAwg1XjgtgGDjhVMCiDZeOBWAeOOF0wAIOF44BYCI44UT" +
	"B8QcL5w0IOh44WQBYccLJwqIO144QUDk8cLJAUKPF04MEHu8cEKA6OOFEwGcX6OPFy494Kj8g13s8cKlBvx3+MDHC5cU8P7w" +
	"FcWJ0j95rl1CQD581xa++C1KBWjx8IXSANo8fKEEgGYPXyg6oOHDF4oLaPvwhWICWj98oWiAGRy+UCTALA5fKAZgLocv1D5g" +
	"Pocv1DLgNKfDF2oNcDyY3QyLrA5fqA3AZbt8Dl+oIeADu5wOX+jpgBV2xfBmZuLXzDV6EuAauwH+fxHVry6g261UA9DtqtoW" +
	"0O3WtAQ4no76F8/mvb2r5y9e7r86fF1U53Zc53YDlts9XuduOzi3W1PH276q7xdv7u57++79h4+fPn+5/frt+4+fv37/2fWW" +
	"kz7tnud5nud5nnB/AY+iQxCQEkjUAAAAAElFTkSuQmCC";

const DEMO_WEBM =
	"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";

const SHOT_PNG =
	"iVBORw0KGgoAAAANSUhEUgAAAMgAAAB4CAMAAACATE3ZAAAAe1BMVEXf5/Lb5PDa4+/X4e7V3+3T3ezT3evQ2+rP2unp7vX5" +
	"+vz////M1+fL1+fH1OXH0+XE0ePD0OPCz+K/zeG9y9+5yN3odjq4x923x9y2xduzxNqzw9r2+Pre5e/19/qvwNiuv9fc5O6r" +
	"vdapu9WnutOkt9KjttGgs8+fs8/fdAtXAAADuklEQVR42u2Za3eiMBCGR7y0VkREXaq92LUr9v//ws0VEkAZ9ygTs3mOkpkh" +
	"pO9z9JMFCAQC/zODwQPOByUwkB2/mPPBmblL+43b0aBG9EhziDiDKJITtcqhLiL9aFT27u2HyBOCiGv4JjIc2msX7u2HoScE" +
	"EdeAURvD2qrr4aiba/bc8HxAPPoQBBHXMEXG4lJdx/wqe2tu7TdW/sC4pb94vr6BPL+tlyITg/HYbCadXNw/vnI/6vxxa8/3" +
	"Qfdxj0EQcQ14YpcnhryKStf2fMLryaTaX+2amLNGf3Z/+7xlf3kV4eq93AdPnuCPyLMnXCcSTV9mffEyje4lMurPQrmM7iIS" +
	"9azBwX8oeJERgcdshv5MbJHYWmz6/l5JXtAiseR5rmAaMVv4e67nfKX5QNhHEqN4BhlfhG9Bz+N4SiQynWOIY0DtY9B8s9h3" +
	"C5kPLULkMZsFkSDioEjiqEhyISckyWKRyAmrFqLiEz3XK51IItC55iKZmVMCCz7lt9iiatmJOtFrQiZi5EqURBl2UWWFBRJC" +
	"ERRBJIjcSyRl6CZd8LqapKKWHZ1IWmUxcpa1KiG1WKbnejKR1mz1nGkKyxrpsh0ykSUOQO57DJEsU11Wu6t6fp9MJGvmqdc8" +
	"H2RI6ERwBJEgci+R1SrLVhbtPZ2IzMApE1kpZQUrJGQiyHxBJIj8k8i6JdHaGsIaCZnIpVBCR/LYIgY+iWw2sry80omoHGzR" +
	"iVixKWs1hQ0SMhFkviDilcivWxNElEi+yfmLIYeqsXpKEZ0kVzXvcmue55AjIRORf/71TKxyDq9IyETU38878j2MSBew3cpi" +
	"u5WV7vVA96QiWxFm+1qvRVeK4CATQeYLIm6K7HblYGfU5Zyt1CJWrpac8GayO1MzZlS05apl48AbElIRBGiRdyKP91uLfBCJ" +
	"fNxahOrH3+zWIkTfrU9sPCGyF5SzstJTsdL8/LA2c+31xeh1voaIjt4QeaP4x27ayNbMqkT2iq+vfRebz541PtfNXOdygr5t" +
	"wgf2Y3xl79VHfy6fv9ft2RpZxR748oQg4hq+iRwYenQoG3to3rcPqe831zPPHbrn1aPGeYe2XogcPCGIuAZ8M3Sjqu/youuL" +
	"c3kCe3/Lsd33db4Q8YEg4hrwxxOCiGsEEddQIscje+vCoGqb86Mxrj1W9ce+zoejJ8CxKApRqbXQvTFTY9aIV1G7Z9fWIc39" +
	"9zofCk8IIq4RRFzjjMjpymPo98OJwXdKZFEUP6r8kYW+rxfn9p9O8OMJ3oj8BUfTRD/SaN4XAAAAAElFTkSuQmCC";

export const CHART_SHA =
	"08ccdf9adc940333a1c5878714abcf1f2032668ef1b4a49460d7de200fc4a675";
export const DEMO_SHA =
	"9569ce3921b1216d4150c4098012f7deabfd8e3763675839bc348b7495347d5d";

/** 同一张图放在 orb 工作区里的那份（提问卡读它）。 */
export const chartBytes = (): Uint8Array =>
	Uint8Array.from(atob(CHART_PNG), (c) => c.charCodeAt(0));

/** 演示快照：sha → MIME 与内容（base64）。 */
const BLOBS: Readonly<Record<string, { mime: string; b64: string }>> = {
	[CHART_SHA]: { mime: "image/png", b64: CHART_PNG },
	[DEMO_SHA]: { mime: "video/webm", b64: DEMO_WEBM },
};

/**
 * `<img>` / `<video>` 直接加载的快照地址（`/api/v1/blobs/<sha>`、分享页的 `/api/v1/public/shares/<slug>/blobs/<sha>`）
 * 不经 fetch，mock 里换成 data: 地址；不是演示快照时 null。
 */
export function embedDataUrl(src: string): string | null {
	const sha =
		/\/api\/v1\/(?:public\/shares\/[0-9a-f]+\/)?blobs\/([0-9a-f]{64})$/.exec(
			src,
		)?.[1];
	const b = sha && Object.hasOwn(BLOBS, sha) ? BLOBS[sha] : undefined;
	return b ? `data:${b.mime};base64,${b.b64}` : null;
}

/** 演示快照的内容；不是演示快照时 null（调用方回 404）。 */
export function embedBlobResponse(sha: string): Response | null {
	const b = Object.hasOwn(BLOBS, sha) ? BLOBS[sha] : undefined;
	if (!b) return null;
	const bytes = Uint8Array.from(atob(b.b64), (c) => c.charCodeAt(0));
	return new Response(bytes, {
		headers: {
			"Content-Type": b.mime,
			"Cache-Control": "private, max-age=31536000, immutable",
		},
	});
}

/** 演示回合接在 `prev` 之后（同一会话文件、seq 与父链续上）。 */
export function embedDemoEntries(
	prev: Entry | undefined,
	ids: { mainThread: string; artifact: string },
): Entry[] {
	const file = prev?.file ?? "session.jsonl";
	let seq = prev?.seq ?? 0;
	let parent = prev?.entryId;
	const t0 = (prev?.ts ?? Date.now()) + 60_000;
	const push = (id: string, ts: number, message: Record<string, unknown>) => {
		const e: Entry = {
			seq: ++seq,
			file,
			entryId: id,
			parentId: parent,
			type: "message",
			ts,
			payload: {
				type: "message",
				id,
				parentId: parent ?? null,
				timestamp: new Date(ts).toISOString(),
				message: { ...message, timestamp: ts },
			},
		};
		parent = id;
		return e;
	};
	const user = push("emb00001", t0, {
		role: "user",
		content: [
			{
				type: "text",
				text: "这是登录页现在的样子 [Image #1]，部署用 @s:deploy-token。做完把成果直接贴给我看。",
			},
			{ type: "image", data: SHOT_PNG, mimeType: "image/png" },
		],
		richText: [
			"这是登录页现在的样子 ",
			{ type: "image", n: 1, ref: 1 },
			"，部署用 ",
			{ type: "secret", id: "deploy-token", n: 1 },
			"。做完把成果直接贴给我看。",
		],
	});
	const text = [
		"做完了，退避曲线如下：",
		"",
		"![退避曲线](out/backoff-chart.png)",
		"",
		"断线重连的录屏：",
		"",
		"![重连录屏](/tmp/reconnect.webm)",
		"",
		"入口在 [main.ts](src/main.ts)，logo ![logo](assets/logo.svg) 没动。说明文档：",
		"",
		"[README.md](README.md)",
		"",
		`接着 [主线程](oryn://thread/${ids.mainThread}) 的方案做的：`,
		"",
		`<oryn://thread/${ids.mainThread}>`,
		"",
		"页面也更新了：",
		"",
		`<oryn://artifact/${ids.artifact}>`,
		"",
		"部署用的是 $$SEC1$$；你发来的截图：",
		"",
		"$$IMG1$$",
		"",
		"旧的 [legacy box](oryn://box/legacy-1) 已经不在了。",
	].join("\n");
	const reply = push("emb00002", t0 + 30_000, {
		role: "assistant",
		content: [{ type: "text", text }],
		api: "anthropic-messages",
		provider: "anthropic",
		model: "claude-sonnet-5",
		usage: {
			input: 9200,
			output: 410,
			cacheRead: 0,
			cacheWrite: 0,
			totalTokens: 9610,
			cost: {
				input: 0.01,
				output: 0.01,
				cacheRead: 0,
				cacheWrite: 0,
				total: 0.02,
			},
		},
		stopReason: "stop",
	});
	reply.embeds = [
		{
			target: "out/backoff-chart.png",
			sha256: CHART_SHA,
			size: 1257,
			mime: "image/png",
		},
		{
			target: "/tmp/reconnect.webm",
			sha256: DEMO_SHA,
			size: 6021,
			mime: "video/webm",
		},
	];
	return [user, reply];
}

export interface RefsDeps {
	threads: ReadonlyMap<string, Thread>;
	projects: readonly Project[];
	artifact(id: string): Schemas["Artifact"] | undefined;
	box(name: string): { name: string; desired: string } | undefined;
	item(n: number): { title: string; status: string } | undefined;
}

/** `refs/resolve` 的 mock：与请求按位置一一对应。 */
export function resolveMockRefs(
	threadId: string,
	refs: readonly string[],
	deps: RefsDeps,
): ThreadRef[] {
	const self = deps.threads.get(threadId);
	return refs.map((ref): ThreadRef => {
		const m = /^oryn:\/\/([a-z]+)\/([^?#]+)(?:\?v=(\d+))?$/.exec(ref);
		const kind = m?.[1] ?? "";
		const id = m?.[2] ?? "";
		const no: ThreadRef = { ref, kind, status: "unavailable" };
		switch (kind) {
			case "thread": {
				const t = deps.threads.get(id === "self" ? threadId : id);
				return t
					? {
							ref,
							kind,
							status: "ok",
							id: t.id,
							title: t.title,
							state: t.state,
							href: `/t/${t.id}`,
						}
					: no;
			}
			case "project": {
				const pid = id === "current" ? self?.projectId : id;
				const p = deps.projects.find((x) => x.id === pid);
				return p
					? {
							ref,
							kind,
							status: "ok",
							id: p.id,
							title: p.name,
							detail: p.github?.fullName,
							href: `/projects/${p.id}`,
						}
					: no;
			}
			case "artifact": {
				const a = deps.artifact(id);
				const version = m?.[3] ? Number(m[3]) : a?.version;
				return a
					? {
							ref,
							kind,
							status: "ok",
							id: a.id,
							title: a.title,
							detail: `${a.kind} · v${version}`,
							href: `/artifacts/${a.id}`,
							version,
						}
					: no;
			}
			case "box": {
				const b = deps.box(id);
				return b
					? {
							ref,
							kind,
							status: "ok",
							id: b.name,
							title: b.name,
							state: b.desired,
							href: `/boxes/${b.name}`,
						}
					: no;
			}
			case "item": {
				const it = deps.item(Number(id));
				return it
					? {
							ref,
							kind,
							status: "ok",
							id,
							title: it.title,
							state: it.status,
							href: `/items/${id}`,
						}
					: no;
			}
			case "secret":
				// 密钥只回 id 与作用域（值从不出现）；mock 认对话密钥形如 deploy-token 的命名
				return /^[a-z0-9][a-z0-9._-]{0,63}$/.test(id)
					? { ref, kind, status: "ok", id, title: id, detail: "project" }
					: no;
			case "model":
				return id.includes("/")
					? {
							ref,
							kind,
							status: "ok",
							id,
							title: id.split("/").at(-1),
							detail: id.split("/")[0],
						}
					: no;
			default:
				return no;
		}
	});
}
