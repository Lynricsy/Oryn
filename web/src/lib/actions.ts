/**
 * 新增动作：在下面加一项（id 是本机存储键，发布后保持稳定），在拥有操作的组件中调用
 * useRegisterActions({ myAction: canRun ? run : undefined })。不需要再写键盘监听或面板行。
 * 目录始终可供设置页改键；只有已挂载且提供执行函数的动作才参与面板搜索和快捷键分发。
 */
import { useLayoutEffect, useRef } from "react";
import { useStore } from "zustand";
import { createStore } from "zustand/vanilla";
import { closePalette } from "../components/palette/palette-state";
import type { IconName } from "../components/ui/icons";
import { isImeKeyEvent } from "./ime";
import type { SectionId } from "./sections";
import type { KeyCombo } from "./shortcuts";

interface Definition {
	id: string;
	title: string;
	icon: IconName;
	/** `terminal`：只在焦点位于终端（xterm 或带 `data-terminal-scope` 的终端附属控件）时由快捷键触发。 */
	scope: "app" | "thread" | "terminal";
	keywords?: string;
	combos: readonly KeyCombo[];
	notInInput?: boolean;
	keepOpen?: boolean;
}

const mod = (key: string, shift = false): KeyCombo => ({
	key,
	code:
		key === "/"
			? "Slash"
			: /^\d$/.test(key)
				? `Digit${key}`
				: `Key${key.toUpperCase()}`,
	mod: true,
	shift,
});

