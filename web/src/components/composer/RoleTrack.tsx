/**
 * 角色模型轮换：Ctrl+P / Shift+Ctrl+P（mac ⌘P）按 omp 的 cycleOrder 切换角色模型，切换时在输入坞上方浮出角色轨道。
 * 解析规则在 `lib/model-roles.ts`；这里负责取数（get_settings / get_model_roles 走线程，React Query 缓存，agent 能应答时预取；
 * 解析别名与回退链用的模型列表取中央模型目录 `useModelCatalog`）、
 * 切换（`lib/model-select.ts`：新 Core 发 oryn_select_model，旧 Core 回退 set_model + set_thinking_level；按序合并连按）、
 * 托盘闪色与读屏播报（轨道本身是 `RoleRail.tsx`，首页共用）。当前格：线程里有来源记录时只认记录（`recordedRoleIndex`，不读写本机记忆）；
 * 没有记录（旧 Core）时沿用本机记忆 + 现有的匹配逻辑。线程模型对话框（`thread/Dialogs.tsx` 的 `ModelDialog`，统一选择器
 * `ModelPicker`）的角色行由 `roleEntries` 组装，走同一套取数与切换。
 */
import {
	type QueryClient,
	useQuery,
	useQueryClient,
} from "@tanstack/react-query";
import {
	memo,
	type ReactNode,
	type RefObject,
	useEffect,
	useMemo,
} from "react";
import { useStore } from "zustand";
import { useShallow } from "zustand/react/shallow";
import { createStore } from "zustand/vanilla";
import { useIdentity, useRoleIdentities } from "../../api/identity-queries";
import {
	modelCatalogQuery,
	useModelCatalog,
} from "../../api/model-catalog-queries";
import i18n from "../../i18n";
import {
	buildRoleSlots,
	type CurrentModel,
	currentRoleIndex,
	lastModelChangeRole,
	type ModelRef,
	parseCycleOrder,
	type RoleEntry,
	type RoleMemory,
	type RoleSlot,
	recordedRoleIndex,
	roleHue,
	slotSelector,
	stepRole,
} from "../../lib/model-roles";
import { selectRole } from "../../lib/model-select";
import { roleLabel } from "../../lib/role-label";
import { type SourceTrail, siteRoleFaces, trailOf } from "../../lib/turn-role";
import type { OmpCommand, SessionState } from "../../omp/types";
import { realtime } from "../../realtime/socket";
import { agentQueryable, getThreadStore, useThread } from "../../state/stores";
import { type AccentName, useTheme } from "../../state/theme";
import { activeBranch } from "../../state/transcript";
import { uiStore } from "../../state/ui";
import type { PickerEntry } from "../model-picker/ModelPicker";
import { IdentityAvatar } from "../ui/IdentityAvatar";
import { describeError } from "../ui/primitives";
import { type RailSlot, RoleRail } from "./RoleRail";

// ---------------------------------------------------------------- 取数

const SETTINGS_FRAME: OmpCommand = {
	type: "get_settings",
	paths: ["cycleOrder"],
};
const ROLES_FRAME: OmpCommand = { type: "get_model_roles" };
/**
 * 角色配置很少变：30 秒内视为新鲜。按键时有缓存（哪怕过期）就直接用、后台再刷新，不让按键等网络；
 * 线程页在 agent 能应答时就预取（RoleTrack），首次按键也不用等。
 */
const STALE_MS = 30_000;

/** 与 `Dialogs.tsx` 的 `useRpc` 同一种 key，两边共用缓存。 */
const rpcKey = (threadId: string, frame: OmpCommand) =>
	["rpc", threadId, frame] as const;

interface SettingsData {
	values?: Record<string, unknown>;
}
interface RolesData {
	roles?: RoleEntry[];
}

function rpcQuery<T>(threadId: string, frame: OmpCommand) {
	return {
		queryKey: rpcKey(threadId, frame),
		queryFn: async () => ((await realtime.cmd(threadId, frame)) ?? {}) as T,
		staleTime: STALE_MS,
		retry: false,
	};
}

