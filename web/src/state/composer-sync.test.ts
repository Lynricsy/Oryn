/**
 * 输入框草稿跨设备同步（`composer-sync.ts`）对着一个按控制面规则应答的假服务端：
 * 本机没改动时远端更新直接接续；有未保存改动时不被覆盖，过期保存成为冲突副本、输入框换成主草稿，由主人插到光标处
 * （占位撞号重编、附件并入）；发送认领后发出的内容不写回，发送失败放回的草稿基于发出的版本照常保存。
 */
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Attachment } from "../lib/attachments";
import { composerDeviceId } from "../lib/composer-device";
import {
	encodeSyncState,
	type SyncedAttachment,
} from "../lib/composer-sync-state";
import {
	type ComposerToken,
	expandTokens,
	pasteDisplay,
	tokensInText,
} from "../lib/composer-tokens";
import { losesOnUnload } from "../lib/leave-page";
import {
	getComposerDraft,
	patchComposerDraft,
	resetComposerDrafts,
	takeComposerRestores,
} from "./composer-drafts";
import { setJournalSession } from "./composer-journal";
import {
	type ComposerConflict,
	claimComposerSend,
	ensureComposerSync,
	insertComposerConflict,
	onComposerDraftEvent,
	resetComposerSync,
} from "./composer-sync";

const T = "T-1";

interface Row {
	rev: number;
	text: string;
	state: string;
	device?: string;
	sentRev: number;
	sentDevice: string;
	clearedRev: number;
}

/** 假服务端：保存规则同 internal/threads/composer_drafts.go。 */
function fakeServer() {
	const s = {
		row: {
			rev: 0,
			text: "",
			state: "",
			sentRev: 0,
			sentDevice: "",
			clearedRev: 0,
		} as Row,
		conflicts: [] as ComposerConflict[],
		puts: [] as { baseRev: number; text: string; keepalive: boolean }[],
		deleted: [] as string[],
		/** 页面在应答到达之前就没了：保存照常写入，应答永远不来 */
		silent: false,
		down: false,
	};
	const draft = () => ({
		rev: s.row.rev,
		text: s.row.text,
		state: s.row.state,
		device: s.row.device,
		sentRev: s.row.sentDevice ? s.row.sentRev : undefined,
		sentDevice: s.row.sentDevice || undefined,
		updatedAt: 1,
		conflicts: s.conflicts,
		withheld: { rev: 0, items: [], redactions: [], recalls: [] },
	});
	const fetchMock = vi.fn(
		async (input: Request | string, init?: RequestInit) => {
			if (s.down) throw new TypeError("Failed to fetch");
			const req =
				input instanceof Request
					? input
					: new Request(new URL(input, location.origin), init);
			const url = new URL(req.url);
			if (req.method === "GET") return Response.json(draft());
			if (req.method === "DELETE") {
				const id = url.pathname.split("/").pop() ?? "";
				s.deleted.push(id);
				s.conflicts = s.conflicts.filter((c) => c.id !== id);
				return new Response(null, { status: 204 });
			}
			const body = (await req.json()) as {
				baseRev: number;
				text: string;
				state: string;
				device: string;
				replaces?: string;
			};
			s.puts.push({
				baseRev: body.baseRev,
				text: body.text,
				keepalive: req.keepalive,
			});
			const r = s.row;
			const same = body.text === r.text && body.state === r.state;
			const continues =
				r.clearedRev !== 0 &&
				r.rev === r.clearedRev &&
				body.baseRev === r.sentRev &&
				body.device === r.sentDevice;
			const answer = (saved: boolean, conflictId?: string) =>
				s.silent
					? new Promise<Response>(() => {})
					: Response.json({ saved, conflictId, draft: draft() });
			if (same) return answer(true);
			if (body.baseRev === r.rev || continues) {
				s.row = {
					...r,
					rev: r.rev + 1,
					text: body.text,
					state: body.state,
					device: body.device,
				};
				s.conflicts = s.conflicts.filter(
					(c) => c.text !== body.text || c.state !== body.state,
				);
				return answer(true);
			}
			if (body.text === "" && body.state === "") return answer(false);
			s.conflicts = [
				...s.conflicts.filter(
					(c) =>
						c.id !== body.replaces &&
						(c.text !== body.text || c.state !== body.state),
				),
				{
					id: `tcc_${s.puts.length}`,
					device: body.device,
					text: body.text,
					state: body.state,
					baseRev: body.baseRev,
					createdAt: s.puts.length,
				},
			];
			return answer(false, `tcc_${s.puts.length}`);
		},
	);
	return { s, fetchMock };
}

