/** 原生页头控制器：spec 合成与截断、菜单项转换、oklch 换算、遮挡探测、接管 / 根滚动门禁 / 让位 / 回来 / 事件 / 回退，以及常量与 CSS 不漂移。 */
import { act, renderHook } from "@testing-library/react";
import {
	afterEach,
	beforeAll,
	beforeEach,
	describe,
	expect,
	it,
	type Mock,
	vi,
} from "vitest";
import type {
	NativeHeaderEvent,
	NativeHeaderMenu,
	NativeHeaderShow,
	NativeHeaderSpec,
} from "./host";
import {
	buildHeaderSpec,
	clip,
	createNativeHeader,
	findMenuItem,
	HEADER_FADE_MS,
	HEADER_HANDOFF_MS,
	HEADER_REPLY_MS,
	type HeaderEnv,
	type HeaderParts,
	type MenuSource,
	markHex,
	type NativeHeader,
	nativeItems,
	oklchHex,
	slotsCovered,
	useHeaderTheme,
	useSlotFrame,
} from "./native-header";
import type { SinkGate } from "./native-sink";

// 前端 tsconfig 不带 Node 类型（静态导入 node:fs 过不了 tsc），只声明用到的函数（同 native-tab-bar.test）；工作目录是 web/
let readFile: (path: string) => string;
beforeAll(async () => {
	const fs = (await import("node:fs" as string)) as {
		readFileSync(path: string, encoding: "utf8"): string;
	};
	readFile = (path) => fs.readFileSync(path, "utf8");
});

const FIXTURES = "src-tauri/plugins/oryn-mobile/fixtures";
const fixture = <T>(name: string): T =>
	JSON.parse(readFile(`${FIXTURES}/${name}`)) as T;

const KEY = "T-0193a1b2-0000-7000-8000-0000000000a1";
/** nf-fa-wrench（U+F0AD）经 `nerdMask` 在 Chromium 里画出的模板图；iOS 页头演示（header-set.json）用它验原生着色。 */
const WRENCH_MASK =
	"iVBORw0KGgoAAAANSUhEUgAAADYAAAA2CAYAAACMRWrdAAAD4ElEQVR4AeyZX4gNURzHZ72wWuSBB0ssaxN5WG08EDZ5WbValLLepfVgo6RISR7kby1t3hclRVn/LbG1PCxllcKDFMWLTf6n1uerO9sYc+ecmXvPvUN3+333zJzf78z5feY3d+bcuWO8//SvAvavFbZSsUrFMnIGKpdiRgphnUbZKjYyMtKKDqIe1Id60THUgeZYE+QJLCkYCdeiLvSFfC6h3WgTakYtaDvqQudQQVYyMGCU/BDZdqBqFGfX45w2vpKAAbWGZK6gychkJ6uqqvaYgkx+52BAzSWJHjQOmew0UNtMQTZ+52AkcQZNQiY7AtQWU5Ct3ykY1dpMIk3IZAeA2mkKSuJ3CkYinchkh4Daawry/ZysRn87rnUGRgINTLwIxdkAULviAnwfx6tHL9gfoJ1KG2vOwJh1OTLZW1OA/IDoJPWxXY/GIj06aPKbS7C6/NPae3JQdxgxA/kmQM/z9yJal2DTI+ZL1AXUPAYIahpt0CYEd6K2XYL9jJrQtg+oBcTeRmEourxP+hcnl2Dv4ybO+RoA+OsZR59uOvpMRUFp6Bv9i5NLsKdxE+d8C2mHAfnD6BtEcXe++/hjzSXYtdiZ0zuHeES8NA13CXbWNHlK/3mbcUUH45oah/T5WG2TQMKYd8QfRkYrOhgzXkbGBygxaayTy/CrzcCigVGlaqRKrbKZOEXMCaCsL++igAGkb8Q3SdZVpbqB0msDprCzooAx1VW0FBXbhjngDqC20iaygsGolpY8KxLN6nnfiY9bAD/Dvx/NBuoobWIrCAyofmZciZJaOwnXMkhfQttog2rCNx/tQx/wpbJUYADVoAfMmPTy+8GYNhK+QOvRDqKLIWnVIXdBSgwGUA0z3kJLUBIT1EZBJBmUNjYRGFBasKaB+kaCJYNiLs8aLAel51TSSglqXakqJSjJCgyoiQSrUvo6waa1aZWwASg9DqwHFSPQCoyJTiHdwWhG7fXoVvSGD9Ub7bbtTRdnBKNauvTaA4d/xXYdVZhJm+/1mn500N1Pr7UJK70ZwUhpMQpaP1CC0+36eNCR21al1hNT8A8LueOlamzAwj8kLKOKUzQbbfiV9Gf61wLl6ksmh7czG7BHoUPNYv8xUA9pu5FvgtLdT4thv69srQ3YDbJ7joKm5VDwEtVboxYqpdhgXNm2jWAkqxWDftrRwjUqUa3AW4m7F+UsV58RTImRtC4vVUjPMnVJuklozdeIXyt89WVGVmDKluSfIL3H0LKqme3xSA/f33dIxWRJ1mB+0sB8RHf9/ay2icGyChLOqwIWPiNZ369ULOsVCudXqVj4jGR9/xcAAAD//6MYRocAAAAGSURBVAMAZ/oJfCCx1IwAAAAASUVORK5CYII=";

/** 菜单源（结构同 `useThreadActions` 生成的 MenuItem）。 */
const QUICK: MenuSource[] = [
	{ key: "archive", label: "归档", icon: "archive" },
	{ key: "share", label: "分享", icon: "share" },
	{ key: "tree", label: "会话树", icon: "tree" },
];
const STATUS: MenuSource[] = [
	{
		key: "env",
		label: "Orb",
		icon: "box",
		native: { sub: { text: "就绪", icon: { orb: "working" } } },
		children: [
			{ key: "info", label: "查看环境信息", icon: "info" },
			{ key: "freeze", label: "冻结", icon: "pause" },
			{ key: "wake", label: "唤醒", icon: "play", disabled: true },
			{ key: "delete", label: "删除 orb", icon: "trash", danger: true },
		],
	},
	{
		key: "public",
		label: "已公开",
		icon: "globe",
		native: { sub: { text: "1 个公开链接有效" } },
	},
	{
		key: "pr-12",
		label: "#12 修复回调",
		icon: "pullRequest",
		native: { sub: { text: "打开 · CI 失败", tone: "err" } },
	},
];
const GROUPS: MenuSource[][] = [
	[
		{ key: "rename", label: "重命名", icon: "edit" },
		{
			key: "color",
			label: "颜色",
			icon: "target",
			children: [
				{
					key: "red",
					// 网页里是带色点的 ReactNode：原生靠 native.label
					label: { node: "红" },
					native: { label: "红", icon: { dot: "#d9534f" } },
				},
				{ key: "none", label: "无" },
			],
		},
		{ key: "pin", label: "置顶", icon: "pin" },
	],
	[
		{ key: "costUsage", label: "成本与用量", icon: "chart", hint: "$1.24" },
		{
			key: "link",
			label: "复制链接",
			icon: "copy",
			native: { copy: `https://oryn.example.com/t/${KEY}` },
		},
	],
	[{ key: "delete", label: "删除线程", icon: "trash", danger: true }],
];
const VIEWS: MenuSource[] = [
	{ key: "agent", label: "对话", icon: "message", checked: true },
	{
		key: "terminal",
		label: { node: "终端" },
		icon: "terminal",
		checked: false,
		native: { label: "终端", dot: "warn", pulse: true },
	},
	{ key: "info", label: "信息", icon: "info", checked: false },
];