/** 有配置值却没有 `selected` 的角色（别名、回退链、不在候选里）需要模型目录来解析。 */
const needsModels = (entries: readonly RoleEntry[]) =>
	entries.some((e) => !e.selected && !!e.model);

interface RoleData {
	order: string[];
	entries: RoleEntry[];
	available: ModelRef[];
}

/**
 * 按键时取数据：有缓存（哪怕已过期）直接用，过期的在后台刷新；完全没有缓存才等请求。
 * 旧版 omp 没有 get_settings 时用默认顺序。
 */
async function fetchRoleData(
	qc: QueryClient,
	threadId: string,
): Promise<RoleData> {
	const [settings, roles] = await Promise.all([
		qc
			.ensureQueryData({
				...rpcQuery<SettingsData>(threadId, SETTINGS_FRAME),
				revalidateIfStale: true,
			})
			.catch(() => undefined),
		qc.ensureQueryData({
			...rpcQuery<RolesData>(threadId, ROLES_FRAME),
			revalidateIfStale: true,
		}),
	]);
	const entries = roles.roles ?? [];
	// 目录含全部种类（tiny 等角色可能指向非 chat 模型）；读不到时只靠 `selected` 解析
	const available = needsModels(entries)
		? ((
				await qc
					.ensureQueryData({ ...modelCatalogQuery(), revalidateIfStale: true })
					.catch(() => undefined)
			)?.models ?? [])
		: [];
	return {
		order: parseCycleOrder(settings?.values?.cycleOrder),
		entries,
		available,
	};
}

function currentOf(
	state: SessionState | null | undefined,
): CurrentModel | undefined {
	const m = state?.model;
	if (!m) return undefined;
	return {
		provider: m.provider,
		id: m.id,
		name: m.name,
		thinkingLevel:
			state.thinkingConfigured ??
			state.configuredThinkingLevel ??
			state.thinkingLevel,
	};
}

/** 不是给人手动切换用的内置角色（审阅、子任务、提交信息、标题、记忆、任务小组件）：对话框里收进「更多」。 */
const SYSTEM_ROLES: Record<string, true> = {
	advisor: true,
	task: true,
	commit: true,
	tiny: true,
	memory: true,
	widget: true,
};

interface RoleGroups {
	cycle: RoleSlot[];
	others: RoleSlot[];
	more: RoleSlot[];
}

/** 轮换轨道（cycleOrder）+ 对话框额外列出的可见 chat 角色。 */
function groupSlots(
	data: RoleData,
	cur: CurrentModel | undefined,
	withExtras: boolean,
): RoleGroups {
	const inOrder = new Set(data.order);
	const extras = withExtras
		? data.entries.filter(
				(e) => e.section === "chat" && !e.hidden && !inOrder.has(e.id),
			)
		: [];
	const othersIds = extras
		.filter((e) => !Object.hasOwn(SYSTEM_ROLES, e.id))
		.map((e) => e.id);
	const moreIds = extras
		.filter((e) => Object.hasOwn(SYSTEM_ROLES, e.id))
		.map((e) => e.id);
	const all = buildRoleSlots(
		[...data.order, ...othersIds, ...moreIds],
		data.entries,
		data.available,
		cur,
	);
	const n = all.length - othersIds.length - moreIds.length;
	return {
		cycle: all.slice(0, n),
		others: all.slice(n, n + othersIds.length),
		more: all.slice(n + othersIds.length),
	};
}

// ---------------------------------------------------------------- 切换状态（按线程）

interface RoleThreadState {
	/** 已请求、尚未生效的目标角色：轨道立刻滑到它。 */
	pending?: string;
	/** 每次切换请求（或「只有一个角色」的提示）递增，驱动轨道浮出与托盘闪色。 */
	flash: number;
	announce: string;
	message?: { tone: "info" | "error"; text: string };
}

interface RoleStoreState {
	threads: Record<string, RoleThreadState>;
	/** 本地记住的上一次选择（同时写 localStorage，按线程）。 */
	memory: Record<string, RoleMemory | null>;
}

const roleStore = createStore<RoleStoreState>(() => ({
	threads: {},
	memory: {},
}));

