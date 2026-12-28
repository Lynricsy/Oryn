/**
 * 首页新建对话框的选择（项目、执行位置、Profile、关联仓库、对象）：存在组件外并写进本机存储，离开首页、刷新后都不变，
 * 与写了一半的草稿在一起。发送成功后（{@link keepHomePlace}）只留下项目与执行位置，作为下一条的默认；
 * 对象回到设置里的「新对话默认对象」。从待办、Space 带来的关联是一次性的，不在这里。
 */
import { useStore } from "zustand";
import { createStore } from "zustand/vanilla";
import type { Schemas } from "../api/client";
import type { BoxPick } from "../components/boxes/box-model";
import type { Target } from "../components/composer/RoleCapsule";
import type { RunnerPick } from "../components/runner/RunnerPicker";
import type { ReviewChoice } from "../lib/review-pick";

export const HOME_CHOICE_KEY = "oryn.home.choice";

export interface HomeChoice {
	projectId?: string;
	/** 新 orb；不带 provider / 类型 = 跟随默认 */
	executor: Schemas["ThreadExecutorNewOrb"];
	/** 选了 runner 的目录时优先于 `executor`，与 `box` 互斥 */
	runner: RunnerPick | null;
	/** 选了 box（机器或某个 app）时优先于 `executor`；只存 id，名字从 box 列表里查 */
	box: BoxPick | null;
	/** 浏览器 Profile：`null` = 跟随项目默认（不带字段），`""` = 不使用，`bpf_…` = 指定 */
	profile: string | null;
	/** 关联仓库的勾选，记在所选项目名下；换项目即回到「没动过」 */
	linked: { projectId: string; ids: string[] } | null;
	/** 选的对象；没选时跟随设置里的默认对象 */
	target: Target | null;
	/** 做完换人查 */
	review: ReviewChoice;
}

const DEFAULTS: HomeChoice = {
	projectId: undefined,
	executor: { kind: "new_orb" },
	runner: null,
	box: null,
	profile: null,
	linked: null,
	target: null,
	review: { on: false },
};

function load(): HomeChoice {
	try {
		const raw = globalThis.localStorage?.getItem(HOME_CHOICE_KEY);
		return raw
			? { ...DEFAULTS, ...(JSON.parse(raw) as Partial<HomeChoice>) }
			: DEFAULTS;
	} catch {
		return DEFAULTS;
	}
}

const store = createStore<HomeChoice>(load);

export function useHomeChoice(): HomeChoice {
	return useStore(store);
}

export function getHomeChoice(): HomeChoice {
	return store.getState();
}

export function patchHomeChoice(patch: Partial<HomeChoice>): void {
	store.setState(patch);
	try {
		globalThis.localStorage?.setItem(
			HOME_CHOICE_KEY,
			JSON.stringify(store.getState()),
		);
	} catch {
		// 隐私模式下 localStorage 不可用：只在这次打开期间记住
	}
}

/** 发送成功后：项目与执行位置留给下一条；worktree 名是这一条的，不沿用。 */
export function keepHomePlace(): void {
	const { projectId, executor, runner, box } = store.getState();
	patchHomeChoice({
		...DEFAULTS,
		projectId,
		executor,
		runner: runner && { ...runner, name: "" },
		box,
	});
}

/** 仅测试用：重新从本机存储读（模拟刷新页面）。 */
export function reloadHomeChoice(): void {
	store.setState(load(), true);
}

/** 仅测试用：忘掉所有选择。 */
export function resetHomeChoice(): void {
	globalThis.localStorage?.removeItem(HOME_CHOICE_KEY);
	reloadHomeChoice();
}