const definitions = [
	{
		id: "newThread",
		scope: "app",
		title: "inputSettings.shortcuts.newThread",
		icon: "plus",
		keywords: "new thread 新建线程",
		combos: [mod("o", true)],
	},
	{
		id: "inbox",
		scope: "app",
		title: "palette.actions.inbox",
		icon: "tray",
		keywords: "inbox",
		combos: [],
	},
	{
		id: "quickAnswer",
		scope: "app",
		title: "actions.quickAnswer",
		icon: "bolt",
		keywords: "quick answer waiting 快答 等你 待答",
		combos: [mod("y", true)],
	},
	{
		id: "nextWaitingThread",
		scope: "app",
		title: "actions.nextWaitingThread",
		icon: "chats",
		keywords: "next waiting thread 下一个 等我 等你",
		combos: [mod("u", true)],
	},
	{
		id: "stats",
		scope: "app",
		title: "palette.actions.stats",
		icon: "chart",
		keywords: "stats usage",
		combos: [],
	},
	{
		id: "artifacts",
		scope: "app",
		title: "palette.actions.artifacts",
		icon: "shapes",
		keywords: "artifacts",
		combos: [],
	},
	{
		id: "boxes",
		scope: "app",
		title: "palette.actions.boxes",
		icon: "hardDrives",
		keywords: "boxes deploy apps machine 部署 机器",
		combos: [],
	},
	{
		id: "providers-overview",
		scope: "app",
		title: "palette.actions.providersOverview",
		icon: "gauge",
		keywords:
			"providers overview orbs memory storage cpu disk 节点 算力 内存 存储",
		combos: [],
	},
	{
		id: "settings",
		scope: "app",
		title: "palette.actions.settings",
		icon: "settings",
		keywords: "settings preferences",
		combos: [],
	},
	{
		id: "theme",
		scope: "app",
		title: "palette.actions.theme",
		icon: "monitor",
		keywords: "theme dark light mode system 切换明暗 浅色 深色 跟随系统",
		combos: [],
		keepOpen: true,
	},
	{
		id: "palette",
		scope: "app",
		title: "inputSettings.shortcuts.palette",
		icon: "search",
		keywords: "command palette",
		combos: [mod("k")],
		keepOpen: true,
	},
	{
		id: "sidebar",
		scope: "app",
		title: "inputSettings.shortcuts.sidebar",
		icon: "sidebar",
		keywords: "sidebar",
		combos: [mod("b")],
		notInInput: true,
	},
	{
		id: "assistant",
		scope: "app",
		title: "inputSettings.shortcuts.assistant",
		icon: "sparkle",
		keywords: "assistant",
		combos: [mod("/")],
	},
	{
		id: "sections",
		scope: "app",
		title: "actions.threads",
		icon: "chats",
		combos: [mod("1")],
	},
	{
		id: "sectionBots",
		scope: "app",
		title: "actions.bots",
		icon: "sparkle",
		combos: [mod("2")],
	},
	{
		id: "sectionProjects",
		scope: "app",
		title: "actions.projects",
		icon: "folder",
		combos: [mod("3")],
	},
	{
		id: "sectionMore",
		scope: "app",
		title: "actions.more",
		icon: "more",
		combos: [mod("4")],
	},
	{
		id: "quickOpen",
		scope: "thread",
		title: "actions.quickOpen",
		icon: "fileText",
		keywords:
			"quick open file by name go to 快速打开 按文件名打开文件 查找文件",
		// 不用 ⇧E：Ctrl+Shift+E 在 Firefox 是网络监视器，在 Edge 是侧栏搜索
		combos: [mod("1", true)],
		// 从命令面板里选它时换成文件模式，面板不关
		keepOpen: true,
	},
	{
		id: "searchContent",
		scope: "thread",
		title: "actions.searchContent",
		icon: "search",
		keywords:
			"search in files project find content grep 在项目里搜索内容 全文 代码",
		combos: [mod("f", true)],
	},
	{
		id: "findInThread",
		scope: "thread",
		title: "actions.findInThread",
		icon: "search",
		keywords: "find in conversation thread 查找 对话 当前 线程",
		combos: [mod("f")],
	},
	{
		id: "roleNext",
		scope: "thread",
		title: "inputSettings.shortcuts.roleNext",
		icon: "robot",
		combos: [mod("p")],
	},
	{
		id: "rolePrev",
		scope: "thread",
		title: "inputSettings.shortcuts.rolePrev",
		icon: "robot",
		combos: [mod("p", true)],
	},
	{
		id: "switchModel",
		scope: "thread",
		title: "actions.switchModel",
		icon: "cpu",
		keywords: "switch model",
		combos: [],
	},
	{
		id: "abortRun",
		scope: "thread",
		title: "actions.abortRun",
		icon: "stop",
		keywords: "abort stop 中断回合 停止",
		combos: [],
	},
	{
		id: "fork",
		scope: "thread",
		title: "actions.fork",
		icon: "fork",
		keywords: "fork current thread 从当前线程分叉（Fork） 分支",
		combos: [],
	},
	{
		id: "share",
		scope: "thread",
		title: "actions.share",
		icon: "share",
		keywords: "share",
		combos: [],
	},
	{
		id: "export",
		scope: "thread",
		title: "actions.export",
		icon: "download",
		keywords: "export download markdown json html 导出 下载 对话",
		combos: [],
	},
	{
		id: "archive",
		scope: "thread",
		title: "actions.archive",
		icon: "archive",
		keywords: "archive",
		combos: [],
	},
	{
		id: "terminalSearch",
		scope: "terminal",
		title: "terminal.search.action",
		icon: "search",
		keywords: "terminal find search scrollback 终端 搜索 查找",
		combos: [mod("f")],
	},
] as const satisfies readonly Definition[];

export type ActionId = (typeof definitions)[number]["id"];
export interface AppAction extends Definition {
	id: ActionId;
	title: (typeof definitions)[number]["title"];
}
export const ACTIONS: readonly AppAction[] = definitions;
export const SECTION_ACTIONS = {
	threads: "sections",
	assistant: "sectionBots",
	projects: "sectionProjects",
	more: "sectionMore",
} as const satisfies Record<SectionId, ActionId>;

export function actionById(id: ActionId): AppAction {
	const action = ACTIONS.find((a) => a.id === id);
	if (!action) throw new Error(`Unknown action: ${id}`);
	return action;
}