const EMPTY_THREAD: RoleThreadState = { flash: 0, announce: "" };

const MAX_ROLE_THREADS = 32;

function trimRecord<T>(rec: Record<string, T>): Record<string, T> {
	const keys = Object.keys(rec);
	if (keys.length <= MAX_ROLE_THREADS) return rec;
	const drop = keys.length - MAX_ROLE_THREADS;
	const next: Record<string, T> = {};
	for (let i = drop; i < keys.length; i++) {
		const k = keys[i] as string;
		next[k] = rec[k] as T;
	}
	return next;
}

function patchThread(
	threadId: string,
	patch: (s: RoleThreadState) => Partial<RoleThreadState>,
) {
	roleStore.setState((st) => {
		const cur = st.threads[threadId] ?? EMPTY_THREAD;
		return {
			threads: trimRecord({
				...st.threads,
				[threadId]: { ...cur, ...patch(cur) },
			}),
		};
	});
}

const MEMORY_KEY = (threadId: string) => `oryn.role.${threadId}`;

function readMemory(threadId: string): RoleMemory | undefined {
	const st = roleStore.getState().memory;
	if (Object.hasOwn(st, threadId)) return st[threadId] ?? undefined;
	let mem: RoleMemory | null = null;
	try {
		const raw = globalThis.localStorage?.getItem(MEMORY_KEY(threadId));
		const v = raw ? (JSON.parse(raw) as Partial<RoleMemory>) : null;
		if (
			v &&
			typeof v.role === "string" &&
			typeof v.provider === "string" &&
			typeof v.id === "string"
		)
			mem = {
				role: v.role,
				provider: v.provider,
				id: v.id,
				thinkingLevel:
					typeof v.thinkingLevel === "string" ? v.thinkingLevel : undefined,
			};
	} catch {
		// 隐私模式或内容损坏：当作没有记忆
	}
	roleStore.setState((s) => ({
		memory: trimRecord({ ...s.memory, [threadId]: mem }),
	}));
	return mem ?? undefined;
}

function writeMemory(threadId: string, mem: RoleMemory) {
	roleStore.setState((s) => ({ memory: { ...s.memory, [threadId]: mem } }));
	try {
		globalThis.localStorage?.setItem(MEMORY_KEY(threadId), JSON.stringify(mem));
	} catch {
		// 忽略
	}
}

/** 测试用：清空切换状态与记忆。 */
export function resetRoleState() {
	roleStore.setState({ threads: {}, memory: {} });
}

export { roleLabel };

/** 禁用格的悬停说明。 */
export function slotProblem(slot: RoleSlot): string | undefined {
	if (slot.status === "unresolved")
		return i18n.t("roles.unresolved", { raw: slot.raw ?? "" });
	if (slot.status === "unconfigured") return i18n.t("roles.unconfigured");
	return undefined;
}

/** 重读会话 state 写回线程 store（切模型、改级别之后）。 */
export async function refreshState(threadId: string) {
	const state = (await realtime.cmd(threadId, {
		type: "get_state",
	})) as SessionState;
	getThreadStore(threadId)
		.getState()
		.apply([{ type: "state", state }]);
}

/** 新 Core 切换后等来源记录入库的上限：记录到了轨道才从「在途」落到「当前」，不闪一下空白。 */
const RECORD_WAIT_MS = 3000;

/** 等线程活动分支末端的来源记录指向 `role`（最多 RECORD_WAIT_MS，超时照常结束）。 */
function waitForRecord(threadId: string, role: string): Promise<void> {
	const store = getThreadStore(threadId);
	const hit = () => {
		const s = store.getState();
		return (
			trailOf(activeBranch(s.entries, s.leafEntryId), s.startTrail).record
				?.role === role
		);
	};
	if (hit()) return Promise.resolve();
	return new Promise((resolve) => {
		const done = () => {
			clearTimeout(timer);
			unsubscribe();
			resolve();
		};
		const timer = setTimeout(done, RECORD_WAIT_MS);
		const unsubscribe = store.subscribe(() => {
			if (hit()) done();
		});
	});
}

