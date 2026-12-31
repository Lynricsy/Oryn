/**
 * 输入坞的会话读数：模型与思考级别（ModelChip，在工具行）；页脚行左侧是上下文状态（ContextReadout：提示缓存 PromptCacheReadout、
 * 上下文圆环 ContextRing、发送前压缩 PendingCompactionReadout），右侧是额度（QuotaReadout）、会话累计成本与速度档位、输出速度（SessionReadout）。
 * 原线程底部状态栏的内容拆到这里。
 */
import { memo, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import { useShallow } from "zustand/react/shallow";
import { useThreadUsage } from "../../api/queries";
import { compactionHint } from "../../lib/compaction-boundaries";
import { formatCost, formatCount } from "../../lib/format";
import { modelBrand, shortModelName } from "../../lib/model-brand";
import {
	currentSpeed,
	SPEED_ICON,
	speedCommands,
	speedTiers,
} from "../../lib/speed-tier";
import { getThreadStore, useThread } from "../../state/stores";
import { threadCost } from "../../state/transcript";
import { uiStore, useUi } from "../../state/ui";
import { runTrayCommand } from "../thread/ModeBar";
import { Ring, Stat, thresholdTone } from "../ui/data";
import { Icon } from "../ui/icons";
import { ModelLogo } from "../ui/ModelLogo";
import { Menu, type MenuItem } from "../ui/primitives";
import { ThinkingMenu } from "../ui/ThinkingDial";
import {
	PendingCompactionReadout,
	usePendingCompactionSync,
} from "./PendingCompaction";
import { PromptCacheReadout, usePromptCache } from "./PromptCacheReadout";
import { QuotaReadout } from "./QuotaReadout";
import { useThinkingBurst } from "./ThinkingAura";
import { ThreadModelPicker } from "./ThreadModelPicker";

/**
 * 当前模型的全名与短名（认得出品牌时去掉系列名，logo 已说明）；输入坞的模型胶囊与收起后的信息条共用。
 * 会话 state 还没到（agent 在唤醒、刚建）时先用控制面记下的线程模型（`Thread.model`，只有 provider / id），
 * 不显示「模型未知」；state 到了再换成带显示名的会话模型。
 */
export function useModelName(threadId: string) {
	const { t } = useTranslation();
	const live = useThread(threadId, (s) => s.state?.model);
	const stored = useThread(threadId, (s) => s.thread?.model);
	const model:
		| { id: string; provider?: string; name?: string; reasoning?: boolean }
		| undefined = live ?? stored;
	const name = model ? model.name || model.id : t("status.noModel");
	const short = model
		? shortModelName(name, modelBrand(model.id, model.provider))
		: name;
	return { model, name, short };
}

const threadCostCache = new WeakMap<Parameters<typeof threadCost>[0], number>();
function cachedThreadCost(entries: Parameters<typeof threadCost>[0]): number {
	let v = threadCostCache.get(entries);
	if (v === undefined) {
		v = threadCost(entries);
		threadCostCache.set(entries, v);
	}
	return v;
}

/** 会话累计成本与最近的输出速度：成本取统计接口的 `costUsd`（已含子 agent），接口不可用时退回转录累计。 */
export function useSessionCost(threadId: string): {
	cost: number;
	tps: number | null | undefined;
} {
	const tokensPerSecond = useThread(threadId, (s) => s.state?.tokensPerSecond);
	const createdAt = useThread(threadId, (s) => s.thread?.createdAt);
	const usage = useThreadUsage(threadId, createdAt);
	const hasUsage = usage.data !== undefined;
	const fallbackCost = useThread(threadId, (s) =>
		hasUsage ? 0 : cachedThreadCost(s.entries),
	);
	return {
		cost: usage.data ? usage.data.costUsd : fallbackCost,
		tps: tokensPerSecond ?? usage.data?.tokensPerSecond,
	};
}

/**
 * 会话的思考档位：可选的档位（auto 在前）、配置值（菜单里勾选的，auto 或具体档位）、实际生效的档位，以及模型会不会推理
 * （不会时不显示档位）。输入坞的模型胶囊与主线页头的 Bot 菜单共用。
 */
export function useThinkingOptions(threadId: string): {
	options: string[];
	configured: string;
	effective: string | undefined;
	reasons: boolean;
} {
	const thinking = useThread(
		threadId,
		useShallow((s) => ({
			rawLevels: s.state?.thinkingLevels ?? s.state?.availableThinkingLevels,
			thinkingConfigured: s.state?.thinkingConfigured,
			configuredThinkingLevel: s.state?.configuredThinkingLevel,
			thinkingLevel: s.state?.thinkingLevel,
		})),
	);
	const { model } = useModelName(threadId);
	// 兼容 omp 19.2.0 上游字段（thinkingLevels / configuredThinkingLevel）与旧 Core 字段（availableThinkingLevels / thinkingConfigured）
	const rawLevels = thinking.rawLevels;
	const options =
		rawLevels && rawLevels.length > 0
			? rawLevels.includes("auto")
				? ["auto", ...rawLevels.filter((l) => l !== "auto")]
				: ["auto", ...rawLevels]
			: ["auto"];
	const reasons = model?.reasoning !== false && (rawLevels?.length ?? 1) > 0;
	// 菜单里勾选的是配置值（auto 或具体级别）；圆圈画实际生效的级别
	const configured =
		thinking.thinkingConfigured ??
		thinking.configuredThinkingLevel ??
		thinking.thinkingLevel ??
		"";
	const effective =
		configured && configured !== "auto" ? configured : thinking.thinkingLevel;
	return { options, configured, effective, reasons };
}

/** 厂商 logo + 模型短名（读屏念全名）：模型胶囊与子 agent 引导框的只读模型共用。 */
export function ModelFace({
	provider,
	model,
	name,
	short,
}: {
	provider?: string;
	model?: string;
	name: string;
	short: string;
}): ReactNode {
	return (
		<>
			<ModelLogo
				provider={provider}
				model={model}
				size={14}
				className="shrink-0"
			/>
			{short === name ? (
				<span data-model-name="" className="min-w-0 truncate font-medium">
					{name}
				</span>
			) : (
				<>
					<span
						aria-hidden
						data-model-name=""
						className="min-w-0 truncate font-medium"
					>
						{short}
					</span>
					<span className="sr-only">{name}</span>
				</>
			)}
		</>
	);
}

/**
 * 当前模型：厂商 logo + 名字（认得出品牌时去掉系列名，logo 已说明），点击在按钮上方弹出模型选择器（统一的 `ModelPicker`，
 * 顶部可切换角色；`/model` 也开这个）；右侧思考级别圆圈是单独的按钮，点开选级别（选项按模型能力，模型不推理时不显示圆圈）。
 * 悬停提示与读屏用全名。选中 max / persistent 时圆圈处放一次爆发（托盘另有 ThinkingAura 光效），之后火苗 / 彗星常驻微动。
 */
export const ModelChip = memo(function ModelChip({
	threadId,
}: {
	threadId: string;
}): ReactNode {
	const { model, name, short } = useModelName(threadId);
	const { options, configured, effective, reasons } =
		useThinkingOptions(threadId);
	const burst = useThinkingBurst(threadId);
	const picking = useUi((s) => s.dialog?.kind === "model");
	const query = useUi((s) =>
		s.dialog?.kind === "model" ? s.dialog.query : undefined,
	);
	const checker = useUi((s) => s.dialog?.kind === "model" && s.dialog.checker);
	const close = () => uiStore.getState().close();
	return (
		<span
			data-testid="model-chip"
			// 平时整块放不下就换到下一行；只剩它一个还放不下时缩短模型名，再窄（横屏手机三栏）只留标志，不压到右边的按钮
			className="relative inline-flex min-w-0 items-center"
		>
			<button
				type="button"
				title={name}
				aria-expanded={picking}
				className={`inline-flex h-[30px] min-w-0 max-w-36 items-center gap-1.5 overflow-hidden rounded-md @max-[6.5rem]:[&>[data-model-name]]:hidden text-fg text-xs transition-colors duration-150 hover:bg-hover sm:max-w-56 ${picking ? "bg-hover" : ""} ${reasons ? "pr-1 pl-2" : "px-2"}`}
				// 弹层开着时按下按钮：不让弹层的外点关闭先关掉、再被这次点击重新打开
				onMouseDown={(e) => {
					if (picking) e.stopPropagation();
				}}
				onClick={() =>
					picking ? close() : uiStore.getState().open({ kind: "model" })
				}
			>
				<ModelFace
					provider={model?.provider}
					model={model?.id}
					name={name}
					short={short}
				/>
			</button>
			{reasons && (
				<ThinkingMenu
					value={configured}
					shown={effective}
					options={options}
					onSelect={(level) =>
						void runTrayCommand(threadId, {
							type: "set_thinking_level",
							level: level as "auto",
						})
					}
					className="text-muted"
					live
					burst={burst}
				/>
			)}
			{picking && (
				<ThreadModelPicker
					threadId={threadId}
					initialQuery={query}
					checker={checker}
					onClose={close}
				/>
			)}
		</span>
	);
});

/** 上下文占用圆环 + 百分比（页脚读数，与成本、速度同尺寸）；点击打开上下文报告。无数据时不渲染。 */
const ContextRing = memo(function ContextRing({
	threadId,
}: {
	threadId: string;
}): ReactNode {
	const { t } = useTranslation();
	const ctx = useThread(threadId, (s) => s.state?.contextUsage);
	const bounds = useThread(threadId, (s) => s.state?.compactionBoundaries);
	if (!ctx) return null;
	const hint = compactionHint(t, bounds);
	const pct = Math.round(ctx.percent);
	const label = t("status.context", { pct });
	return (
		<button
			type="button"
			aria-label={label}
			aria-description={hint || undefined}
			title={`${formatCount(ctx.tokens)} / ${formatCount(ctx.contextWindow)}${hint ? ` · ${hint}` : ""}`}
			className="-mx-1 inline-flex h-5 shrink-0 items-center gap-1 rounded-sm px-1 tabular-nums transition-colors duration-150 hover:bg-hover hover:text-fg"
			onClick={() =>
				uiStore
					.getState()
					.open({ kind: "report", report: "get_context_report" })
			}
		>
			<Ring value={pct} size={12} tone={thresholdTone(pct)} label={label} />
			{pct}%
		</button>
	);
});

/**
 * 速度档位 + 最近的输出速度：图标表示当前档位（标准 / 快速 / 极速 / 慢速）。
 * 模型有可选档位时是按钮，点开只列当前模型支持的档位（omp 会话状态里的 *Supported）；只有标准一档时是静态读数。
 */
const SpeedControl = memo(function SpeedControl({
	threadId,
	tps,
}: {
	threadId: string;
	tps: number | null | undefined;
}): ReactNode {
	const { t } = useTranslation();
	const speed = useThread(
		threadId,
		useShallow((s) => ({
			tiersKey: s.state ? speedTiers(s.state).join(",") : "standard",
			current: s.state ? currentSpeed(s.state) : ("standard" as const),
			slowModeScope: s.state?.slowModeScope,
		})),
	);
	const rate =
		typeof tps === "number" && tps > 0
			? t("status.tps", { n: tps.toFixed(0) })
			: null;
	const tiers = speed.tiersKey.split(",") as ReturnType<typeof speedTiers>;
	const current = speed.current;
	if (tiers.length === 1) {
		return rate ? (
			<span data-yield="rate" className="contents">
				<Stat icon={SPEED_ICON.standard} label={t("stat.speed")}>
					{rate}
				</Stat>
			</span>
		) : null;
	}
	const name = t("speed.label", { tier: t(`speed.${current}`) });
	const items: MenuItem[] = tiers.map((tier) => ({
		key: tier,
		icon: SPEED_ICON[tier],
		label: t(`speed.${tier}`),
		// Anthropic 订阅的慢速是全局配置，会影响所有会话
		hint:
			tier === "slow" && speed.slowModeScope === "global"
				? t("speed.global")
				: undefined,
		checked: tier === current,
		onSelect: async () => {
			const state = getThreadStore(threadId).getState().state;
			if (!state) return;
			for (const frame of speedCommands(state, tier))
				if (!(await runTrayCommand(threadId, frame))) return;
		},
	}));
	return (
		<Menu
			side="top"
			align="right"
			items={items}
			trigger={(p) => (
				<button
					type="button"
					aria-label={
						rate
							? t("speed.buttonRate", { tier: t(`speed.${current}`), rate })
							: t("speed.button", { tier: t(`speed.${current}`) })
					}
					title={name}
					className="-mx-1 inline-flex h-5 shrink-0 items-center gap-1 rounded-sm px-1 tabular-nums transition-colors duration-150 hover:bg-hover hover:text-fg"
					{...p}
				>
					<Icon name={SPEED_ICON[current]} size={12} />
					<span data-yield="rate">{rate}</span>
				</button>
			)}
		/>
	);
});

/** 页脚左侧读数：提示缓存、上下文占用与发送前压缩，都描述「下一条消息带着的上下文」。 */
export const ContextReadout = memo(function ContextReadout({
	threadId,
	drafting,
}: {
	threadId: string;
	/** 输入框里有没有草稿：开始写时重新确认发送前会不会压缩 */
	drafting: boolean;
}): ReactNode {
	const cache = usePromptCache(threadId);
	usePendingCompactionSync(threadId, cache.status, drafting);
	return (
		<span className="inline-flex shrink-0 items-center gap-3 font-medium text-muted">
			<PromptCacheReadout {...cache} />
			<ContextRing threadId={threadId} />
			<PendingCompactionReadout threadId={threadId} />
		</span>
	);
});

/**
 * 页脚右侧读数：额度、会话累计成本、速度档位与最近的输出速度。
 * 成本取统计接口的 `costUsd`（已含子 agent，与统计页同一口径；接口不可用时退回转录累计），点它进统计页并按本线程筛选。
 */
export const SessionReadout = memo(function SessionReadout({
	threadId,
}: {
	threadId: string;
}): ReactNode {
	const { t } = useTranslation();
	const { cost, tps } = useSessionCost(threadId);
	return (
		<span className="inline-flex shrink-0 items-center gap-3 font-medium text-muted">
			<QuotaReadout threadId={threadId} />
			{/* 成本不配图标：formatCost 自带 $，本身就是读数的记号，再加货币图标会读成「$ $0.24」 */}
			<Link
				data-yield="cost"
				to={`/stats/usage?thread=${encodeURIComponent(threadId)}&range=all`}
				title={t("thread.costUsage")}
				className="tabular-nums underline-offset-2 hover:underline"
			>
				<span className="sr-only">{t("stat.cost")}</span>
				{formatCost(cost)}
			</Link>
			<SpeedControl threadId={threadId} tps={tps} />
		</span>
	);
});