export type Keymap = Partial<Record<ActionId, readonly KeyCombo[] | null>>;
const STORAGE_KEY = "oryn.keymap";
const reserved = [
	"Control",
	"Meta",
	"Alt",
	"Shift",
	"AltGraph",
	"Enter",
	"Tab",
	"Escape",
	"Dead",
	"Process",
	"Unidentified",
];

function validCombo(value: unknown): value is KeyCombo {
	if (!value || typeof value !== "object") return false;
	const c = value as Partial<KeyCombo>;
	return (
		c.mod === true &&
		typeof c.key === "string" &&
		c.key.length > 0 &&
		!reserved.includes(c.key) &&
		typeof c.code === "string" &&
		(c.shift === undefined || typeof c.shift === "boolean") &&
		(c.alt === undefined || typeof c.alt === "boolean")
	);
}

/** 存着的原样内容，含本版本不认识的动作（开着的另一个标签页可能是别的版本）；无法解析的旧数据当作没有。存储不可用时抛出。 */
function readStored(): Record<string, unknown> {
	const text = localStorage.getItem(STORAGE_KEY);
	if (text === null) return {};
	try {
		const saved: unknown = JSON.parse(text);
		return saved && typeof saved === "object" && !Array.isArray(saved)
			? { ...saved }
			: {};
	} catch {
		return {};
	}
}

export function loadKeymap(): Keymap {
	const map: Keymap = {};
	try {
		const saved = readStored();
		for (const { id } of ACTIONS) {
			const value = saved[id];
			if (
				value === null ||
				(Array.isArray(value) && value.length && value.every(validCombo))
			)
				map[id] = value;
		}
	} catch {
		/* 隐私模式：用默认键。 */
	}
	return map;
}

const keymap = createStore<Keymap>(loadKeymap);
/** 上次没能写进存储：改动只在本页，不能再用存储里的旧内容盖掉它 */
let detached = false;

/** 所有标签页共用一份，改之前与别处改了之后都以存储里的为准。 */
function syncKeymap(): Keymap {
	if (!detached) keymap.setState(loadKeymap(), true);
	return keymap.getState();
}

if (typeof window !== "undefined")
	window.addEventListener("storage", (e) => {
		if (e.key === null || e.key === STORAGE_KEY) syncKeymap();
	});

export function useKeymap(): Keymap {
	return useStore(keymap);
}

export interface DisplacedDefault {
	combo: KeyCombo;
	/** 显式设了这个键的动作 */
	owner: AppAction;
}

/**
 * 终端里和终端外的两个动作默认键相同（终端搜索与在对话中查找都是 Ctrl/⌘+F）时，按焦点位置区分，不算相撞。
 */
function sharesDefault(a: AppAction, b: AppAction): boolean {
	return (
		(a.scope === "terminal") !== (b.scope === "terminal") &&
		a.combos.some((x) => b.combos.some((y) => combosClash(x, y)))
	);
}

interface Defaults {
	active: readonly KeyCombo[];
	displaced: readonly DisplacedDefault[];
}

// 每次按键都会查询：键位对象不可变，按对象记住结果
const defaultsCache = new WeakMap<Keymap, Map<ActionId, Defaults>>();

/**
 * 没有自定义值的动作的默认键：与其他动作的自定义键相撞的让位，自定义键释放后自动恢复。
 * 动作的作用域不同也算相撞（`sharesDefault` 除外），与 `setBinding` 一致。
 */
function defaultsOf(action: AppAction, map: Keymap): Defaults {
	let cached = defaultsCache.get(map);
	if (!cached) {
		cached = new Map();
		defaultsCache.set(map, cached);
	}
	let result = cached.get(action.id);
	if (!result) {
		const active: KeyCombo[] = [];
		const displaced: DisplacedDefault[] = [];
		for (const combo of action.combos) {
			const owner = ACTIONS.find(
				(other) =>
					other.id !== action.id &&
					!sharesDefault(other, action) &&
					map[other.id]?.some((c) => combosClash(c, combo)),
			);
			if (owner) displaced.push({ combo, owner });
			else active.push(combo);
		}
		result = { active, displaced };
		cached.set(action.id, result);
	}
	return result;
}