/** H1 的输入：buildHeaderSpec 之后与 header-set.json 逐字相等。 */
function parts(
	over: { key?: string; onSelect?: Mock; onTap?: Mock; onTrail?: Mock } = {},
) {
	const theme: HeaderParts["theme"] = {
		dark: false,
		palette: {
			accent: "#2f6fed",
			brand: "#3b82f6",
			err: "#c8372d",
			warn: "#b7791f",
			good: "#2f9e5b",
			frost: "#5b93c9",
		},
		text: { back: "返回", close: "关闭" },
	};
	const lead: HeaderParts["lead"] = {
		frame: { x: 12, y: 68, width: 44, height: 44 },
		label: "侧边栏",
		onTap: over.onTap ?? vi.fn(),
	};
	const title: HeaderParts["title"] = {
		frame: { x: 64, y: 67, width: 265, height: 46 },
		key: over.key ?? KEY,
		text: "修复登录回调",
		icon: { mask: WRENCH_MASK, bg: "#f6dcc6", fg: "#7a3b00" },
		meta: [
			{ text: "发布准备", icon: { symbol: "target" } },
			{ text: "oryn", icon: { glyph: "O", bg: "#d5e4fb", fg: "#1f3f7a" } },
			{ text: "就绪", icon: { orb: "working" } },
		],
		marks: [{ symbol: "clock", dim: true }, { symbol: "globe" }],
		label: "修复登录回调, 发布准备, oryn, 就绪",
		menu: {
			label: "「修复登录回调」的操作",
			dim: true,
			quick: nativeItems(QUICK),
			status: nativeItems(STATUS),
			groups: GROUPS.map((g) => nativeItems(g)),
		},
		onSelect: over.onSelect ?? vi.fn(),
	};
	const trail: HeaderParts["trail"] = {
		frame: { x: 337, y: 68, width: 44, height: 44 },
		label: "视图",
		dot: "warn",
		menu: {
			label: "视图",
			dim: false,
			quick: [],
			status: [],
			groups: [nativeItems(VIEWS)],
		},
		onSelect: over.onTrail ?? vi.fn(),
	};
	return { theme, lead, title, trail };
}

/** Bot 主线页头的输入：buildHeaderSpec 之后与 header-hero.json 逐字相等（meta 的第二段被截掉）。 */
function heroParts(onTool: Mock = vi.fn()) {
	const p = parts();
	const title: HeaderParts["title"] = {
		frame: { x: 158, y: 129, width: 77, height: 26 },
		key: KEY,
		text: "酒狐",
		meta: [
			{ text: "看 CI 日志", icon: { dot: "#3b82f6" } },
			{ text: "多出的一段" },
		],
		marks: [],
		label: "酒狐, 看 CI 日志",
		pill: true,
		menu: {
			label: "酒狐的菜单",
			dim: false,
			quick: nativeItems([
				{ key: "process", label: "查看过程", icon: "list" },
				{ key: "new", label: "新对话", icon: "plus", disabled: true },
				{ key: "settings", label: "Bot 设置", icon: "settings" },
			]),
			status: [],
			groups: [
				nativeItems([
					{
						key: "model",
						label: "模型",
						hint: "Opus 4.5",
						native: { icon: { symbol: "cpu" } },
					},
					{
						key: "thinking",
						label: "思考档位",
						icon: "brain",
						hint: "高",
						children: [
							{ key: "auto", label: "自动", checked: false },
							{ key: "high", label: "高", checked: true },
						],
					},
				]),
			],
		},
		onSelect: vi.fn(),
	};
	const tools: HeaderParts["tools"] = {
		frame: { x: 301, y: 67, width: 84, height: 44 },
		items: [
			{ id: "side", symbol: "safari", label: "现场", on: true, dot: "accent" },
			{ id: "library", symbol: "folder", label: "文件库" },
		],
		onTap: onTool,
	};
	return {
		theme: p.theme,
		lead: { ...p.lead, frame: { x: 8, y: 67, width: 44, height: 44 } },
		title,
		trail: null,
		tools,
	};
}

/** 108px 纯色 PNG（`NATIVE_AVATAR_PX` 见方），与 header-branch.json 里的头像同一串。 */
const AVATAR_PNG =
	"iVBORw0KGgoAAAANSUhEUgAAAGwAAABsCAIAAAAABMCaAAAAoElEQVR42u3QMQ0AAAgDsPnCHaK5EcFHmlRBUz0cRYFEiRKRKFGiRCRKlCgRiRIlSkSiRIkSkShRokQkSpSIRIkSJSJRokSJSJQoUSISJUqUiESJEiUiUaJEiUiUKBGJEiVKRKJEiRKRKFGiRCRKlCgRiRIlSkSiRIkSLUiUKBGJEiVKRKJEiRKRKFGiRCRKlCgRiRIlSkSiRIlIlCjxjwXKCnA0LXn/CgAAAABJRU5ErkJggg==";