let server: ReturnType<typeof fakeServer>;

/** 别的设备写入了一版并推送。 */
function remoteSave(text: string, state = "") {
	server.s.row = {
		...server.s.row,
		rev: server.s.row.rev + 1,
		text,
		state,
		device: "devB",
	};
	onComposerDraftEvent({
		type: "composer.draft",
		threadId: T,
		rev: server.s.row.rev,
		device: "devB",
		cause: "saved",
	});
}

/** 刷新：内存里的都没了，重新打开同一个线程；`tag` 是重开时的会话。 */
async function reopen(tag = "s1") {
	resetComposerSync();
	resetComposerDrafts();
	server.s.silent = false;
	server.s.down = false;
	setJournalSession(tag);
	ensureComposerSync(T);
	await settle();
}

const stored = () => JSON.stringify({ ...localStorage });

const image = (key: string): SyncedAttachment => ({
	key,
	name: `${key}.png`,
	size: 1,
});

async function settle() {
	await vi.advanceTimersByTimeAsync(600);
}

beforeEach(() => {
	vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
	server = fakeServer();
	vi.stubGlobal("fetch", server.fetchMock);
	resetComposerSync();
	resetComposerDrafts();
	localStorage.clear();
	setJournalSession("s1");
});

afterEach(() => {
	vi.useRealTimers();
	vi.unstubAllGlobals();
});