/**
 * 当前角色在 `slots` 里的下标：有来源记录的线程只认记录（不读本机记忆）；
 * 没有记录（旧 Core）的线程沿用本机记忆 + 最后一条 model_change 的 role + 模型匹配。
 */
function roleIndex(
	slots: readonly RoleSlot[],
	cur: CurrentModel | undefined,
	threadId: string,
	trail: SourceTrail,
	lastRole: string | undefined,
): number {
	return trail.tracked
		? recordedRoleIndex(slots, cur, trail)
		: currentRoleIndex(slots, cur, readMemory(threadId), lastRole);
}

/**
 * 每个线程一个串行的切换工作者：连按时只保留最新目标（连同它的级别），在途的一次做完后再切到它（不乱序、不堆积）。
 * 刷新状态也在循环里：刷新期间排入的新目标在刷新返回后接着处理，队列确实为空才结束并清 `pending`。
 * 新 Core 路径在清 `pending` 之前等来源记录入库；旧 Core 路径没有记录，改写本机记忆。
 */
const workers = new Map<
	string,
	{ want?: RoleSlot; level?: string; running: boolean }
>();

async function drain(threadId: string) {
	const w = workers.get(threadId);
	if (!w || w.running) return;
	w.running = true;
	let last: RoleSlot | undefined;
	let lastLegacy = false;
	try {
		for (;;) {
			const slot = w.want;
			if (slot) {
				const level = w.level;
				w.want = undefined;
				w.level = undefined;
				const model = slot.model;
				if (!model) continue;
				const { legacy } = await selectRole(threadId, slot);
				// 连同级别切换（模型对话框里点别的 role 的级别）：角色切好后级别与预设不同再改
				const changed = level !== undefined && level !== slot.thinkingLevel;
				if (changed)
					await realtime.cmd(threadId, {
						type: "set_thinking_level",
						level: level as "auto",
					});
				if (legacy)
					writeMemory(threadId, {
						role: slot.id,
						provider: model.provider,
						id: model.id,
						thinkingLevel: changed ? level : slot.thinkingLevel,
					});
				last = slot;
				lastLegacy = legacy;
				continue;
			}
			if (!last) break;
			await refreshState(threadId);
			// 刷新期间又排入了新目标：先切过去，最后再刷新一次
			if (w.want) continue;
			if (!lastLegacy) {
				await waitForRecord(threadId, last.id);
				if (w.want) continue;
			}
			const role = roleLabel(last);
			const model = last.model?.name || last.model?.id || "";
			patchThread(threadId, () => ({
				announce: i18n.t("roles.switched", { role, model }),
			}));
			break;
		}
	} catch (e) {
		w.want = undefined;
		w.level = undefined;
		patchThread(threadId, () => ({
			message: { tone: "error", text: describeError(e, i18n.t) },
		}));
	} finally {
		w.running = false;
		patchThread(threadId, () => ({ pending: undefined }));
	}
}

/**
 * 切到某个角色：轨道立刻滑过去，命令按序发出。Ctrl+P、轨道点击与模型对话框共用。
 * `level`：连同思考级别一起切（与角色预设不同时切好后再发 `set_thinking_level`）；连按时以最后一次为准。
 */
export function requestRole(threadId: string, slot: RoleSlot, level?: string) {
	if (slot.status !== "ok") return;
	patchThread(threadId, (s) => ({
		pending: slot.id,
		flash: s.flash + 1,
		message: undefined,
	}));
	let w = workers.get(threadId);
	if (!w) {
		w = { running: false };
		workers.set(threadId, w);
	}
	w.want = slot;
	w.level = level;
	void drain(threadId);
}

/** `fetchRoleData` 能不等网络直接拿到全部数据（过期的也算）。 */
function roleDataCached(qc: QueryClient, threadId: string): boolean {
	const roles = qc.getQueryData<RolesData>(rpcKey(threadId, ROLES_FRAME));
	if (!roles) return false;
	if (qc.getQueryData(rpcKey(threadId, SETTINGS_FRAME)) === undefined)
		return false;
	return (
		!needsModels(roles.roles ?? []) ||
		qc.getQueryData(modelCatalogQuery().queryKey) !== undefined
	);
}

