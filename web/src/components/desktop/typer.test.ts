/** 打汉字：等远端取走才发后面的键，排着的并成一段，终端换粘贴键，停手后还原剪贴板。 */
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { KEYSYM } from "./keysym";
import { FINISH_MS, RESTORE_MS, Typer } from "./typer";

const V = 0x76;
const A = 0x61;

function setup(opts: { clipboard?: string | null; terminal?: boolean } = {}) {
	const log: unknown[] = [];
	let take = () => {};
	const typer = new Typer({
		key: (sym, down) =>
			log.push(down === undefined ? sym : `${sym}${down ? "↓" : "↑"}`),
		offer: (text) => {
			log.push(text);
			return new Promise((done) => {
				take = done;
			});
		},
		restore: (text) => log.push(`放回 ${text}`),
		clipboard: () => opts.clipboard ?? null,
		terminal: () => opts.terminal ?? false,
	});
	const settle = async (ms = 100) => {
		await vi.advanceTimersByTimeAsync(ms);
	};
	return {
		typer,
		log,
		settle,
		take: async () => {
			take();
			await settle();
		},
	};
}

const PASTE = [`${KEYSYM.Control_L}↓`, V, `${KEYSYM.Control_L}↑`];

describe("Typer", () => {
	beforeEach(() => {
		vi.useFakeTimers();
	});
	afterEach(() => {
		vi.useRealTimers();
	});

	it("没有字在贴时，按键马上发", () => {
		const { typer, log } = setup();
		typer.key(A);
		typer.key(KEYSYM.Control_L, true);
		expect(log).toEqual([A, `${KEYSYM.Control_L}↓`]);
	});

	it("远端没取走之前，后面的键和字都等着；排着的几段字一起贴", async () => {
		const { typer, log, take, settle } = setup();
		typer.text("你好");
		typer.text("，");
		typer.text("主人");
		typer.key(KEYSYM.Return);
		await settle(1000);
		expect(log).toEqual(["你好", ...PASTE]);
		log.length = 0;
		await take();
		expect(log).toEqual(["，主人", ...PASTE]);
		log.length = 0;
		await take();
		expect(log).toEqual([KEYSYM.Return]);
	});

	it("终端里用 Ctrl+Shift+V", () => {
		const { typer, log } = setup({ terminal: true });
		typer.text("中");
		expect(log).toEqual([
			"中",
			`${KEYSYM.Control_L}↓`,
			`${KEYSYM.Shift_L}↓`,
			0x56,
			`${KEYSYM.Shift_L}↑`,
			`${KEYSYM.Control_L}↑`,
		]);
	});

	it("停手后放回原来的内容，连着打只放回一次；期间换了新内容就不动它", async () => {
		const { typer, log, take, settle } = setup({ clipboard: "原来的" });
		typer.text("一");
		await take();
		await settle(RESTORE_MS / 2);
		typer.text("二");
		await take();
		expect(log).not.toContain("放回 原来的");
		await settle(RESTORE_MS);
		expect(log.filter((x) => x === "放回 原来的")).toHaveLength(1);

		log.length = 0;
		typer.text("三");
		await take();
		typer.forget();
		await settle(RESTORE_MS * 2);
		expect(log).not.toContain("放回 原来的");
	});

	it("交出控制：排着的字先打完再放回去；已经打完的当场放回，只放一次", async () => {
		const { typer, log, take, settle } = setup({ clipboard: "原来的" });
		typer.text("一");
		typer.text("二");
		const done = vi.fn();
		void typer.finish()?.then(done);
		await take();
		expect(log).toContain("二");
		expect(done).not.toHaveBeenCalled();
		await take();
		expect(done).toHaveBeenCalledOnce();
		expect(log.at(-1)).toBe("放回 原来的");

		log.length = 0;
		typer.text("三");
		await take();
		expect(typer.finish()).toBeNull();
		await settle(RESTORE_MS * 2);
		expect(log.filter((x) => x === "放回 原来的")).toHaveLength(1);
	});

	it("交出控制时远端一直不来取：到上限就放回去，剩下的不再打", async () => {
		const { typer, log, take, settle } = setup({ clipboard: "原来的" });
		typer.text("一");
		typer.text("二");
		const done = vi.fn();
		void typer.finish()?.then(done);
		await settle(FINISH_MS - 1);
		expect(done).not.toHaveBeenCalled();
		await settle(1);
		expect(done).toHaveBeenCalledOnce();
		await take();
		await settle(RESTORE_MS * 2);
		expect(log).toEqual(["一", ...PASTE, "放回 原来的"]);
	});
});
