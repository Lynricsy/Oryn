/**
 * 输入框草稿跨设备同步（`composer-sync.ts`）对着一个按控制面规则应答的假服务端：
 * 本机没改动时远端更新直接接续；有未保存改动时不被覆盖，过期保存成为冲突副本、输入框换成主草稿，由主人插到光标处
 * （占位撞号重编、附件并入）；发送认领后发出的内容不写回，发送失败放回的草稿基于发出的版本照常保存。
 */
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Attachment } from "../lib/attachments";
import { composerDeviceId } from "../lib/composer-device";
import { encodeSyncState } from "../lib/composer-sync-state";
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
import {
	type ComposerConflict,
	claimComposerSend,
	endComposerSend,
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
	};
	const draft = () => ({
		rev: s.row.rev,
		text: s.row.text,
		state: s.row.state,
		updatedAt: 1,
		conflicts: s.conflicts,
		withheld: { rev: 0, items: [], redactions: [], recalls: [] },
	});
	const fetchMock = vi.fn(
		async (input: Request | string, init?: RequestInit) => {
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
			if (same) return Response.json({ saved: true, draft: draft() });
			if (body.baseRev === r.rev || continues) {
				s.row = { ...r, rev: r.rev + 1, text: body.text, state: body.state };
				return Response.json({ saved: true, draft: draft() });
			}
			s.conflicts = [
				...s.conflicts.filter((c) => c.device !== body.device),
				{
					id: `tcc_${s.puts.length}`,
					device: body.device,
					text: body.text,
					state: body.state,
					baseRev: body.baseRev,
					createdAt: s.puts.length,
				},
			];
			return Response.json({ saved: false, draft: draft() });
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
	};
	onComposerDraftEvent({
		type: "composer.draft",
		threadId: T,
		rev: server.s.row.rev,
		device: "devB",
		cause: "saved",
	});
}

async function settle() {
	await vi.advanceTimersByTimeAsync(600);
}

beforeEach(() => {
	vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
	server = fakeServer();
	vi.stubGlobal("fetch", server.fetchMock);
	resetComposerDrafts();
	resetComposerSync();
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

		const sent = { text: "明天开会", tokens: [], attachments: [] };
		expect(claimComposerSend(T, sent)).toEqual({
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
		endComposerSend(T);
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
		claimComposerSend(T, { text: "第一条", tokens: [], attachments: [] });
		server.s.row = { ...server.s.row, rev: 2, text: "" };
		patchComposerDraft(T, { text: "" });
		endComposerSend(T);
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

	it("存不到服务端时刷新先问；存好之后不问", async () => {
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
		expect(losesOnUnload()).toBe(true);
		vi.stubGlobal("fetch", server.fetchMock);
		await vi.advanceTimersByTimeAsync(1200);
		expect(server.s.row.text).toBe("断网时写的");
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
