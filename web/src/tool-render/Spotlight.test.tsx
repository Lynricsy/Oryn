import { act, fireEvent, render, screen, within } from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ContextMenuHost } from "../components/ui/ContextMenu";
import { installContextMenu } from "../lib/context-menu/dispatch";
import { useContextTarget } from "../lib/context-menu/registry";
import { closeContextMenu } from "../lib/context-menu/store";
import { indexSpotlight, readSpotlightText } from "../lib/spotlight";
import { ToolView, type ToolViewProps } from "./ToolView";

const trace = {
	tool: "read",
	steps: ["window"],
	inChars: 560,
	inTokens: 180,
	plainChars: 430,
	plainTokens: 130,
	outChars: 60,
	outTokens: 20,
	savedTokens: 110,
	original: {
		url: "local://1.log",
		lines: 4,
		start: 1,
		heat: "-290",
		kept: [[1, 2]],
		why: "sabr",
		map: [1, 2, [3, 4], null],
	},
};

function result(spotlight: unknown, text = "实际文本") {
	return { content: [{ type: "text", text }], details: { spotlight } };
}

const host = {
	readSpotlight: async () => ({ text: "甲\n乙\n丙\n丁", truncated: false }),
};

const wrapper = ({ children }: { children: ReactNode }) => (
	<>
		<ContextMenuHost />
		{children}
	</>
);

/** 右键卡片（默认最外层卡片），返回菜单里的 Spotlight 项。 */
function menuItems(target?: Element | null): HTMLElement[] {
	const el = target ?? document.querySelector(".tv-card");
	if (!el) throw new Error("没有卡片");
	act(() => closeContextMenu());
	act(() => {
		fireEvent.contextMenu(el, { clientX: 5, clientY: 5 });
	});
	const menu = screen.queryByTestId("context-menu");
	return menu
		? [...menu.querySelectorAll<HTMLElement>('[data-menu-key^="spotlight-"]')]
		: [];
}

const notice = (target?: Element | null) => {
	const [item] = menuItems(target);
	if (!item) throw new Error("菜单里没有 Spotlight");
	return item;
};

/** 展开子菜单，返回顶部的概览卡。 */
function card(item: HTMLElement): HTMLElement {
	fireEvent.click(item);
	return within(screen.getByTestId("context-submenu")).getByRole("note");
}

function openSheet(item: HTMLElement) {
	fireEvent.click(item);
	fireEvent.click(
		within(screen.getByTestId("context-submenu")).getByRole("menuitem", {
			name: "查看剪裁详情",
		}),
	);
}

/** 像转录宿主那样在卡片根元素上登记自己的菜单。 */
function HostCard(props: ToolViewProps) {
	const ref = useContextTarget<HTMLDivElement>({
		items: () => [
			{ key: "tool", items: [{ key: "copyOutput", label: "复制输出" }] },
		],
	});
	return <ToolView {...props} rootRef={ref} />;
}