/** Bot 旁支对话页头的输入：两行标题胶囊 + 只有一枚头像钮的工具胶囊；buildHeaderSpec 之后与 header-branch.json 逐字相等。 */
function branchParts(): Parameters<typeof buildHeaderSpec>[0] {
	const p = parts();
	const back = "回到 酒狐 的主线";
	return {
		theme: p.theme,
		lead: { ...p.lead, frame: { x: 12, y: 62, width: 44, height: 44 } },
		title: {
			frame: { x: 64, y: 61, width: 262, height: 46 },
			key: KEY,
			text: "Hindsight 1.3.2 回滚预案",
			meta: [
				{ text: "酒狐", icon: { symbol: "arrow.triangle.branch" } },
				{ text: "正在整理回滚步骤", icon: { dot: "#3b82f6" } },
			],
			marks: [],
			label: "Hindsight 1.3.2 回滚预案, 酒狐, 正在整理回滚步骤",
			menu: {
				label: "「Hindsight 1.3.2 回滚预案」的菜单",
				dim: false,
				quick: nativeItems([
					{ key: "new", label: "新对话", icon: "plus" },
					{ key: "library", label: "文件库", icon: "folder" },
					{ key: "archive", label: "归档此对话", icon: "archive" },
				]),
				status: nativeItems([
					{
						key: "main",
						label: back,
						native: {
							icon: { symbol: "arrow.uturn.left" },
							sub: { text: "2 件等你" },
							dot: "accent",
						},
					},
					{
						key: "model",
						label: "模型",
						native: { icon: { symbol: "cpu" }, sub: { text: "Opus 5.5" } },
					},
				]),
				groups: [
					nativeItems([
						{
							key: "owner-memory",
							label: "不进助手记忆",
							icon: "memory",
							checked: false,
						},
					]),
				],
			},
			onSelect: vi.fn(),
		},
		trail: null,
		tools: {
			frame: { x: 334, y: 62, width: 44, height: 44 },
			items: [
				{
					id: "main",
					symbol: "bubble.left.and.bubble.right",
					label: back,
					dot: "accent",
					avatar: { image: AVATAR_PNG },
					badge: "arrow.uturn.left",
				},
			],
			onTap: vi.fn(),
		},
	};
}

afterEach(() => {
	vi.restoreAllMocks();
});

describe("buildHeaderSpec 与 nativeItems", () => {
	it("H1 输入 → 与契约夹具 header-set.json 逐字相等（回调被去掉）", () => {
		const spec = buildHeaderSpec(parts());
		expect(spec).toEqual(fixture("header-set.json"));
		expect(JSON.parse(JSON.stringify(spec))).toEqual(spec);
	});

	it("没有 trail 时 trail 为 null；深色用深色遮罩", () => {
		const p = parts();
		const spec = buildHeaderSpec({
			...p,
			theme: { ...p.theme, dark: true },
			trail: null,
		});
		expect(spec?.trail).toBeNull();
		expect(spec?.tune).toEqual({ scrim: 0.6, tint: 0.1 });
	});

	it("只有侧栏钮（首页）：lead 带页名 key → title / trail 为 null，与契约夹具 header-lead.json 逐字相等", () => {
		const p = parts();
		const spec = buildHeaderSpec({
			theme: {
				dark: true,
				palette: {
					accent: "#7aa2ff",
					brand: "#60a5fa",
					err: "#f2766b",
					warn: "#e0a84a",
					good: "#5cc98a",
					frost: "#8fb8e0",
				},
				text: p.theme.text,
			},
			lead: { ...p.lead, key: "home" },
			title: null,
			trail: null,
		});
		expect(spec).toEqual(fixture("header-lead.json"));
		expect(JSON.parse(JSON.stringify(spec))).toEqual(spec);
	});

	it("Bot 主线页头：名字胶囊（meta 只留第一段）+ 工具胶囊（至多 4 枚）→ 与契约夹具 header-hero.json 逐字相等", () => {
		const hero = heroParts();
		const spec = buildHeaderSpec(hero);
		expect(spec).toEqual(fixture("header-hero.json"));
		const five = buildHeaderSpec({
			...hero,
			tools: {
				...hero.tools,
				items: ["a", "b", "c", "d", "e"].map((id) => ({
					id,
					symbol: "folder",
					label: id,
				})),
			},
		});
		expect(five?.tools?.items.map((i) => i.id)).toEqual(["a", "b", "c", "d"]);
		// 没有工具胶囊时省略整项（线程页的 spec 形状不变，旧壳照收）
		expect(buildHeaderSpec(parts())).not.toHaveProperty("tools");
	});

	it("Bot 旁支对话页头：两行标题胶囊 + 头像钮（avatar、badge、dot）→ 与契约夹具 header-branch.json 逐字相等；没有头像的钮不带角标", () => {
		const branch = branchParts();
		expect(buildHeaderSpec(branch)).toEqual(fixture("header-branch.json"));
		const tools = branch.tools as HeaderParts["tools"];
		const plain = buildHeaderSpec({
			...branch,
			tools: {
				...tools,
				items: [{ id: "main", symbol: "folder", label: "x", badge: "plus" }],
			},
		});
		// 壳拒收没有 avatar 的 badge（整份 spec 会被拒）：这里先丢掉
		expect(plain?.tools?.items).toEqual([
			{ id: "main", symbol: "folder", label: "x" },
		]);
	});

	it("key：有标题胶囊取线程 id（侧栏钮的页名不算）；没有胶囊、侧栏钮也不带页名（线程页胶囊还没量到）→ 不成 spec", () => {
		const p = parts();
		expect(
			buildHeaderSpec({ ...p, lead: { ...p.lead, key: "home" } })?.key,
		).toBe(KEY);
		expect(buildHeaderSpec({ ...p, title: null })).toBeNull();
		expect(buildHeaderSpec({ ...p, title: null, trail: null })).toBeNull();
		// 没有胶囊也可以带视图钮
		expect(
			buildHeaderSpec({ ...p, lead: { ...p.lead, key: "home" }, title: null })
				?.trail?.symbol,
		).toBe("square.grid.2x2");
	});

	it("路径 id、label 非字符串且没有 native.label 的项丢弃并告警、未知图标 → circle、没有图标不带 icon", () => {
		const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
		const items = nativeItems(
			[
				{ key: "a", label: { node: 1 } },
				{ key: "b", label: "乙", icon: "sparkle" as MenuSource["icon"] },
				{ key: "c", label: "丙" },
			],
			"p/",
		);
		expect(items).toEqual([
			{ id: "p/b", label: "乙", icon: { symbol: "circle" } },
			{ id: "p/c", label: "丙" },
		]);
		expect(warn).toHaveBeenCalledTimes(1);
	});

	it("checked: false 保留、disabled / danger / pulse 为 false 不输出、hint 只认字符串", () => {
		const [item] = nativeItems([
			{
				key: "x",
				label: "项",
				checked: false,
				disabled: false,
				danger: false,
				hint: { node: 3 },
				native: { pulse: false },
			},
		]);
		expect(item).toEqual({ id: "x", label: "项", checked: false });
	});

	it("201 字符的 label 截成 200（按码点）；孙项不展开；子项超过 24 个截掉", () => {
		const long = "字".repeat(201);
		const kids: MenuSource[] = Array.from({ length: 30 }, (_, i) => ({
			key: `k${i}`,
			label: `子${i}`,
			children: [{ key: "g", label: "孙" }],
		}));
		const [item] = nativeItems([{ key: "p", label: long, children: kids }]);
		expect([...(item?.label ?? "")].length).toBe(200);
		expect(item?.children).toHaveLength(24);
		expect(item?.children?.[0]).toEqual({ id: "p/k0", label: "子0" });
		expect(clip("🦊🦊🦊", 2)).toBe("🦊🦊");
	});

	it("超过上限的 quick / 组 / meta / marks 截掉，空组去掉，标题与说明行截断", () => {
		const p = parts();
		const many = Array.from({ length: 30 }, (_, i) => ({
			id: `i${i}`,
			label: `${i}`,
		}));
		const spec = buildHeaderSpec({
			...p,
			title: {
				...p.title,
				text: "题".repeat(301),
				error: "",
				meta: [
					{ text: "" },
					...Array.from({ length: 8 }, () => ({ text: "段".repeat(130) })),
				],
				marks: Array.from({ length: 8 }, () => ({ symbol: "globe" })),
				menu: { ...p.title.menu, quick: many, groups: [[], many] },
			},
		});
		const title = spec?.title;
		if (!title) throw new Error("应有标题胶囊");
		expect([...title.text].length).toBe(300);
		expect("error" in title).toBe(false);
		expect(title.meta).toHaveLength(6);
		expect([...(title.meta[0]?.text ?? "")].length).toBe(120);
		expect(title.marks).toHaveLength(6);
		expect(title.menu.quick).toHaveLength(4);
		expect(title.menu.groups.map((g) => g.length)).toEqual([24]);
	});

	it("findMenuItem：按 a/b 路径找项，找不到为 undefined", () => {
		expect(findMenuItem(STATUS, "env")?.label).toBe("Orb");
		expect(findMenuItem(STATUS, "env/freeze")?.label).toBe("冻结");
		expect(findMenuItem(STATUS, "env/nope")).toBeUndefined();
		expect(findMenuItem(STATUS, "nope/freeze")).toBeUndefined();
	});
});

