/**
 * 「做完换人查」在选择器里的那几样：底栏的开关和「谁做 — 谁查」两个标签、重点查什么、选谁来查。选谁来查和选谁来做是同一个
 * 选择器，和做的撞了的行用它自带的禁用样子。
 */
import {
	type ReactElement,
	type ReactNode,
	useEffect,
	useMemo,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { useModelCatalog } from "../../api/model-catalog-queries";
import { modelSelector, parseModelInput } from "../../lib/model-picker";
import { clampThinking, type ModelRef } from "../../lib/model-roles";
import type { Who } from "../../lib/review";
import {
	type Clash,
	clashOf,
	type Doer,
	type ReviewChoice,
	type ReviewPick,
	resolveChecker,
} from "../../lib/review-pick";
import { useBreakpoint } from "../../lib/viewport";
import { modelCapsOf } from "../../state/model-caps";
import type { RoleOption } from "../composer/RoleCapsule";
import {
	catalogPickerModels,
	entryKey,
	ModelPicker,
	modelKey,
	type PickerEntry,
	type PickTarget,
	targetKey,
} from "../model-picker/ModelPicker";
import { InfoTip } from "../ui/InfoTip";
import { Toggle } from "../ui/primitives";
import { useFaceOf, WhoFace } from "./who";

/** 不指定时检查用的思考档，同控制面 */
const DEFAULT_LEVEL = "medium";

export interface ReviewPicking {
	choice: ReviewChoice;
	doer: Doer;
	roles: readonly RoleOption[];
	onChange: (next: ReviewChoice) => void;
	/** 开关正在保存 */
	busy?: boolean;
}

/** 现在由谁来查（没选过或撞上了就自动挑）。 */
export function useChecker(
	pick: ReviewPick,
	doer: Doer,
	roles: readonly RoleOption[],
	skip?: ModelRef,
): Pick<ReviewPick, "role" | "model"> | undefined {
	const catalog = useModelCatalog().data;
	return useMemo(
		() => resolveChecker(pick, doer, roles, catalogPickerModels(catalog), skip),
		[pick, doer, roles, catalog, skip],
	);
}

export const whoOf = (
	c: Pick<ReviewPick, "role" | "model"> | undefined,
): Who => ({
	role: c?.role,
	model: c?.model && modelSelector(c.model),
});

/** 选谁来查的列表。 */
export function CheckerPicker({
	pick,
	checker,
	doer,
	roles,
	skip,
	onPick,
	foot,
	aside,
}: {
	pick: ReviewPick;
	checker?: Pick<ReviewPick, "role" | "model">;
	doer: Doer;
	roles: readonly RoleOption[];
	/** 刚没查成的那个 */
	skip?: Pick<ReviewPick, "role" | "model">;
	onPick: (next: ReviewPick) => void;
	foot?: ReactNode;
	aside?: ReactNode;
}): ReactNode {
	const { t } = useTranslation();
	const faceOf = useFaceOf();
	const catalog = useModelCatalog().data;
	const doerName = faceOf(doer.who).name;
	const reason = (c: Clash | undefined): string | undefined =>
		c && t(`crosscheck.pick.${c.kind}`, { name: doerName });
	const levelOf = (m: ModelRef | undefined) => {
		const caps = m && modelCapsOf(catalog, modelSelector(m));
		return clampThinking(DEFAULT_LEVEL, caps?.thinking, caps?.defaultLevel);
	};
	const failed = (c: { role?: string; model?: ModelRef }) =>
		skip &&
		(c.role
			? c.role === skip.role
			: skip.model !== undefined &&
				c.model !== undefined &&
				modelSelector(c.model) === modelSelector(skip.model))
			? t("crosscheck.pick.failed")
			: undefined;
	const selected =
		checker?.role !== undefined
			? entryKey(checker.role)
			: checker?.model && modelKey(checker.model);
	const entries = roles
		// 「默认」只是另一个角色的别名时不另列，同选谁来做
		.filter((r) => !(r.role === "default" && r.alias))
		.map((r): PickerEntry => {
			const problem =
				failed({ role: r.role }) ??
				reason(clashOf(doer, roles, { role: r.role })) ??
				(r.model ? undefined : t("roles.unconfigured"));
			return {
				key: r.role,
				name: r.name,
				face: <WhoFace face={faceOf({ role: r.role })} size={18} />,
				...(problem ? { problem } : { model: r.model }),
				level: problem
					? undefined
					: selected === entryKey(r.role)
						? (pick.thinking ?? levelOf(r.model))
						: levelOf(r.model),
				badge: r.alias?.name,
				data: { role: r.role },
			};
		});
	const refOf = (p: PickTarget): Pick<ReviewPick, "role" | "model"> => {
		if (p.kind === "entry") return { role: p.entry.key };
		const model = p.kind === "model" ? p.model : parseModelInput(p.value);
		return {
			model: model && {
				provider: model.provider,
				id: model.id,
				name: model.name,
			},
		};
	};
	const modelOf = (p: PickTarget) =>
		p.kind === "entry"
			? roles.find((r) => r.role === p.entry.key)?.model
			: refOf(p).model;
	const choose = (p: PickTarget, thinking?: string) => {
		const next = refOf(p);
		if (!next.role && !next.model) return;
		if (clashOf(doer, roles, next)) return;
		onPick({ ...next, thinking, focus: pick.focus });
	};
	return (
		<ModelPicker
			entries={entries}
			entriesLabel={t("model.roles")}
			selected={selected}
			blocked={(m) =>
				failed({ model: m }) ?? reason(clashOf(doer, roles, { model: m }))
			}
			free="model"
			onPick={(p) => choose(p)}
			pickLabel={() => t("crosscheck.pick.pick")}
			thinking={{
				value: (p) =>
					(targetKey(p) === selected ? pick.thinking : undefined) ??
					levelOf(modelOf(p)),
				preset: (p) => levelOf(modelOf(p)),
				onChange: (p, level) =>
					choose(p, level === levelOf(modelOf(p)) ? undefined : level),
			}}
			foot={foot}
			aside={aside}
		/>
	);
}

/** 重点查什么：离开输入框、按回车或关掉弹层时才算写完。 */
function Focus({
	value,
	onCommit,
}: {
	value: string;
	onCommit: (v: string) => void;
}): ReactNode {
	const { t } = useTranslation();
	const phone = useBreakpoint() === "compact";
	const [draft, setDraft] = useState(value);
	const latest = useRef({ draft, value, onCommit });
	latest.current = { draft, value, onCommit };
	const commit = () => {
		const now = latest.current;
		if (now.draft.trim() !== now.value) now.onCommit(now.draft.trim());
	};
	// biome-ignore lint/correctness/useExhaustiveDependencies: 只在卸载时收尾，取 ref 里最新的
	useEffect(() => commit, []);
	return (
		<input
			value={draft}
			maxLength={500}
			onChange={(e) => setDraft(e.target.value)}
			onBlur={commit}
			onKeyDown={(e) => {
				if (e.key === "Enter" && !e.nativeEvent.isComposing) commit();
			}}
			aria-label={t("crosscheck.pick.focus")}
			placeholder={t("crosscheck.pick.focus")}
			className={`w-full min-w-0 rounded-md bg-panel/75 px-2.5 text-sm shadow-[var(--sh-field)] outline-none placeholder:text-faint focus:bg-[var(--field-focus)] focus:shadow-[var(--sh-field-focus)] ${phone ? "h-9" : "h-8"}`}
		/>
	);
}

function Tab({
	who,
	name,
	label,
	on,
	onClick,
}: {
	who: Who;
	/** 选择器里这个角色的名字；缺省按「谁」取 */
	name?: string;
	label: string;
	on: boolean;
	onClick: () => void;
}): ReactNode {
	const phone = useBreakpoint() === "compact";
	const face = useFaceOf()(who);
	return (
		<button
			type="button"
			role="tab"
			aria-selected={on}
			title={face.tip}
			onClick={onClick}
			className={`inline-flex min-w-0 shrink items-center gap-1.5 rounded-full pr-2.5 pl-0.5 text-xs transition-colors duration-150 ${phone ? "h-9" : "h-7"} ${on ? "bg-panel text-fg shadow-[0_0_0_1px_var(--line-strong)]" : "text-muted hover:bg-hover hover:text-fg"}`}
		>
			<WhoFace face={face} size={phone ? 26 : 22} />
			<span className={`max-w-28 truncate ${on ? "font-medium" : ""}`}>
				{name ?? face.name}
			</span>
			<span className="shrink-0 text-faint">{label}</span>
		</button>
	);
}

export type PickSide = "doer" | "checker";

/**
 * 给「选谁来做」的选择器接上换人查：`foot` 放进它的底栏；切到「查」时整个换成 `picker`。没给 `review`（这条对话查不了）时什么都不加。
 */
export function useReviewPicker(
	review: ReviewPicking | undefined,
	side: PickSide,
	setSide: (side: PickSide) => void,
): { foot?: ReactNode; picker?: ReactElement } {
	const { t } = useTranslation();
	const phone = useBreakpoint() === "compact";
	const checker = useChecker(
		review?.choice ?? NO_PICK,
		review?.doer ?? NO_DOER,
		review?.roles ?? NO_ROLES,
	);
	if (!review) return {};
	const { choice, doer, roles, onChange, busy } = review;
	const checking = choice.on && side === "checker";
	const toggle = (
		<Toggle
			checked={choice.on}
			busy={busy}
			onChange={(on) => {
				onChange({ ...choice, on });
				setSide(on ? "checker" : "doer");
			}}
			label={
				<span
					className={`whitespace-nowrap ${choice.on ? "text-fg" : "text-muted"} ${phone ? "text-sm" : "text-xs"}`}
				>
					{t("crosscheck.pick.switch")}
				</span>
			}
		/>
	);
	const tabs = choice.on && (
		<span
			role="tablist"
			aria-label={t("crosscheck.pick.sides")}
			className="flex max-w-full shrink-0 items-center transition-opacity duration-200 starting:opacity-0"
		>
			<Tab
				who={doer.who}
				name={roles.find((r) => r.role === doer.who.role)?.name}
				label={t("crosscheck.work")}
				on={!checking}
				onClick={() => setSide("doer")}
			/>
			<span aria-hidden className="seg seg-done mx-1 w-3 shrink-0" />
			<Tab
				who={whoOf(checker)}
				label={t("crosscheck.check")}
				on={checking}
				onClick={() => setSide("checker")}
			/>
		</span>
	);
	const focus = checking && (
		<Focus
			value={choice.focus ?? ""}
			onCommit={(v) => onChange({ ...choice, focus: v })}
		/>
	);
	// 密钥全给检查的 agent，且不断网：打开时就要看得见
	const keys = choice.on && (
		<span className="flex min-w-0 items-center gap-0.5 px-1 text-muted text-xs transition-opacity duration-200 starting:opacity-0">
			<span className="min-w-0 truncate" title={t("crosscheck.pick.keys")}>
				{t("crosscheck.pick.keys")}
			</span>
			<InfoTip label={t("crosscheck.pick.keysLabel")}>
				{t("crosscheck.reach")}
			</InfoTip>
		</span>
	);
	const foot = phone ? (
		<div className="shrink-0 border-border border-t px-2 py-2">
			<div className="flex min-h-9 flex-wrap items-center justify-between gap-2">
				{toggle}
				{tabs}
			</div>
			{keys && <div className="mt-1.5">{keys}</div>}
			{focus && (
				<div className="transition-opacity duration-200 starting:opacity-0 mt-2">
					{focus}
				</div>
			)}
		</div>
	) : (
		<span className="flex min-w-0 items-center gap-4 pl-1.5">
			{toggle}
			{tabs}
		</span>
	);
	return {
		foot,
		picker: checking ? (
			<CheckerPicker
				pick={choice}
				checker={checker}
				doer={doer}
				roles={roles}
				onPick={(next) => onChange({ ...choice, ...next, on: true })}
				foot={foot}
				aside={
					phone ? undefined : (
						<div data-tall="" className="flex flex-col gap-1">
							{focus}
							{keys}
						</div>
					)
				}
			/>
		) : undefined,
	};
}

const NO_PICK: ReviewPick = {};
const NO_DOER: Doer = { who: {} };
const NO_ROLES: readonly RoleOption[] = [];

/** 模型旁边那一枚：谁来查。 */
export function CheckerPill({
	review,
	small = false,
	onOpen,
}: {
	review: ReviewPicking;
	small?: boolean;
	onOpen: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const checker = useChecker(review.choice, review.doer, review.roles);
	const face = useFaceOf()(whoOf(checker));
	return (
		<span className="transition-opacity duration-200 starting:opacity-0 inline-flex min-w-0 shrink-0 items-center">
			<span
				aria-hidden
				className={`seg seg-done ${small ? "mx-0.5 w-1.5" : "mx-1 w-2.5"}`}
			/>
			<button
				type="button"
				data-testid="checker-pill"
				title={face.tip}
				aria-label={t("crosscheck.pick.pill", { name: face.name })}
				onClick={onOpen}
				className={
					small
						? "inline-flex h-[30px] items-center gap-1.5 rounded-md pr-2 pl-1 text-muted text-xs transition-colors hover:bg-hover hover:text-fg"
						: "inline-flex h-8 items-center gap-1.5 rounded-full border border-border bg-panel/70 pr-3 pl-1.5 text-muted text-xs shadow-xs transition-colors hover:bg-hover hover:text-fg"
				}
			>
				<WhoFace face={face} size={small ? 18 : 20} />
				{!small && (
					<span className="max-w-28 truncate text-fg">{face.name}</span>
				)}
				{t("crosscheck.check")}
			</button>
		</span>
	);
}