/** 按方向切到下一个可用角色（omp `cycleRoleModels`）。 */
export async function cycleRole(
	qc: QueryClient,
	threadId: string,
	dir: 1 | -1,
) {
	// 按键要等的数据（角色、cycleOrder、需要时的模型目录）有任何一样没缓存：先把轨道浮出来（显示占位），按键立刻有反馈
	if (!roleDataCached(qc, threadId))
		patchThread(threadId, (s) => ({ flash: s.flash + 1, message: undefined }));
	let data: RoleData;
	try {
		data = await fetchRoleData(qc, threadId);
	} catch (e) {
		patchThread(threadId, (s) => ({
			flash: s.flash + 1,
			message: { tone: "error", text: describeError(e, i18n.t) },
		}));
		return;
	}
	const ts = getThreadStore(threadId).getState();
	const cur = currentOf(ts.state);
	const { cycle } = groupSlots(data, cur, false);
	const pending = roleStore.getState().threads[threadId]?.pending;
	const from = pending
		? cycle.findIndex((s) => s.id === pending)
		: roleIndex(
				cycle,
				cur,
				threadId,
				trailOf(activeBranch(ts.entries, ts.leafEntryId), ts.startTrail),
				lastModelChangeRole(ts.entries),
			);
	const next = stepRole(cycle, from, dir);
	const slot = next === undefined ? undefined : cycle[next];
	if (!slot) {
		patchThread(threadId, (s) => ({
			flash: s.flash + 1,
			message: { tone: "info", text: i18n.t("roles.onlyOne") },
		}));
		return;
	}
	requestRole(threadId, slot);
}

// ---------------------------------------------------------------- 视图数据

export interface RoleView extends RoleGroups {
	isPending: boolean;
	error: unknown;
	/** 当前角色（cycleOrder 内外都算，cycleOrder 优先命中）。 */
	currentId?: string;
	/** 轨道里当前高亮的格：在途目标优先，否则当前角色。 */
	trackId?: string;
	/** 当前实际生效的思考级别（与输入坞思考圆圈的配置值同源），可能被手动改得和角色预设不同。 */
	currentLevel?: string;
	/** 当前主题色：轨道色板据此跳过和强调色相近的色相。 */
	accent: AccentName;
}

/** 角色视图：`withExtras` 时额外列出 cycleOrder 以外的可见 chat 角色（模型对话框用）。 */
export function useRoleView(
	threadId: string,
	enabled: boolean,
	withExtras = false,
): RoleView {
	const settings = useQuery({
		...rpcQuery<SettingsData>(threadId, SETTINGS_FRAME),
		enabled,
	});
	const roles = useQuery({
		...rpcQuery<RolesData>(threadId, ROLES_FRAME),
		enabled,
	});
	const entries = roles.data?.roles;
	const wantModels = !!entries && needsModels(entries);
	const models = useModelCatalog(enabled && wantModels);
	const cur = useThread(
		threadId,
		useShallow((s) => {
			const m = s.state?.model;
			return {
				provider: m?.provider,
				id: m?.id,
				name: m?.name,
				thinkingLevel:
					s.state?.thinkingConfigured ??
					s.state?.configuredThinkingLevel ??
					s.state?.thinkingLevel,
			};
		}),
	);
	const currentModel: CurrentModel | undefined = useMemo(
		() =>
			cur.provider && cur.id
				? {
						provider: cur.provider,
						id: cur.id,
						name: cur.name,
						thinkingLevel: cur.thinkingLevel,
					}
				: undefined,
		[cur.provider, cur.id, cur.name, cur.thinkingLevel],
	);
	const threadEntries = useThread(threadId, (s) => s.entries);
	const leaf = useThread(threadId, (s) => s.leafEntryId);
	const startTrail = useThread(threadId, (s) => s.startTrail);
	const pending = useStore(roleStore, (s) => s.threads[threadId]?.pending);
	const memory = useStore(roleStore, (s) => s.memory[threadId]);
	const lastRole = useMemo(
		() => lastModelChangeRole(threadEntries),
		[threadEntries],
	);
	const trail = useMemo(
		() => trailOf(activeBranch(threadEntries, leaf), startTrail),
		[threadEntries, leaf, startTrail],
	);
	const settingsDone = !settings.isPending || settings.isError;
	const modelsDone = !wantModels || !models.isPending || models.isError;
	const ready = !!entries && settingsDone && modelsDone;
	const groups = useMemo<RoleGroups>(() => {
		if (!ready || !entries) return { cycle: [], others: [], more: [] };
		return groupSlots(
			{
				order: parseCycleOrder(settings.data?.values?.cycleOrder),
				entries,
				available: models.data?.models ?? [],
			},
			currentModel,
			withExtras,
		);
	}, [ready, entries, settings.data, models.data, currentModel, withExtras]);
	const accent = useTheme((s) => s.accent);
	const { currentId, cycleCurrent } = useMemo(() => {
		void memory;
		const all = [...groups.cycle, ...groups.others, ...groups.more];
		return {
			currentId:
				all[roleIndex(all, currentModel, threadId, trail, lastRole)]?.id,
			cycleCurrent:
				groups.cycle[
					roleIndex(groups.cycle, currentModel, threadId, trail, lastRole)
				]?.id,
		};
	}, [groups, currentModel, threadId, trail, lastRole, memory]);
	return {
		...groups,
		isPending: enabled && !ready && !roles.isError,
		error: roles.error,
		currentId,
		trackId: pending ?? cycleCurrent,
		currentLevel: currentModel?.thinkingLevel,
		accent,
	};
}