/** 动作当前生效的键：有自定义值时用自定义值，否则是没有让位的默认键。 */
export function effectiveCombos(
	action: AppAction,
	map: Keymap,
): readonly KeyCombo[] {
	const value = map[action.id];
	return value === undefined ? defaultsOf(action, map).active : (value ?? []);
}

/** 已让位的默认键及各自的占用者；动作有自定义值（含禁用）时为空。 */
export function displacedDefaults(
	action: AppAction,
	map: Keymap,
): readonly DisplacedDefault[] {
	return map[action.id] === undefined ? defaultsOf(action, map).displaced : [];
}

/** 清空所有自定义键，包括别的标签页改的。 */
export function resetKeymap(): void {
	keymap.setState({}, true);
	try {
		localStorage.removeItem(STORAGE_KEY);
		detached = false;
	} catch {
		detached = true;
	}
}

/** 由绑定决定按字符还是按物理键匹配，不能从事件的 DigitN 推断用户要触发数字动作。 */
function matchesCombo(binding: KeyCombo, input: KeyCombo): boolean {
	if (!!binding.alt !== !!input.alt || !!binding.mod !== !!input.mod)
		return false;
	// 有些布局必须按 Shift 才能输入 /；同时保留原助手快捷键的物理 Slash 回退。
	if (binding.key === "/") return input.key === "/" || input.code === "Slash";
	if (!!binding.shift !== !!input.shift) return false;
	if (/^Digit\d$/.test(binding.code) && /^\d$/.test(binding.key))
		return binding.code === input.code;
	return (
		binding.key.toLowerCase() === input.key.toLowerCase() ||
		(binding.code === input.code &&
			(binding.code === "Slash" || binding.code === "KeyP"))
	);
}

function combosClash(a: KeyCombo, b: KeyCombo): boolean {
	return matchesCombo(a, b) || matchesCombo(b, a);
}

/**
 * 成功返回 undefined。全局与线程动作会同时生效，改键和恢复均不可占用对方的键。
 * 只改存储里这一个动作的值：别的标签页改过的其他动作照样留着，也参与冲突判断。
 */
export function setBinding(
	action: AppAction,
	value: readonly KeyCombo[] | null | undefined,
): AppAction | undefined {
	const current = syncKeymap();
	const combos = value === undefined ? action.combos : (value ?? []);
	// 对方的键按改动前的键位取：按改动后的取，对方的默认键已经让位，冲突就查不出来
	const conflict = ACTIONS.find(
		(other) =>
			other.id !== action.id &&
			!sharesDefault(other, action) &&
			effectiveCombos(other, current).some((b) =>
				combos.some((a) => combosClash(a, b)),
			),
	);
	if (conflict) return conflict;
	const map = { ...current };
	if (value === undefined) delete map[action.id];
	else map[action.id] = value;
	keymap.setState(map, true);
	try {
		const stored = detached ? { ...current } : readStored();
		if (value === undefined) Reflect.deleteProperty(stored, action.id);
		else Reflect.set(stored, action.id, value);
		if (Object.keys(stored).length)
			localStorage.setItem(STORAGE_KEY, JSON.stringify(stored));
		else localStorage.removeItem(STORAGE_KEY);
		detached = false;
	} catch {
		// 存储不可写时仍在当前标签生效
		detached = true;
	}
}