describe("oklch 换算与 index.css / tokens.css 不漂移", () => {
	it("白、黑与纯红", () => {
		expect(oklchHex(1, 0, 0)).toBe("#ffffff");
		expect(oklchHex(0, 0, 0)).toBe("#000000");
		const red = oklchHex(0.628, 0.2577, 29.23);
		const ch = (s: string, i: number) =>
			Number.parseInt(s.slice(1 + i * 2, 3 + i * 2), 16);
		for (const [i, want] of [255, 0, 0].entries())
			expect(Math.abs(ch(red, i) - want)).toBeLessThanOrEqual(2);
		expect(markHex(30, false)).toMatch(/^#[0-9a-f]{6}$/);
	});

	it("头像、线程色与标题图标平涂色的 oklch 常量与 CSS 一致", () => {
		// 令牌在 styles/tokens.css，头像等平涂色在 index.css
		const css = readFile("src/index.css") + readFile("src/styles/tokens.css");
		for (const s of [
			"background: oklch(0.89 0.075 var(--h))",
			"color: oklch(0.4 0.13 var(--h))",
			"background: oklch(0.34 0.08 var(--h))",
			"color: oklch(0.87 0.1 var(--h))",
			"background: oklch(0.64 0.15 var(--h))",
			"background: oklch(0.74 0.14 var(--h))",
			// glyphHex 取的令牌：浅色 --raised / --text，深色 --hover / --text
			"--tint-h: 235;",
			"--raised: oklch(0.972 0.005 var(--tint-h))",
			"--text: oklch(0.21 0.015 var(--tint-h))",
			"--hover: oklch(0.255 0.014 var(--tint-h))",
			"--text: oklch(0.94 0.006 var(--tint-h))",
		])
			expect(css).toContain(s);
	});
});

describe("slotsCovered", () => {
	function setup(
		vv: Partial<VisualViewport> | null = {
			offsetTop: 0,
			offsetLeft: 0,
			scale: 1,
			height: 852,
		},
	) {
		const lead = document.createElement("button");
		const title = document.createElement("button");
		const inner = document.createElement("span");
		title.append(inner);
		document.body.append(lead, title);
		vi.spyOn(lead, "getBoundingClientRect").mockReturnValue({
			left: 12,
			top: 68,
			width: 44,
			height: 44,
		} as DOMRect);
		vi.spyOn(title, "getBoundingClientRect").mockReturnValue({
			left: 64,
			top: 67,
			width: 265,
			height: 46,
		} as DOMRect);
		const hit = vi.fn((x: number, _y: number): Element | null =>
			x < 60 ? lead : inner,
		);
		const win = {
			innerHeight: 852,
			scrollX: 0,
			scrollY: 0,
			visualViewport: vv,
			document: { elementFromPoint: hit },
			getComputedStyle: (el: Element) => window.getComputedStyle(el),
		} as unknown as Window;
		return { slots: [lead, title], lead, title, hit, win };
	}

	afterEach(() => {
		document.body.replaceChildren();
	});

	it("各件都命中自己 → false；圆钮只取中点，胶囊取三点", () => {
		const { slots, hit, win } = setup();
		expect(slotsCovered(slots, win)).toBe(false);
		expect(hit).toHaveBeenCalledTimes(4);
	});

	it("display: none 的件（竖栏在时让位的侧栏钮）不算，也不探测", () => {
		const { slots, lead, title, hit, win } = setup();
		lead.style.display = "none";
		expect(slotsCovered(slots, win)).toBe(false);
		expect(hit).toHaveBeenCalledTimes(3);
		title.style.display = "none";
		expect(slotsCovered(slots, win)).toBe(true);
	});

	it("命中别的元素或为空 → true", () => {
		const { slots, hit, win } = setup();
		const other = document.createElement("div");
		hit.mockImplementation(
			(x) => (x > 250 ? other : x < 60 ? slots[0] : slots[1]) ?? null,
		);
		expect(slotsCovered(slots, win)).toBe(true);
		hit.mockReturnValue(null);
		expect(slotsCovered(slots, win)).toBe(true);
	});

	it("页面被推走（visualViewport.offsetTop = 40）→ true；键盘占高但 offsetTop 为 0 → false", () => {
		const pushed = setup({
			offsetTop: 40,
			offsetLeft: 0,
			scale: 1,
			height: 500,
		});
		expect(slotsCovered(pushed.slots, pushed.win)).toBe(true);
		document.body.replaceChildren();
		const kb = setup({ offsetTop: 0, offsetLeft: 0, scale: 1, height: 500 });
		expect(slotsCovered(kb.slots, kb.win)).toBe(false);
	});

	it("根横向滚开（侧栏开合）不算盖住；纵向滚动算盖住", () => {
		const { slots, win } = setup();
		expect(slotsCovered(slots, { ...win, scrollX: 320 } as Window)).toBe(false);
		expect(slotsCovered(slots, { ...win, scrollY: 40 } as Window)).toBe(true);
	});

	it("没有任何 slot → true", () => {
		const { win } = setup();
		expect(slotsCovered([], win)).toBe(true);
	});
});

/** 排空宏任务前的全部微任务（latest 的 then / finally 链），不等真实时长。 */
const flush = () => new Promise((r) => setTimeout(r, 0));

/** 可手动推进的假定时器 + 同步执行的 microtask。 */
function fakeEnv(opts: { reduce?: boolean; railed?: () => boolean } = {}) {
	let now = 0;
	let n = 0;
	const timers = new Map<number, { at: number; cb: () => void }>();
	const env: HeaderEnv & { blur: Mock<() => void> } = {
		setTimeout(cb, ms) {
			timers.set(++n, { at: now + ms, cb });
			return n;
		},
		clearTimeout(id) {
			timers.delete(id);
		},
		microtask: (cb) => cb(),
		blur: vi.fn(),
		reduce: () => opts.reduce ?? false,
		railed: opts.railed ?? (() => false),
	};
	const advance = (ms: number) => {
		const end = now + ms;
		for (;;) {
			let next: [number, { at: number; cb: () => void }] | null = null;
			for (const e of timers)
				if (e[1].at <= end && (!next || e[1].at < next[1].at)) next = e;
			if (!next) break;
			timers.delete(next[0]);
			now = next[1].at;
			next[1].cb();
		}
		now = end;
	};
	return { env, advance };
}

/** 可控的根滚动接管：`flip` 切换并通知订阅者。 */
interface FakeSink extends SinkGate {
	flip(on: boolean): void;
}

function fakeSink(on = true): FakeSink {
	let engaged = on;
	const subs = new Set<() => void>();
	return {
		engaged: () => engaged,
		subscribe(cb) {
			subs.add(cb);
			return () => {
				subs.delete(cb);
			};
		},
		flip(next) {
			engaged = next;
			for (const cb of [...subs]) cb();
		},
	};
}

interface FakeApi {
	hero: boolean;
	avatar: boolean;
	set: Mock<(spec: NativeHeaderSpec | null) => Promise<void>>;
	show: Mock<(s: NativeHeaderShow) => Promise<void>>;
	menu: Mock<(m: NativeHeaderMenu) => Promise<void>>;
}

function fakeApi(
	opts: { rejectSet?: boolean; hero?: boolean; avatar?: boolean } = {},
): FakeApi {
	return {
		hero: opts.hero ?? false,
		avatar: opts.avatar ?? false,
		set: vi.fn(async (_spec: NativeHeaderSpec | null) => {
			if (opts.rejectSet) throw "unsupported";
		}),
		show: vi.fn(async (_s: NativeHeaderShow) => {}),
		menu: vi.fn(async (_m: NativeHeaderMenu) => {}),
	};
}

/** 让位：立刻隐藏。 */
const HIDE: NativeHeaderShow = { alpha: 0, ms: 0 };

/** 接管 / 遮挡解除时的淡入。 */
const FADE_IN: NativeHeaderShow = { alpha: 1, ms: HEADER_FADE_MS };

function setup(
	opts: {
		rejectSet?: boolean;
		reduce?: boolean;
		sink?: boolean;
		railed?: () => boolean;
		hero?: boolean;
		avatar?: boolean;
	} = {},
) {
	const api = fakeApi(opts);
	const { env, advance } = fakeEnv(opts);
	const sink = fakeSink(opts.sink ?? true);
	let emit: (e: NativeHeaderEvent) => void = () => {};
	const header = createNativeHeader(
		api,
		(cb) => {
			emit = cb;
			return () => {};
		},
		sink,
		env,
	);
	const p = parts({ onSelect: vi.fn(), onTap: vi.fn(), onTrail: vi.fn() });
	const register = (h: NativeHeader = header, q = p) => {
		h.setPart("theme", q.theme);
		h.setPart("lead", q.lead);
		h.setPart("title", q.title);
		h.setPart("trail", q.trail);
	};
	const shows = () => api.show.mock.calls.map((c) => c[0]);
	return {
		api,
		env,
		advance,
		sink,
		header,
		p,
		register,
		shows,
		emit: (e: NativeHeaderEvent) => emit(e),
	};
}

/** 接管并显示稳了；清掉此前的 show / set 记录。 */
async function engaged(opts: { reduce?: boolean } = {}) {
	const s = setup(opts);
	s.register();
	await flush();
	s.advance(HEADER_FADE_MS + HEADER_HANDOFF_MS);
	expect(s.header.active()).toBe(true);
	s.api.show.mockClear();
	s.api.set.mockClear();
	return s;
}

describe("控制器", () => {
	it("theme / lead / title 到齐只 set 一次；应答后接管并淡入，淡入完再晚 HEADER_HANDOFF_MS 才算显示稳了", async () => {
		const s = setup();
		const sub = vi.fn();
		s.header.subscribe(sub);
		s.header.setPart("theme", s.p.theme);
		s.header.setPart("lead", s.p.lead);
		expect(s.api.set).not.toHaveBeenCalled();
		s.header.setPart("title", s.p.title);
		expect(s.header.engaged()).toBe(false);
		await flush();
		expect(s.api.set).toHaveBeenCalledTimes(1);
		expect(s.header.engaged()).toBe(true);
		expect(sub).toHaveBeenCalled();
		expect(s.shows()).toEqual([FADE_IN]);
		expect(s.header.active()).toBe(false);
		s.advance(HEADER_FADE_MS + HEADER_HANDOFF_MS - 1);
		expect(s.header.active()).toBe(false);
		s.advance(1);
		expect(s.header.active()).toBe(true);
		// 内容没变（新对象、新回调）：不重发
		s.header.setPart("title", { ...s.p.title, onSelect: vi.fn() });
		await flush();
		expect(s.api.set).toHaveBeenCalledTimes(1);
	});

	it("淡入的载荷与契约夹具 header-show.json 一致", () => {
		expect(FADE_IN).toEqual(fixture<NativeHeaderShow>("header-show.json"));
	});

	it("减少动效：立即显示（ms 0），HEADER_HANDOFF_MS 后算显示稳了", async () => {
		const s = setup({ reduce: true });
		s.register();
		await flush();
		expect(s.shows()).toEqual([{ alpha: 1, ms: 0 }]);
		s.advance(HEADER_HANDOFF_MS - 1);
		expect(s.header.active()).toBe(false);
		s.advance(1);
		expect(s.header.active()).toBe(true);
	});

	it("iPhone Duo 竖栏接管了侧栏开关：侧栏钮让位后 spec 只剩标题胶囊（lead: null）；竖栏不在时缺侧栏钮就撤掉页头", async () => {
		let railed = true;
		const s = setup({ railed: () => railed });
		s.register();
		await flush();
		s.header.setPart("lead", null);
		await flush();
		const spec = s.api.set.mock.calls.at(-1)?.[0];
		expect(spec?.lead).toBeNull();
		expect(spec?.title?.text).toBe(s.p.title.text);
		// 只剩侧栏钮的页（首页）在竖栏下什么都不剩：撤掉
		s.header.setPart("title", null);
		await flush();
		expect(s.api.set.mock.calls.at(-1)?.[0]).toBeNull();
		// 竖栏不在（合上 / 旧壳）：缺侧栏钮不发半份页头
		railed = false;
		s.header.setPart("title", s.p.title);
		await flush();
		expect(s.api.set.mock.calls.at(-1)?.[0]).toBeNull();
		s.header.setPart("lead", s.p.lead);
		await flush();
		expect(s.api.set.mock.calls.at(-1)?.[0]?.lead?.label).toBe(s.p.lead.label);
	});

	it("根滚动未接管：部件到齐也不调 set；接管后补发 spec、接管并淡入", async () => {
		const s = setup({ sink: false });
		s.register();
		await flush();
		expect(s.api.set).not.toHaveBeenCalled();
		expect(s.api.show).not.toHaveBeenCalled();
		expect(s.header.engaged()).toBe(false);
		s.sink.flip(true);
		await flush();
		expect(s.api.set).toHaveBeenCalledTimes(1);
		expect(s.api.set.mock.calls[0]?.[0]?.key).toBe(KEY);
		expect(s.header.engaged()).toBe(true);
		expect(s.shows()).toEqual([FADE_IN]);
	});

	it("根滚动撤掉：立即退出接管并发 set(null)；再接管时重发 spec", async () => {
		const s = await engaged();
		const sub = vi.fn();
		s.header.subscribe(sub);
		s.sink.flip(false);
		expect(s.header.engaged()).toBe(false);
		expect(s.header.active()).toBe(false);
		expect(sub).toHaveBeenCalled();
		await flush();
		expect(s.api.set.mock.calls).toEqual([[null]]);
		expect(s.api.show).not.toHaveBeenCalled();
		s.sink.flip(true);
		await flush();
		expect(s.api.set.mock.calls.at(-1)?.[0]?.key).toBe(KEY);
		expect(s.header.engaged()).toBe(true);
		expect(s.shows()).toEqual([FADE_IN]);
	});

	it("set 被拒：不接管，之后的 setPart 不再调 set", async () => {
		const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
		const s = setup({ rejectSet: true });
		s.register();
		await flush();
		expect(s.header.engaged()).toBe(false);
		expect(warn).toHaveBeenCalled();
		s.header.setPart("title", { ...s.p.title, text: "别的" });
		await flush();
		expect(s.api.set).toHaveBeenCalledTimes(1);
		expect(s.api.show).not.toHaveBeenCalled();
	});

	it("展开时撤掉的应答一直没回来：合上重新接管后，到期放行最新一份，原生页头回来；没有新内容不重发", async () => {
		const s = setup();
		s.register();
		await flush();
		s.api.set.mockClear();
		s.api.set.mockReturnValueOnce(new Promise<void>(() => {}));
		s.sink.flip(false);
		await flush();
		s.sink.flip(true);
		s.header.setPart("title", { ...s.p.title, text: "合上后的标题" });
		await flush();
		s.advance(HEADER_REPLY_MS - 1);
		await flush();
		expect(s.api.set).toHaveBeenCalledTimes(1);
		expect(s.header.engaged()).toBe(false);
		s.advance(1);
		await flush();
		// 只发排着的最新一份
		expect(s.api.set).toHaveBeenCalledTimes(2);
		expect(JSON.stringify(s.api.set.mock.lastCall)).toContain("合上后的标题");
		expect(s.header.engaged()).toBe(true);

		s.api.set.mockReturnValueOnce(new Promise<void>(() => {}));
		s.header.setPart("title", { ...s.p.title, text: "再换一次" });
		await flush();
		s.advance(HEADER_REPLY_MS * 3);
		await flush();
		expect(s.api.set).toHaveBeenCalledTimes(3);
	});

	it.each(["成功", "拒绝"])(
		"过期后已发出新的一份：旧的那份迟到的%s不算数，只看新的应答",
		async (late) => {
			const s = setup();
			const replies: { ok(): void; no(e: unknown): void }[] = [];
			s.api.set.mockImplementation(
				() =>
					new Promise<void>((ok, no) => {
						replies.push({ ok, no });
					}),
			);
			s.register();
			await flush();
			s.header.setPart("title", { ...s.p.title, text: "新的" });
			await flush();
			s.advance(HEADER_REPLY_MS);
			await flush();
			expect(replies).toHaveLength(2);
			if (late === "成功") replies[0]?.ok();
			else replies[0]?.no("unsupported");
			await flush();
			expect(s.header.engaged()).toBe(false);
			expect(s.header.available()).toBe(true);
			replies[1]?.ok();
			await flush();
			expect(s.header.engaged()).toBe(true);
			expect(s.shows()).toEqual([FADE_IN]);
		},
	);

	it("折叠屏展开时在途的 spec 被拒：合上、根滚动跟随重新接管后再试一次，原生页头回来", async () => {
		vi.spyOn(console, "warn").mockImplementation(() => {});
		const s = setup();
		let reject!: (e: unknown) => void;
		s.api.set.mockReturnValueOnce(
			new Promise<void>((_, no) => {
				reject = no;
			}),
		);
		s.register();
		await flush();
		s.sink.flip(false);
		reject("unsupported");
		await flush();
		expect(s.header.engaged()).toBe(false);
		s.sink.flip(true);
		await flush();
		expect(s.api.set.mock.calls.map(([spec]) => spec?.key ?? null)).toEqual([
			KEY,
			null,
			KEY,
		]);
		expect(s.header.engaged()).toBe(true);
		expect(s.shows()).toEqual([FADE_IN]);
	});

	it("在途期间合并：至多一条 show 在途，其间的多次只发最新值", async () => {
		const s = await engaged();
		const pending: (() => void)[] = [];
		s.api.show.mockImplementation(
			() =>
				new Promise<void>((r) => {
					pending.push(r);
				}),
		);
		s.header.setCovered(true);
		s.header.setCovered(false);
		s.header.setCovered(true);
		s.header.setCovered(false);
		expect(s.shows()).toEqual([HIDE]);
		pending.shift()?.();
		await flush();
		expect(s.shows()).toEqual([HIDE, FADE_IN]);
	});

	it("setCovered：true 让位、false 回来；菜单开着时盖住不让位，菜单关了才让位", async () => {
		const s = await engaged();
		s.header.setCovered(true);
		expect(s.header.active()).toBe(false);
		s.header.setCovered(false);
		s.advance(HEADER_FADE_MS + HEADER_HANDOFF_MS);
		expect(s.header.active()).toBe(true);
		await flush();
		expect(s.shows()).toEqual([HIDE, FADE_IN]);

		s.emit({ op: "menu", key: KEY, menu: "title" });
		s.header.setCovered(true);
		expect(s.header.active()).toBe(true);
		expect(s.header.menu()).toBe("title");
		s.emit({ op: "menu", key: KEY, menu: null });
		expect(s.header.active()).toBe(false);
	});

	it("事件：menu 跟随并在打开时 blur；select 调对应部件的 onSelect 并收起；lead 调 onTap；别的 key 一律忽略", async () => {
		const s = await engaged();
		const sub = vi.fn();
		s.header.subscribe(sub);
		s.emit({ op: "menu", key: KEY, menu: "title" });
		expect(s.header.menu()).toBe("title");
		expect(s.env.blur).toHaveBeenCalledTimes(1);
		expect(sub).toHaveBeenCalledTimes(1);
		s.emit({ op: "select", key: KEY, menu: "title", id: "env/freeze" });
		expect(s.p.title.onSelect).toHaveBeenCalledWith("env/freeze");
		expect(s.header.menu()).toBeNull();
		s.emit({ op: "select", key: KEY, menu: "trail", id: "terminal" });
		expect(s.p.trail.onSelect).toHaveBeenCalledWith("terminal");
		s.emit({ op: "lead", key: KEY });
		expect(s.p.lead.onTap).toHaveBeenCalledTimes(1);

		s.emit({ op: "lead", key: "T-old" });
		s.emit({ op: "menu", key: "T-old", menu: "trail" });
		s.emit({ op: "select", key: "T-old", menu: "title", id: "delete" });
		expect(s.p.lead.onTap).toHaveBeenCalledTimes(1);
		expect(s.header.menu()).toBeNull();
		expect(s.p.title.onSelect).toHaveBeenCalledTimes(1);
	});

	it("换 title.key：重新 set、菜单归 null；撤掉 title：set(null) 且退出接管；再登记回来重新接管并 show", async () => {
		const s = await engaged();
		s.emit({ op: "menu", key: KEY, menu: "title" });
		s.header.setPart("title", { ...s.p.title, key: "T-2" });
		expect(s.header.menu()).toBeNull();
		await flush();
		expect(s.api.set.mock.calls.map((c) => c[0]?.key)).toEqual(["T-2"]);
		// 新 key 的事件生效，旧 key 的不生效
		s.emit({ op: "lead", key: KEY });
		expect(s.p.lead.onTap).not.toHaveBeenCalled();
		s.emit({ op: "lead", key: "T-2" });
		expect(s.p.lead.onTap).toHaveBeenCalledTimes(1);

		s.header.setPart("title", null);
		expect(s.header.engaged()).toBe(false);
		expect(s.header.active()).toBe(false);
		await flush();
		expect(s.api.set.mock.calls.at(-1)).toEqual([null]);
		s.api.show.mockClear();
		s.header.setPart("title", s.p.title);
		await flush();
		expect(s.header.engaged()).toBe(true);
		expect(s.shows()).toEqual([FADE_IN]);
	});

	it("只有侧栏钮（首页，lead 带页名）：theme + lead 即 set（title / trail 为 null）并接管；lead 事件按页名回到 onTap", async () => {
		const s = setup();
		const onTap = vi.fn();
		s.header.setPart("theme", s.p.theme);
		s.header.setPart("lead", { ...s.p.lead, key: "home", onTap });
		await flush();
		expect(s.api.set).toHaveBeenCalledTimes(1);
		const spec = s.api.set.mock.calls[0]?.[0];
		expect(spec?.key).toBe("home");
		expect(spec?.title).toBeNull();
		expect(spec?.trail).toBeNull();
		expect(s.header.engaged()).toBe(true);
		expect(s.shows()).toEqual([FADE_IN]);
		s.emit({ op: "lead", key: "home" });
		expect(onTap).toHaveBeenCalledTimes(1);
		s.emit({ op: "lead", key: KEY });
		expect(onTap).toHaveBeenCalledTimes(1);
	});

	it("首页 → 线程页：线程页的侧栏钮不带页名，胶囊登记前撤掉原生页头（不发缺胶囊的 spec），胶囊到了才发线程的 spec", async () => {
		const s = setup();
		s.header.setPart("theme", s.p.theme);
		s.header.setPart("lead", { ...s.p.lead, key: "home" });
		await flush();
		expect(s.header.engaged()).toBe(true);
		s.header.setPart("lead", s.p.lead);
		await flush();
		expect(s.header.engaged()).toBe(false);
		// 视图钮先到也不发（还缺胶囊）
		s.header.setPart("trail", s.p.trail);
		await flush();
		s.header.setPart("title", s.p.title);
		await flush();
		const sent = s.api.set.mock.calls.map((c) => c[0]);
		expect(sent.map((spec) => spec?.key ?? null)).toEqual(["home", null, KEY]);
		expect(sent.at(-1)?.title?.text).toBe("修复登录回调");
		expect(s.header.engaged()).toBe(true);
	});

	it("available：要求根滚动跟随已接管（接管时通知订阅者）；set 被拒后为假并通知；宿主为 null 时为假", async () => {
		vi.spyOn(console, "warn").mockImplementation(() => {});
		const s = setup({ rejectSet: true, sink: false });
		const sub = vi.fn();
		s.header.subscribe(sub);
		expect(s.header.available()).toBe(false);
		s.sink.flip(true);
		expect(s.header.available()).toBe(true);
		expect(sub).toHaveBeenCalled();
		sub.mockClear();
		s.register();
		await flush();
		expect(s.header.available()).toBe(false);
		expect(sub).toHaveBeenCalled();
		const { env } = fakeEnv();
		expect(
			createNativeHeader(null, () => () => {}, fakeSink(), env).available(),
		).toBe(false);
	});

	it("Bot 主线页头：tool 事件回到工具胶囊的 onTap（旧 key 忽略）；hero() 跟随宿主能力", async () => {
		const s = setup({ hero: true });
		const onTool = vi.fn();
		const hero = heroParts(onTool);
		s.header.setPart("theme", hero.theme);
		s.header.setPart("lead", hero.lead);
		s.header.setPart("title", hero.title);
		s.header.setPart("tools", hero.tools);
		await flush();
		expect(s.api.set.mock.calls.at(-1)?.[0]).toEqual(
			fixture("header-hero.json"),
		);
		s.emit({ op: "tool", key: KEY, id: "library" });
		s.emit({ op: "tool", key: "T-old", id: "side" });
		expect(onTool.mock.calls).toEqual([["library"]]);
		expect(s.header.hero()).toBe(true);
		expect(setup().header.hero()).toBe(false);
		// 头像钮要 bridge 21 的壳：只有 hero 没有 avatar 时不交给原生
		expect(s.header.avatar()).toBe(false);
		expect(setup({ hero: true, avatar: true }).header.avatar()).toBe(true);
		expect(
			setup({ hero: true, avatar: true, sink: false }).header.avatar(),
		).toBe(false);
	});

	it("openTitleMenu：显示稳了才打开（记下菜单并 blur、调 api.menu），没显示时返回 false 由网页菜单兜底", async () => {
		const idle = setup();
		expect(idle.header.openTitleMenu()).toBe(false);
		expect(idle.api.menu).not.toHaveBeenCalled();
		const s = await engaged();
		expect(s.header.openTitleMenu()).toBe(true);
		expect(s.header.menu()).toBe("title");
		expect(s.env.blur).toHaveBeenCalledTimes(1);
		expect(s.api.menu.mock.calls).toEqual([[{ open: "title" }]]);
		// 用户在原生里关掉：照常经 menu 事件回来
		s.emit({ op: "menu", key: KEY, menu: null });
		expect(s.header.menu()).toBeNull();
	});

	it("openTitleMenu 被拒：撤回菜单，并补上菜单开着时被搁置的遮挡（原生让位，网页对话框不被压住）", async () => {
		vi.spyOn(console, "warn").mockImplementation(() => {});
		const s = await engaged();
		s.api.menu.mockRejectedValueOnce("unsupported");
		expect(s.header.openTitleMenu()).toBe(true);
		// 对话框在请求途中冒出来：菜单还记着开，遮挡先被搁置
		s.header.setCovered(true);
		expect(s.shows()).toEqual([]);
		await flush();
		expect(s.header.menu()).toBeNull();
		expect(s.shows()).toEqual([HIDE]);
		expect(s.header.active()).toBe(false);
	});

	it("closeMenu：菜单开着时调 api.menu({open: null})，没开时不调", async () => {
		const s = await engaged();
		s.header.closeMenu();
		expect(s.api.menu).not.toHaveBeenCalled();
		s.emit({ op: "menu", key: KEY, menu: "trail" });
		s.header.closeMenu();
		expect(s.header.menu()).toBeNull();
		expect(s.api.menu.mock.calls).toEqual([[{ open: null }]]);
	});

	it("宿主为 null 时全部空操作", () => {
		const { env } = fakeEnv();
		const sink = fakeSink();
		const h = createNativeHeader(null, () => () => {}, sink, env);
		const p = parts();
		expect(() => {
			h.setPart("theme", p.theme);
			h.setPart("lead", p.lead);
			h.setPart("title", p.title);
			sink.flip(false);
			sink.flip(true);
			h.setCovered(true);
			h.closeMenu();
		}).not.toThrow();
		expect(h.engaged()).toBe(false);
		expect(h.active()).toBe(false);
		expect(h.menu()).toBeNull();
	});
});

describe("useSlotFrame", () => {
	it("相对所在下沉卡片的左上角、两位小数；宽高为 0 时为 null；on 为假时为 null", () => {
		const card = document.createElement("div");
		card.className = "sink-card";
		const el = document.createElement("button");
		card.append(el);
		document.body.append(card);
		vi.spyOn(card, "getBoundingClientRect").mockReturnValue({
			left: 300,
			top: 0,
		} as DOMRect);
		const rect = vi.spyOn(el, "getBoundingClientRect").mockReturnValue({
			left: 312.004,
			top: 68.336,
			width: 44,
			height: 44,
		} as DOMRect);
		const ref = { current: el };
		const { result, rerender } = renderHook(
			({ on }: { on: boolean }) => useSlotFrame(ref, on),
			{ initialProps: { on: true } },
		);
		expect(result.current).toEqual({ x: 12, y: 68.34, width: 44, height: 44 });
		rerender({ on: false });
		expect(result.current).toBeNull();
		rect.mockReturnValue({ left: 0, top: 0, width: 0, height: 0 } as DOMRect);
		rerender({ on: true });
		expect(result.current).toBeNull();
		card.remove();
	});

	describe("安全区晚到：先按 0 排版，占位随后下移，大小不变", () => {
		const at = (top: number) =>
			({ left: 12, top, width: 44, height: 44 }) as DOMRect;
		let el: HTMLButtonElement;
		beforeEach(() => {
			vi.useFakeTimers();
			el = document.createElement("button");
			document.body.append(el);
		});
		afterEach(() => {
			el.remove();
			vi.useRealTimers();
			vi.unstubAllGlobals();
		});

		it("安全区变了立即重量；占位自己没有尺寸变化，也没有 window resize", () => {
			const seen = new Map<Element, () => void>();
			vi.stubGlobal(
				"ResizeObserver",
				class {
					#cb: () => void;
					constructor(cb: () => void) {
						this.#cb = cb;
					}
					observe(target: Element) {
						seen.set(target, this.#cb);
					}
					disconnect() {}
				},
			);
			const rect = vi.spyOn(el, "getBoundingClientRect");
			rect.mockReturnValue(at(9));
			const ref = { current: el };
			const { result, unmount } = renderHook(() => useSlotFrame(ref));
			expect(result.current?.y).toBe(9);
			rect.mockReturnValue(at(71));
			const ruler = document.querySelector("[data-safe-ruler]");
			act(() => ruler && seen.get(ruler)?.());
			expect(result.current?.y).toBe(71);
			unmount();
			expect(document.querySelector("[data-safe-ruler]")).toBeNull();
		});

		it("一直没有任何通知也能自己恢复；移动途中的位置不上报，停稳才报", () => {
			const rect = vi.spyOn(el, "getBoundingClientRect");
			rect.mockReturnValue(at(9));
			const ref = { current: el };
			const ys: (number | undefined)[] = [];
			const { result, unmount } = renderHook(() => {
				const f = useSlotFrame(ref);
				ys.push(f?.y);
				return f;
			});
			for (const y of [30, 50, 71]) {
				rect.mockReturnValue(at(y));
				act(() => vi.advanceTimersByTime(250));
			}
			expect(result.current?.y).toBe(9);
			act(() => vi.advanceTimersByTime(250));
			expect(result.current?.y).toBe(71);
			expect(ys).not.toContain(30);
			expect(ys).not.toContain(50);
			unmount();
			expect(vi.getTimerCount()).toBe(0);
		});
	});
});

describe("useHeaderTheme", () => {
	it("探针后挂载（on 由假变真）时不靠 <html> 属性变化也能读出调色板", () => {
		const probe = document.createElement("span");
		for (const k of ["accent", "brand", "err", "warn", "good", "frost"]) {
			const i = document.createElement("i");
			i.dataset.k = k;
			i.style.color = "rgb(1, 2, 3)";
			probe.append(i);
		}
		const ref: { current: HTMLElement | null } = { current: null };
		const { result, rerender } = renderHook(
			({ on }: { on: boolean }) => useHeaderTheme(ref, on),
			{ initialProps: { on: false } },
		);
		expect(result.current).toBeNull();
		document.body.append(probe);
		ref.current = probe;
		rerender({ on: true });
		expect(result.current?.palette.accent).toBe("#010203");
		rerender({ on: false });
		expect(result.current).toBeNull();
		probe.remove();
	});
});