/** 一格的角色色：轨道里按 cycleOrder 位置取色板（跳过和当前强调色相近的色相），其余用固定或哈希色相。 */
export function slotHue(
	slot: RoleSlot,
	view: Pick<RoleView, "cycle" | "accent">,
): string {
	return roleHue(slot.id, view.cycle.indexOf(slot), view.accent);
}

/**
 * role 的头像：与回合头、Ctrl+P 轨道同一套规则（turn-role 的 siteRoleFaces）：没进身份表的 role 用默认 Agent 身份。
 */
export function useRoleAvatar(): (roleId: string) => RailSlot["avatar"] {
	const identities = useRoleIdentities().data?.roles;
	const agent = useIdentity("agent").data;
	return useMemo(() => {
		const faces = new Map(siteRoleFaces(identities).map((f) => [f.role, f]));
		return (roleId: string): RailSlot["avatar"] => {
			const face = faces.get(roleId);
			return face
				? {
						identity: {
							avatarIcon: face.avatarIcon,
							avatarImage: face.avatarImage,
						},
						of: "role",
						glyph: face.glyph,
					}
				: {
						identity: {
							avatarIcon: agent?.avatarIcon,
							avatarImage: agent?.avatarImage,
						},
						of: "agent",
					};
		};
	}, [identities, agent]);
}

/**
 * 角色视图 → 统一选择器（`ModelPicker`）的对象行：cycleOrder、其余 chat 角色在前，后台角色收进「更多角色」。
 * 头像与首页对象胶囊、Ctrl+P 轨道一致；行尾级别图标：当前角色画实际生效的级别，其余画预设。
 */
export function roleEntries(
	view: RoleView,
	avatar: (roleId: string) => RailSlot["avatar"],
): PickerEntry[] {
	const entry = (slot: RoleSlot, more: boolean): PickerEntry => {
		const ok = slot.status === "ok";
		const a = avatar(slot.id);
		return {
			key: slot.id,
			name: roleLabel(slot),
			face: (
				<IdentityAvatar
					identity={a.identity}
					of={a.of}
					glyph={a.glyph}
					size={18}
					shape="circle"
				/>
			),
			model: ok ? slot.model : undefined,
			level:
				slot.id === view.currentId ? view.currentLevel : slot.thinkingLevel,
			hint: slot.raw,
			problem: ok ? undefined : slotProblem(slot),
			more,
			data: { role: slot.id },
		};
	};
	return [
		...view.cycle.map((s) => entry(s, false)),
		...view.others.map((s) => entry(s, false)),
		...view.more.map((s) => entry(s, true)),
	];
}