describe("Spotlight 工具记录", () => {
	let off: () => void;
	beforeEach(() => {
		off = installContextMenu();
	});
	afterEach(() => {
		off();
		act(() => closeContextMenu());
		vi.unstubAllGlobals();
	});

	it.each([
		{ name: "单条解包，仅内层有原文", outer: false, mixed: false },
		{ name: "单条解包，两层各有原文", outer: true, mixed: false },
		{
			name: "混合脚本，跳过损坏项和帮助项但保留原始下标",
			outer: true,
			mixed: true,
		},
	])("$name", async ({ outer, mixed }) => {
		const details = {
			spotlight: outer
				? {
						...trace,
						tool: "bash",
						original: { ...trace.original, url: "local://10000.log" },
					}
				: undefined,
			toolCommands: [
				...(mixed ? [null, { tool: "read", mode: "help", exitCode: 0 }] : []),
				{
					tool: "read",
					mode: "execute",
					exitCode: 0,
					args: { path: "a" },
					inner: { spotlight: trace },
				},
			],
		};
		const entry = {
			entryId: "r",
			seq: 42,
			file: "main/child.jsonl",
			type: "message",
			payload: {
				message: {
					role: "toolResult",
					toolName: "bash",
					toolCallId: "c",
					details,
				},
			},
		};
		const seq = indexSpotlight(undefined, entry, "c")?.get("c")?.seq;
		vi.stubGlobal("fetch", async (req: Request) => {
			const { pathname, searchParams } = new URL(req.url);
			const index = searchParams.get("commandIndex");
			if (
				pathname !== "/api/v1/threads/t/entries/42/spotlight" ||
				searchParams.get("variant") !== "original"
			)
				return new Response(null, { status: 404 });
			const text =
				index === (mixed ? "2" : "0")
					? "内层原文"
					: index === null && outer
						? "外层原文"
						: "错位";
			return Response.json({ text: `${text}\n乙\n丙\n丁`, truncated: false });
		});
		render(
			<ToolView
				name="bash"
				defaultOpen
				args={{ command: mixed ? "read --help; read a" : "read a" }}
				result={{ content: [{ type: "text", text: "脚本最终输出" }], details }}
				host={{
					readSpotlight: (url, signal, index) =>
						readSpotlightText(
							"t",
							seq,
							entry.file,
							details,
							url,
							signal,
							"bash",
							index,
						),
				}}
			/>,
			{ wrapper },
		);
		// 单条解包时内外两条记录都在同一张卡的菜单里；混合脚本的内层在嵌套卡上
		const inner = menuItems(document.querySelector(".tv-card .tv-card")).find(
			(item) => item.textContent?.includes("Spotlight · read"),
		);
		if (!inner) throw new Error("菜单里没有内层记录");
		openSheet(inner);
		const child = within(await screen.findByRole("dialog"));
		expect(await child.findByText("内层原文")).toBeVisible();
		if (!outer) return;
		expect(child.queryByText("脚本最终输出")).toBeNull();
		fireEvent.keyDown(window, { key: "Escape" });
		openSheet(notice());
		const shell = within(await screen.findByRole("dialog"));
		expect(await shell.findByText("外层原文")).toBeVisible();
		fireEvent.click(
			shell.getByText("模型实际收到的结果", { selector: "summary" }),
		);
		expect(shell.getByText("脚本最终输出")).toBeVisible();
	});

	it("单独派发保留外层记录，混合 plain-cap 仍显示本次节省，原文按路径高亮并转义", async () => {
		const spotlight = {
			...trace,
			tool: "bash",
			steps: ["window", "plain-cap"],
			original: { ...trace.original, path: "status.ts" },
		};
		const readSpotlight = async () => ({
			text: 'const tag = "<button>";\nreturn tag;\n// 旧值\n// 调试',
			truncated: false,
		});
		render(
			<ToolView
				name="bash"
				host={{ readSpotlight }}
				args={{ command: "read status.ts" }}
				result={{
					content: [
						{ type: "text", text: "a\nb\nc\n" },
						{ type: "text", text: "分块备注" },
					],
					details: {
						spotlight,
						toolCommands: [
							{
								tool: "read",
								mode: "execute",
								exitCode: 0,
								args: { path: "status.ts" },
							},
						],
					},
				}}
			/>,
			{ wrapper },
		);
		expect(notice()).toHaveTextContent("节省 110");
		openSheet(notice());
		const dialog = within(await screen.findByRole("dialog"));
		expect(await dialog.findByText("const")).toBeVisible();
		expect(dialog.getByText('"<button>"')).toBeVisible();
		expect(dialog.getByText("分块备注")).toBeVisible();
	});
	it.each(["holdout", "gated"])(
		"%s 单独显示实际与假设结果，原文失效仍按 map 提取假设备注",
		async (mode) => {
			const readSpotlight = async (url: string) => {
				if (url !== "local://2.log") throw new Error("expired");
				return { text: "甲\n乙\n…\n假设备注", truncated: true };
			};
			const s = {
				...trace,
				[mode]: true,
				savedTokens: mode === "gated" ? 0 : 110,
				original: { ...trace.original, shapedUrl: "local://2.log" },
				request: {
					intent: "检查异常",
					source: "read file",
					probe: "locate",
					task: "检查",
					model: "rank",
					said: "开始",
					commands: ["pwd"],
					thinking: "medium",
				},
			};
			render(
				<ToolView
					name="read"
					result={result(s, "模型收到的普通结果")}
					host={{ readSpotlight }}
				/>,
				{ wrapper },
			);
			const overview = card(notice());
			expect(overview).toHaveTextContent(
				mode === "gated" ? "为编辑保留" : "对照组",
			);
			expect(overview).toHaveTextContent("预计节省 110");
			openSheet(notice());
			const dialog = await screen.findByRole("dialog");
			expect(
				await within(dialog).findByText("原文已失效或无法读取"),
			).toBeVisible();
			expect(dialog).toHaveTextContent("模型收到的普通结果");
			expect(dialog).toHaveTextContent("假设剪裁结果");
			expect(dialog).toHaveTextContent("已截断");
			expect(within(dialog).getByText("假设备注")).toBeInTheDocument();
			fireEvent.click(within(dialog).getByText(/请求参数/));
			expect(within(dialog).getByText("pwd")).toBeVisible();
		},
	);

	it("多窗口按文件行号折叠，分数和预算使用窗口相对位置，实际备注只取 map 空位", async () => {
		const windows = [
			{ at: 0, lines: 1, start: 80, path: "a.ts" },
			{
				at: 1,
				lines: 3,
				start: 12,
				path: "b.py",
				rank: {
					parts: ["Spotlight", "overlap"],
					values: ["00zz00", "zz0000"],
					max: 1,
					cutoff: 0.75,
					budget: 30,
					used: 29,
					last: { line: 1, chars: 8 },
				},
			},
		];
		const s = { ...trace, original: { ...trace.original, windows } };
		render(
			<ToolView
				name="read"
				result={result(s, "甲\n乙\n…\n实际备注")}
				host={host}
			/>,
			{ wrapper },
		);
		openSheet(notice());
		const dialog = within(await screen.findByRole("dialog"));
		const fold = await dialog.findByRole("button", { name: /13-14/ });
		expect(fold).toHaveTextContent("第 13 行");
		expect(dialog.getByText("实际备注")).toBeInTheDocument();
		expect(dialog.queryByText("丁")).toBeNull();
		fireEvent.mouseEnter(fold);
		const hot = dialog.getByRole("tooltip");
		expect(hot).toHaveTextContent("1.00 + 0.00 = 1.00");
		expect(hot).toHaveTextContent(/第 12 行.*8 个字符/);
		fireEvent.click(fold);
		expect(dialog.getByText("丁")).toBeVisible();
		fireEvent.click(fold);
		expect(dialog.queryByText("丁")).toBeNull();
	});

	it("旧记录按 kept 折叠，原文和概览只显示前 5000 行", async () => {
		const s = {
			...trace,
			original: {
				...trace.original,
				lines: 5001,
				start: 11,
				kept: [[5000, 5001]],
				why: undefined,
			},
		};
		const readSpotlight = async () => ({
			text: `${"x\n".repeat(4999)}最后可见\n不应展示`,
			truncated: false,
		});
		render(
			<ToolView name="read" result={result(s)} host={{ readSpotlight }} />,
			{ wrapper },
		);
		openSheet(notice());
		const dialog = within(await screen.findByRole("dialog"));
		expect(await dialog.findByText("最后可见")).toBeVisible();
		expect(dialog.queryByText("不应展示")).toBeNull();
		expect(dialog.getByRole("button", { name: /11-5009/ })).toHaveAttribute(
			"aria-expanded",
			"false",
		);
		expect(dialog.getByRole("img", { name: /热度/ })).toBeVisible();
	});
	it("卡片上不直接显示，右键子菜单顶部是概览卡，打开详情后才读取文件，关闭时取消", async () => {
		const readSpotlight = vi.fn(async (_url: string, _signal: AbortSignal) =>
			host.readSpotlight(),
		);
		render(
			<ToolView name="read" result={result(trace)} host={{ readSpotlight }} />,
			{ wrapper },
		);
		// 卡片上不再直接显示记录
		expect(screen.queryByText(/Spotlight/)).toBeNull();
		expect(notice()).toHaveTextContent("节省 110");
		fireEvent.click(screen.getByRole("button", { name: /read/ }));
		const overview = card(notice());
		expect(overview).toHaveTextContent("节省 110 token");
		// 节省量 110 = 普通结果 130 − 实际 20，流向用同一基准
		expect(overview).toHaveTextContent("普通结果 130 → 20 token");
		expect(overview).toHaveTextContent("保留 2 / 4 行");
		expect(overview).toHaveTextContent("高分被删 1");
		expect(within(overview).getByRole("img", { name: /热度/ })).toBeVisible();
		expect(readSpotlight).not.toHaveBeenCalled();
		openSheet(notice());
		const dialog = await screen.findByRole("dialog");
		expect(await within(dialog).findByText("甲")).toBeVisible();
		expect(screen.queryByTestId("context-menu")).toBeNull();
		fireEvent.keyDown(window, { key: "Escape" });
		expect(screen.queryByRole("dialog")).toBeNull();
		expect(readSpotlight.mock.calls[0]?.[1].aborted).toBe(true);
	});

	it("宿主登记在同一卡片上的菜单保留，Spotlight 排在其后", () => {
		render(<HostCard name="read" result={result(trace)} host={host} />, {
			wrapper,
		});
		menuItems();
		expect(
			[
				...screen
					.getByTestId("context-menu")
					.querySelectorAll("[data-menu-key]"),
			].map((b) => b.getAttribute("data-menu-key")),
		).toEqual(["copyOutput", "spotlight-0"]);
	});

	it("不对分享、部分结果、透传、畸形记录或非本地地址给入口", () => {
		const { rerender } = render(
			<ToolView name="read" result={result(trace)} />,
			{ wrapper },
		);
		expect(menuItems()).toEqual([]);
		rerender(
			<ToolView
				name="read"
				running
				partialResult={result(trace)}
				host={host}
			/>,
		);
		expect(menuItems()).toEqual([]);
		for (const s of [
			{
				...trace,
				steps: ["none"],
				original: undefined,
				savedTokens: 0,
				outTokens: 130,
			},
			{ ...trace, savedTokens: NaN },
			{ ...trace, steps: [null] },
			{
				...trace,
				original: {
					...trace.original,
					kept: [
						[1, 4],
						[2, 3],
					],
				},
			},
			{
				...trace,
				original: { ...trace.original, url: "local://1.log/../private" },
			},
		]) {
			rerender(<ToolView name="read" result={result(s)} host={host} />);
			expect(menuItems()).toEqual([]);
		}
	});

	it("区分旧记录、规则剪裁的负收益及未采用的 plain-cap", async () => {
		const show = (s: unknown) => (
			<ToolView name="read" result={result(s)} host={host} />
		);
		const { rerender } = render(
			show({ ...trace, plainTokens: undefined, savedTokens: 160 }),
			{ wrapper },
		);
		expect(notice()).toHaveTextContent("节省 160");
		// 旧记录没有普通结果：节省量与流向都以原始输入为基准
		expect(card(notice())).toHaveTextContent("原始输入 180 → 20 token");
		rerender(
			show({ ...trace, scoreFree: true, outTokens: 137, savedTokens: -7 }),
		);
		expect(card(notice())).toHaveTextContent(/仅规则.*增加 7/);
		rerender(
			show({
				...trace,
				original: undefined,
				steps: ["window", "plain-cap"],
				cappedTokens: 125,
				cappedChars: 410,
				outTokens: 130,
				outChars: 430,
				savedTokens: 0,
			}),
		);
		expect(notice()).toHaveTextContent("未采用剪裁");
		expect(notice()).not.toHaveTextContent("节省");
		openSheet(notice());
		const dialog = await screen.findByRole("dialog");
		expect(dialog).toHaveTextContent("125 token");
		expect(dialog).toHaveTextContent("实际文本");
	});

	it("直出和嵌套工具的记录也可打开，嵌套不冒用脚本的输出", async () => {
		const { container, rerender } = render(
			<ToolView name="render_ui" result={result(trace)} host={host} />,
			{ wrapper },
		);
		expect(notice(container.firstElementChild)).toHaveTextContent("节省 110");
		rerender(
			<ToolView
				name="bash"
				defaultOpen
				args={{ command: "read a | sort" }}
				host={host}
				result={{
					content: [{ type: "text", text: "外层输出" }],
					details: {
						toolCommands: [
							{
								tool: "read",
								mode: "execute",
								exitCode: 0,
								inner: { spotlight: trace },
							},
						],
					},
				}}
			/>,
		);
		openSheet(notice(document.querySelector(".tv-card .tv-card")));
		const dialog = await screen.findByRole("dialog");
		expect(dialog).toHaveTextContent("没有记录结果文本");
		expect(dialog).not.toHaveTextContent("外层输出");
	});
});