function eventCombo(e: KeyboardEvent): KeyCombo | undefined {
	if (
		isImeKeyEvent(e) ||
		!(e.ctrlKey || e.metaKey) ||
		e.getModifierState("AltGraph")
	)
		return;
	const combo = {
		key: e.key.length === 1 ? e.key.toLowerCase() : e.key,
		code: e.code,
		mod: true,
		shift: e.shiftKey,
		alt: e.altKey,
	};
	if (validCombo(combo)) return combo;
}

export function recordCombo(e: KeyboardEvent): KeyCombo | undefined {
	const combo = eventCombo(e);
	if (!combo) return;
	// AZERTY 数字行不按 Shift 时产生符号，录制为物理数字；保留斜线和 Shift 输入的字符。
	if (!combo.shift && combo.key !== "/") {
		const digit = /^Digit(\d)$/.exec(combo.code)?.[1];
		if (digit) combo.key = digit;
	}
	return combo;
}

type Handlers = Partial<Record<ActionId, (() => void) | undefined>>;
const owners = new Set<{ current: Handlers }>();
const available = createStore<readonly AppAction[]>(() => []);

function handler(id: ActionId) {
	for (const owner of owners) if (owner.current[id]) return owner.current[id];
}

function refresh() {
	available.setState(
		ACTIONS.filter(({ id }) => handler(id)),
		true,
	);
}

export function useAvailableActions(): readonly AppAction[] {
	return useStore(available);
}

export function runAction(id: ActionId): boolean {
	const run = handler(id);
	if (!run) return false;
	run();
	if (!actionById(id).keepOpen) closePalette(false);
	return true;
}

const TERMINAL_SCOPE = ".xterm, [data-terminal-scope]";

function matchesAction(action: AppAction, combo: KeyCombo): boolean {
	return effectiveCombos(action, keymap.getState()).some((c) =>
		matchesCombo(c, combo),
	);
}

/** 按键是否命中某个已注册的该作用域动作：xterm 据此把键留给注册表，不发给 PTY。 */
export function isScopedActionKey(
	e: KeyboardEvent,
	scope: AppAction["scope"],
): boolean {
	const combo = eventCombo(e);
	return (
		!!combo &&
		available
			.getState()
			.some((action) => action.scope === scope && matchesAction(action, combo))
	);
}

function dispatch(e: KeyboardEvent) {
	if (e.defaultPrevented || !(e.ctrlKey || e.metaKey)) return;
	const target = e.target instanceof Element ? e.target : null;
	const inTerminal = !!target?.closest(TERMINAL_SCOPE);
	// 终端、代码编辑器与富文本里只分发终端动作（焦点在终端时），其余键交给它们自己
	const editor = !!target?.closest(
		'.xterm, .xterm-helper-textarea, .cm-editor, [contenteditable]:not([contenteditable="false"])',
	);
	const combo = eventCombo(e);
	if (!combo) return;
	const hits = available.getState().filter(
		(a) =>
			(a.scope === "terminal" ? inTerminal : !editor) &&
			// 焦点在终端的搜索框里时，查找归终端；终端搜索改了键也不转给对话
			!(inTerminal && a.id === "findInThread") &&
			matchesAction(a, combo),
	);
	const action = hits[0];
	if (!action) return;
	if (action.notInInput && target?.closest("input, textarea, select")) return;
	e.preventDefault();
	if (!e.repeat) runAction(action.id);
}

/** 每次提交后使用最新的闭包；只在可用动作集合变化时通知面板，避免把输入或流式更新广播出去。 */
export function useRegisterActions(handlers: Handlers): void {
	const owner = useRef(handlers);
	useLayoutEffect(() => {
		const prev = owner.current;
		owner.current = handlers;
		if (ACTIONS.some(({ id }) => !!prev[id] !== !!handlers[id])) refresh();
	});
	useLayoutEffect(() => {
		if (!owners.size) window.addEventListener("keydown", dispatch);
		owners.add(owner);
		refresh();
		return () => {
			owners.delete(owner);
			if (!owners.size) window.removeEventListener("keydown", dispatch);
			refresh();
		};
	}, []);
}