// ---------------------------------------------------------------- 快捷键与轨道

/** Ctrl+P / Shift+Ctrl+P（mac ⌘P）：线程页循环切换角色模型，并屏蔽浏览器的打印。 */
export function useRoleShortcut(threadId: string) {
	const qc = useQueryClient();
	useEffect(() => {
		const onKey = (e: KeyboardEvent) => {
			if (!(e.ctrlKey || e.metaKey) || e.altKey) return;
			if (e.key.toLowerCase() !== "p" && e.code !== "KeyP") return;
			e.preventDefault();
			// 对话框打开时只屏蔽打印，不切换
			if (uiStore.getState().dialog) return;
			void cycleRole(qc, threadId, e.shiftKey ? -1 : 1);
		};
		window.addEventListener("keydown", onKey);
		return () => window.removeEventListener("keydown", onKey);
	}, [qc, threadId]);
}

/**
 * 线程页的角色轨：切换时浮在输入坞托盘上方（RoleRail），同时托盘描边闪一下目标角色色。
 * `anchorRef` 是托盘里 Composer 的根节点：轨道定位到整个托盘上方，闪色加在托盘上。
 * agent 能应答时就取好角色数据（与按键共用缓存），首次 Ctrl+P 不用等网络。
 */
export const RoleTrack = memo(function RoleTrack({
	threadId,
	anchorRef,
}: {
	threadId: string;
	anchorRef: RefObject<HTMLDivElement | null>;
}): ReactNode {
	const thread = useStore(
		roleStore,
		(s) => s.threads[threadId] ?? EMPTY_THREAD,
	);
	const queryable = useThread(threadId, agentQueryable);
	// 按过一次之后不再看 agent 状态：orb 挂起时也要能显示错误提示
	const view = useRoleView(threadId, queryable || thread.flash > 0);
	const { cycle, accent } = view;
	const avatar = useRoleAvatar();
	const slots = useMemo<RailSlot[]>(
		() =>
			cycle.map((slot) => {
				const ok = slot.status === "ok";
				return {
					id: slot.id,
					label: roleLabel(slot),
					hue: slotHue(slot, { cycle, accent }),
					avatar: avatar(slot.id),
					ok,
					title: ok ? slotSelector(slot) : slotProblem(slot),
				};
			}),
		[cycle, accent, avatar],
	);
	const targetHue = slots.find((s) => s.id === thread.pending)?.hue;

	// 托盘描边闪一下目标角色色（CSS 动画结束即回到默认描边，不留痕）
	// biome-ignore lint/correctness/useExhaustiveDependencies: 每次切换请求都重播
	useEffect(() => {
		const tray =
			anchorRef.current?.parentElement?.closest<HTMLElement>(".glass");
		if (!tray || !targetHue) return;
		tray.style.setProperty("--role-h", targetHue);
		tray.removeAttribute("data-role-flash");
		void tray.offsetWidth;
		tray.setAttribute("data-role-flash", "");
	}, [thread.flash, targetHue]);

	useEffect(() => {
		const tray =
			anchorRef.current?.parentElement?.closest<HTMLElement>(".glass");
		if (!tray) return;
		const onEnd = (e: AnimationEvent) => {
			if (e.target === tray && e.animationName === "role-flash")
				tray.removeAttribute("data-role-flash");
		};
		tray.addEventListener("animationend", onEnd);
		return () => {
			tray.removeEventListener("animationend", onEnd);
			tray.removeAttribute("data-role-flash");
			tray.style.removeProperty("--role-h");
		};
	}, [anchorRef]);

	return (
		<>
			<p className="sr-only" aria-live="polite">
				{thread.announce}
			</p>
			<RoleRail
				slots={slots}
				activeId={view.trackId}
				flash={thread.flash}
				anchorRef={anchorRef}
				loading={view.isPending}
				message={thread.message}
				onPick={(id) => {
					const slot = cycle.find((s) => s.id === id);
					if (slot) requestRole(threadId, slot);
				}}
			/>
		</>
	);
});