describe("composer-sync", () => {
	it("打开时带出别的设备的草稿；本机没改动时远端更新直接接续，接着打的字基于新版本保存", async () => {
		server.s.row.rev = 1;
		server.s.row.text = "明天";
		ensureComposerSync(T);
		await settle();
		expect(getComposerDraft(T).text).toBe("明天");

		remoteSave("明天开会");
		await settle();
		expect(getComposerDraft(T).text).toBe("明天开会");
		expect(server.s.puts).toEqual([]);

		patchComposerDraft(T, { text: "明天开会吧" });
		await settle();
		expect(server.s.puts).toEqual([
			{ baseRev: 2, text: "明天开会吧", keepalive: false },
		]);
		expect(server.s.row).toMatchObject({ rev: 3, text: "明天开会吧" });
	});

	it("有未保存的改动时远端更新不覆盖；过期保存成冲突副本、输入框换成主草稿，插到光标处后照常保存", async () => {
		ensureComposerSync(T);
		await settle();
		// 本机在空稿上打「开会」，还没保存时另一台设备写了「明天」
		patchComposerDraft(T, { text: "开会" });
		remoteSave("明天");
		await vi.advanceTimersByTimeAsync(0);
		expect(getComposerDraft(T).text).toBe("开会");

		await settle();
		expect(server.s.puts[0]).toMatchObject({ baseRev: 0, text: "开会" });
		expect(server.s.row.text).toBe("明天");
		expect(getComposerDraft(T).text).toBe("明天");
		const [copy] = server.s.conflicts;
		expect(copy).toMatchObject({ device: composerDeviceId(), text: "开会" });

		// 主人把副本插到「明天」之后：顺序由主人决定，不由请求先后决定
		const at = insertComposerConflict(T, copy as ComposerConflict, 2);
		expect(at).toBe(4);
		expect(getComposerDraft(T).text).toBe("明天开会");
		await settle();
		expect(server.s.deleted).toEqual([copy?.id]);
		expect(server.s.row).toMatchObject({ rev: 2, text: "明天开会" });
	});

	it("有未保存的改动时主草稿被别的设备发出、清空：输入框照旧，基于新版本重存", async () => {
		server.s.row.rev = 1;
		server.s.row.text = "明天";
		ensureComposerSync(T);
		await settle();
		patchComposerDraft(T, { text: "明天开会" });
		remoteSave("");
		await settle();
		expect(getComposerDraft(T).text).toBe("明天开会");
		expect(server.s.puts.map((p) => p.baseRev)).toEqual([1, 2]);
		expect(server.s.row).toMatchObject({ rev: 3, text: "明天开会" });
	});

	it("插入冲突副本：撞号的占位重新编号、正文跟着改写，副本里的附件按 key 并入附件条", async () => {
		const mine: ComposerToken = {
			kind: "paste",
			display: pasteDisplay(1),
			n: 1,
			text: "本机粘贴",
			wrapped: true,
		};
		const theirs: ComposerToken = { ...mine, text: "那边粘贴" };
		const file: Attachment = {
			id: "att_d",
			name: "d.pdf",
			mime: "application/pdf",
			size: 3,
			sha256: "0".repeat(64),
			createdAt: 0,
		};
		patchComposerDraft(T, { text: `看 ${pasteDisplay(1)}`, tokens: [mine] });
		const c: ComposerConflict = {
			id: "tcc_1",
			device: "devB",
			text: ` 还有 ${pasteDisplay(1)}`,
			state: encodeSyncState(
				[theirs],
				[{ key: "att-b-1", name: "d.pdf", size: 3, attachment: file }],
			),
			baseRev: 0,
			createdAt: 1,
		};
		insertComposerConflict(T, c, getComposerDraft(T).text.length);
		const d = getComposerDraft(T);
		expect(d.text).toBe(`看 ${pasteDisplay(1)} 还有 ${pasteDisplay(2)}`);
		expect(
			tokensInText(d.text, d.tokens).map((t) =>
				t.kind === "paste" ? t.text : "",
			),
		).toEqual(["本机粘贴", "那边粘贴"]);
		expect(d.attachments.map((a) => a.key)).toEqual(["att-b-1"]);
		expect(takeComposerRestores(T)).toEqual([
			{ kind: "sync", items: d.attachments },
		]);
	});

	it("光标停在折叠粘贴的占位中间时插入冲突副本：插到占位边上，粘贴原文不丢", () => {
		const paste: ComposerToken = {
			kind: "paste",
			display: pasteDisplay(1),
			n: 1,
			text: "很长的日志原文",
			wrapped: false,
		};
		const text = `看 ${pasteDisplay(1)}`;
		patchComposerDraft(T, { text, tokens: [paste] });
		const c: ComposerConflict = {
			id: "tcc_1",
			device: "devB",
			text: "开会",
			state: "",
			baseRev: 0,
			createdAt: 1,
		};
		const inside = text.indexOf("#");
		const at = insertComposerConflict(T, c, inside);
		const d = getComposerDraft(T);
		expect(d.text).toBe(`${text}开会`);
		expect(at).toBe(d.text.length);
		expect(expandTokens(d.text, d.tokens)).toBe("看 很长的日志原文开会");
	});

	it("发送：认领发出的那一版，途中与清空后都不把它写回；失败放回的草稿基于发出的版本照常保存", async () => {
		server.s.row.rev = 1;
		server.s.row.text = "明天开会";
		ensureComposerSync(T);
		await settle();

		const sent = { text: "明天开会", tokens: [], attachments: [], kept: [] };
		const { claim, end } = claimComposerSend(T, sent);
		expect(claim).toEqual({
			rev: 1,
			device: composerDeviceId(),
			edited: false,
		});
		// 控制面认领：清空并推送
		server.s.row = {
			...server.s.row,
			rev: 2,
			text: "",
			sentRev: 1,
			sentDevice: composerDeviceId(),
			clearedRev: 2,
		};
		onComposerDraftEvent({
			type: "composer.draft",
			threadId: T,
			rev: 2,
			device: composerDeviceId(),
			cause: "sent",
		});
		await settle();
		expect(server.s.puts).toEqual([]);
		expect(getComposerDraft(T).text).toBe("明天开会");

		// 失败：输入区放回原文（应答前没清空），结束发送后保存；控制面允许发出设备基于发出的版本接着保存
		end();
		await settle();
		expect(server.s.puts).toEqual([
			{ baseRev: 1, text: "明天开会", keepalive: false },
		]);
		expect(server.s.row).toMatchObject({ rev: 3, text: "明天开会" });
		expect(server.s.conflicts).toEqual([]);
	});

	it("发送成功清空后：输入框是空的、没有保存请求，基准跟到清空后的版本", async () => {
		server.s.row.rev = 1;
		server.s.row.text = "第一条";
		ensureComposerSync(T);
		await settle();
		const { end } = claimComposerSend(T, {
			text: "第一条",
			tokens: [],
			attachments: [],
			kept: [],
		});
		server.s.row = { ...server.s.row, rev: 2, text: "" };
		patchComposerDraft(T, { text: "" });
		end();
		onComposerDraftEvent({
			type: "composer.draft",
			threadId: T,
			rev: 2,
			device: composerDeviceId(),
			cause: "sent",
		});
		await settle();
		patchComposerDraft(T, { text: "第二条" });
		await settle();
		expect(server.s.puts).toEqual([
			{ baseRev: 2, text: "第二条", keepalive: false },
		]);
	});

	it("页面关掉时当场发出，不等任何微任务（之后脚本不再执行）", async () => {
		ensureComposerSync(T);
		await settle();
		patchComposerDraft(T, { text: "刚打的字" });
		const before = server.fetchMock.mock.calls.length;
		window.dispatchEvent(new Event("pagehide"));
		expect(server.fetchMock.mock.calls.length).toBe(before + 1);
	});

	it("存不到服务端、本机也没有底稿时刷新先问；存好之后不问", async () => {
		ensureComposerSync(T);
		await settle();
		expect(losesOnUnload()).toBe(false);
		// 平时关页面前会存好，不打扰
		patchComposerDraft(T, { text: "断网时写的" });
		expect(losesOnUnload()).toBe(false);
		vi.stubGlobal("fetch", async () => {
			throw new TypeError("Failed to fetch");
		});
		await vi.advanceTimersByTimeAsync(600);
		setJournalSession(null);
		expect(losesOnUnload()).toBe(true);
		vi.stubGlobal("fetch", server.fetchMock);
		await vi.advanceTimersByTimeAsync(1200);
		expect(server.s.row.text).toBe("断网时写的");
		expect(losesOnUnload()).toBe(false);
	});

	it("改完还没发出就刷新：重开后还在，随后存到服务端，本机不再留底", async () => {
		server.s.row = { ...server.s.row, rev: 3, text: "旧稿" };
		ensureComposerSync(T);
		await settle();
		// 关页面时发出的那次没能送到
		server.s.down = true;
		patchComposerDraft(T, { text: "旧稿，刚粘贴的一大段" });
		expect(losesOnUnload()).toBe(false);
		await reopen();
		expect(getComposerDraft(T).text).toBe("旧稿，刚粘贴的一大段");
		expect(server.s.row.text).toBe("旧稿，刚粘贴的一大段");
		expect(stored()).not.toContain("刚粘贴");
	});

	it("保存在途时又改，随后刷新：以最后写的为准，不把自己那次保存当成别人的改动", async () => {
		for (const last of ["第一句，第二句", "第一", ""]) {
			server.s.row = { ...server.s.row, rev: 1, text: "", device: "devB" };
			await reopen();
			server.s.silent = true;
			patchComposerDraft(T, { text: "第一句" });
			await settle();
			expect(server.s.row.text).toBe("第一句");
			patchComposerDraft(T, { text: last });
			await reopen();
			expect(getComposerDraft(T).text).toBe(last);
			expect(server.s.row.text).toBe(last);
			expect(server.s.conflicts).toEqual([]);
		}
	});

	it("应答丢了、接着写：不会和自己存上的那版冲突", async () => {
		ensureComposerSync(T);
		await settle();
		const lost = server.fetchMock;
		vi.stubGlobal("fetch", async (...args: Parameters<typeof lost>) => {
			await lost(...args);
			throw new TypeError("Failed to fetch");
		});
		patchComposerDraft(T, { text: "第一句" });
		await vi.advanceTimersByTimeAsync(510);
		patchComposerDraft(T, { text: "第一句，第二句" });
		vi.stubGlobal("fetch", server.fetchMock);
		await vi.advanceTimersByTimeAsync(1500);
		expect(getComposerDraft(T).text).toBe("第一句，第二句");
		expect(server.s.row.text).toBe("第一句，第二句");
		expect(server.s.conflicts).toEqual([]);
	});

	it("保存在途时删了图，随后刷新：删掉的附件不回来", async () => {
		ensureComposerSync(T);
		await settle();
		server.s.silent = true;
		patchComposerDraft(T, {
			text: "看图",
			attachments: [image("a"), image("b")],
		});
		await settle();
		patchComposerDraft(T, { attachments: [image("b")] });
		await reopen();
		expect(getComposerDraft(T).attachments.map((a) => a.key)).toEqual(["b"]);
		expect(server.s.row.state).not.toContain("a.png");
	});

	it("草稿接口取不到时刷新：文字先放回，取到之后存上；带图的等取到不可发送记录才放回", async () => {
		ensureComposerSync(T);
		await settle();
		server.s.down = true;
		patchComposerDraft(T, { text: "断网写的" });
		await settle();
		resetComposerSync();
		resetComposerDrafts();
		setJournalSession("s1");
		ensureComposerSync(T);
		await settle();
		expect(getComposerDraft(T).text).toBe("断网写的");
		patchComposerDraft(T, { attachments: [image("a")] });
		resetComposerSync();
		resetComposerDrafts();
		setJournalSession("s1");
		ensureComposerSync(T);
		await settle();
		expect(getComposerDraft(T).attachments).toEqual([]);
		server.s.down = false;
		await vi.advanceTimersByTimeAsync(5000);
		expect(getComposerDraft(T).attachments.map((a) => a.key)).toEqual(["a"]);
		expect(server.s.row.text).toBe("断网写的");
	});

	it("刷新期间别的设备改了草稿：主草稿不动，没存上的另存一份供取回", async () => {
		server.s.row = { ...server.s.row, rev: 1, text: "开头" };
		ensureComposerSync(T);
		await settle();
		server.s.down = true;
		patchComposerDraft(T, { text: "开头，电脑写的" });
		server.s.row = {
			...server.s.row,
			rev: 2,
			text: "开头，手机写的",
			device: "devB",
		};
		await reopen();
		await settle();
		expect(getComposerDraft(T).text).toBe("开头，手机写的");
		expect(server.s.row.text).toBe("开头，手机写的");
		expect(server.s.conflicts.map((c) => c.text)).toEqual(["开头，电脑写的"]);
		expect(stored()).not.toContain("电脑写的");
	});

	it("连着冲突两次：两份都能取回；接着写的同一份不会多出半截", async () => {
		ensureComposerSync(T);
		await settle();
		for (const [i, mine] of ["第一份", "第二份"].entries()) {
			server.s.row = {
				...server.s.row,
				rev: server.s.row.rev + 1,
				text: `手机 ${i}`,
				device: "devB",
			};
			patchComposerDraft(T, { text: mine });
			await settle();
			expect(getComposerDraft(T).text).toBe(`手机 ${i}`);
		}
		expect(server.s.conflicts.map((c) => c.text)).toEqual(["第一份", "第二份"]);
	});

	it("发送途中刷新：送到了的不回来，没送到的放回；说不清的另存一份", async () => {
		const send = async (text: string) => {
			patchComposerDraft(T, { text });
			claimComposerSend(T, { text, tokens: [], attachments: [], kept: [] });
		};
		ensureComposerSync(T);
		await settle();
		await send("已送到的消息");
		server.s.row = {
			...server.s.row,
			rev: 1,
			sentRev: 0,
			sentDevice: composerDeviceId(),
			clearedRev: 1,
		};
		await reopen();
		expect(getComposerDraft(T).text).toBe("");
		expect(server.s.conflicts).toEqual([]);

		await send("没送到的消息");
		await reopen();
		await settle();
		expect([
			getComposerDraft(T).text,
			...server.s.conflicts.map((c) => c.text),
		]).toContain("没送到的消息");
	});

	it("断网时第一次打开就发送、随后刷新：没有版本可认领，照样找得回来", async () => {
		server.s.down = true;
		ensureComposerSync(T);
		await settle();
		patchComposerDraft(T, { text: "隧道里写的" });
		const { claim } = claimComposerSend(T, {
			text: "隧道里写的",
			tokens: [],
			attachments: [],
			kept: [],
		});
		expect(claim).toBeUndefined();
		patchComposerDraft(T, { text: "" });
		await reopen();
		await settle();
		expect([
			getComposerDraft(T).text,
			...server.s.conflicts.map((c) => c.text),
		]).toContain("隧道里写的");
	});

	it("底稿只属于这次登录：退出后不留、也不再写，换了会话不放回；离开前照样先问", async () => {
		ensureComposerSync(T);
		await settle();
		server.s.down = true;
		patchComposerDraft(T, { text: "上一个会话写的" });
		expect(stored()).toContain("上一个会话写的");
		setJournalSession(null);
		expect(stored()).not.toContain("上一个会话写的");
		expect(losesOnUnload()).toBe(true);
		expect(stored()).not.toContain("上一个会话写的");
		setJournalSession("s1");
		expect(losesOnUnload()).toBe(false);
		await reopen("s2");
		expect(getComposerDraft(T).text).toBe("");
		expect(stored()).not.toContain("上一个会话写的");
	});

	it.each([
		"把v2接口的超时改成30秒，然后重新部署一次",
		"帮我看下PR365的改动有没有问题，重点看composer部分",
		"用python写个脚本，把data目录下2024年的csv合并成一个",
		"登录页在iPhone15上按钮被挡住了，麻烦修一下",
		"日本語のテキストにabc123を入れて長い文章にする",
	])("普通句子不当成密钥，在途时续写再刷新也都在：%s", async (text) => {
		ensureComposerSync(T);
		await settle();
		server.s.silent = true;
		patchComposerDraft(T, { text: text.slice(0, 6) });
		await vi.advanceTimersByTimeAsync(600);
		patchComposerDraft(T, { text });
		expect(losesOnUnload()).toBe(false);
		server.s.silent = false;
		await reopen();
		expect(getComposerDraft(T).text).toBe(text);
	});

	it("认出密钥的、本机存不下的：不留底，刷新前先问", async () => {
		ensureComposerSync(T);
		await settle();
		const secret = `ghp_${"a1B2".repeat(10)}`;
		patchComposerDraft(T, { text: `用这个 ${secret} 登录` });
		expect(stored()).not.toContain(secret);
		expect(losesOnUnload()).toBe(true);
		await settle();
		expect(losesOnUnload()).toBe(false);

		const full = vi
			.spyOn(Storage.prototype, "setItem")
			.mockImplementation(() => {
				throw new DOMException("full", "QuotaExceededError");
			});
		patchComposerDraft(T, { text: "存储满了" });
		expect(losesOnUnload()).toBe(true);
		full.mockRestore();
		expect(losesOnUnload()).toBe(false);
	});

	it("切走页面时立刻发出待发保存（keepalive），不等防抖", async () => {
		ensureComposerSync(T);
		await settle();
		patchComposerDraft(T, { text: "锁屏前打的字" });
		window.dispatchEvent(new Event("pagehide"));
		await vi.advanceTimersByTimeAsync(0);
		expect(server.s.puts).toEqual([
			{ baseRev: 0, text: "锁屏前打的字", keepalive: true },
		]);
	});
});
