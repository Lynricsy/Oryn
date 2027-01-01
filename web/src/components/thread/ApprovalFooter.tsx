/**
 * 审批卡的底栏与轻重标签：工具审批、守门人卡、助手确认卡共用（`docs/design/web-guidelines.md`「审批卡」）。
 *
 * 防误触：
 * - 卡片刚出现、换成下一张后的 {@link SETTLE_MS} 内不接点击，按住回车或空格的连发也不接；
 * - 高风险点两次，和收件箱的卡同一份（`ui/twice`）：按钮留在原地变成「再点一次，……」，隔够时间的第二下才算，
 *   不点就复原。「拒绝」一直在左边，什么时候点都是拒绝。Esc 取消第一下；
 * - 范围更大的选项（以后都不问）一律写明范围再点一次；有几种时展开成列表，每行自己写范围；
 * - 没有快捷键：数字键与输入框里的回车不会批准任何东西。
 *
 * 范围说明和列表从按钮的哪一边长出来，看卡片哪一头是固定的：对话里的卡贴着底，往上长；对话以外的往下长。
 * 两种都不推按钮。
 *
 * 对话以外（{@link OutsideContext}：收件箱、Bot 侧栏）一点就批：高风险不要第二下，长内容不要求先看全文，只标明（主人定的）。
 */
import {
	createContext,
	type KeyboardEvent,
	type ReactNode,
	use,
	useEffect,
	useId,
	useLayoutEffect,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import type { ApprovalLevel } from "../../lib/tool-approval";
import { Badge } from "../ui/data";
import { InfoTip } from "../ui/InfoTip";
import { Icon } from "../ui/icons";
import { Button, TextInput } from "../ui/primitives";
import { SETTLE_MS, TwiceButton, TwiceRow, useTwice } from "../ui/twice";

/** 审批卡画在对话以外时，那条对话的地址；在对话里为 null。 */
export const OutsideContext = createContext<string | null>(null);

/** 高风险与「无法判断」的标签；其余两级不标。 */
export function LevelBadge({
	level,
	command = false,
}: {
	level: ApprovalLevel;
	/** 要批的是一条命令：说明写「这条命令」 */
	command?: boolean;
}): ReactNode {
	const { t } = useTranslation();
	if (level === "high")
		return (
			<Badge tone="err" icon="alert">
				{t("ui.approval.high")}
			</Badge>
		);
	if (level === "unknown")
		return (
			<InfoTip
				label={t("ui.approval.unknown")}
				trigger={<Badge>{t("ui.approval.unknown")}</Badge>}
			>
				{t(`ui.approval.unknownHint.${command ? "command" : "other"}`)}
			</InfoTip>
		);
	return null;
}

export interface ApprovalMore {
	key: string;
	/** 按钮上的动作 */
	label: string;
	/** 管到哪：点第二下之前要看得到 */
	scope: ReactNode;
	onConfirm: () => void;
}

type Step = "ask" | "note";

/** 批准那个按钮在 `useTwice` 里的名字 */
const APPROVE = "approve";

// 字放大到一行放不下时在按钮里换行，不伸出卡片
const BIG =
	"h-auto! min-h-8 max-w-full whitespace-normal! py-1 pointer-coarse:min-h-11";

export function ApprovalFooter({
	armKey,
	level,
	approve,
	onApprove,
	onDeny,
	deny,
	note,
	said,
	onNote,
	more: offered = [],
	blocked,
	onReadAll,
	disabled = false,
	className = "",
}: {
	/** 这一件的 id：换了一件就重新开始，锁也重新计 */
	armKey: string;
	level: ApprovalLevel;
	/** 批准按钮的动作：「运行」「允许」 */
	approve: string;
	onApprove: () => void;
	/** `note` 只在 `note` 开着时才有 */
	onDeny: (note?: string) => void;
	deny?: string;
	/** 可以附说明拒绝 */
	note?: boolean;
	/** 上次没送到的说明：接着改 */
	said?: string;
	/** 说明每改一次报一次，供换件时留着 */
	onNote?: (text: string) => void;
	more?: ApprovalMore[];
	/** 不能批准：只留拒绝 */
	blocked?: boolean;
	/** 内容还没看全：「看全文」占着批准的位置（对话以外两个都在） */
	onReadAll?: () => void;
	disabled?: boolean;
	className?: string;
}): ReactNode {
	const { t } = useTranslation();
	const outside = use(OutsideContext) !== null;
	const twice = level === "high" && !outside;
	// 对话以外的高风险只批这一次：一点就放开后面同类的太重
	const more = level === "high" && outside ? [] : offered;
	const [step, setStep] = useState<Step>(said ? "note" : "ask");
	const [text, setText] = useState(said ?? "");
	const [listed, setListed] = useState(false);
	const { armed, tap, disarm } = useTwice(
		[armKey, approve, level, disabled, blocked].join("\0"),
	);
	const settled = useRef(0);
	const field = useRef<HTMLInputElement>(null);
	const denyButton = useRef<HTMLButtonElement>(null);
	const scopeId = useId();
	// biome-ignore lint/correctness/useExhaustiveDependencies: 换了一件就回到第一步
	useLayoutEffect(() => {
		setStep(said ? "note" : "ask");
		setText(said ?? "");
		setListed(false);
	}, [armKey]);
	// biome-ignore lint/correctness/useExhaustiveDependencies: 换了一件或换了一步，按钮的位置和意思都变了，重新计时
	useLayoutEffect(() => {
		settled.current = performance.now() + SETTLE_MS;
	}, [armKey, step]);
	const was = useRef(step);
	useEffect(() => {
		if (was.current === step) return;
		was.current = step;
		if (step === "note") field.current?.focus();
		else denyButton.current?.focus({ preventScroll: true });
	}, [step]);
	const press = (act: () => void) => () => {
		if (performance.now() >= settled.current) act();
	};
	const goBack = () => setStep("ask");
	const keys = (e: KeyboardEvent) => {
		if (e.repeat && (e.key === "Enter" || e.key === " ")) e.preventDefault();
		if (e.key !== "Escape" || (step === "ask" && !armed && !listed)) return;
		e.stopPropagation();
		if (armed) disarm();
		else if (listed) setListed(false);
		else goBack();
	};
	const denyNow = press(() => onDeny(text.trim() || undefined));
	// 内容没看全时不能批（对话以外照样能批）
	const open = !blocked && (!onReadAll || outside);
	const only = open && more.length === 1 ? more[0] : undefined;
	const scope =
		only && armed === only.key ? (
			<div
				id={scopeId}
				data-approval-scope=""
				className="min-w-0 text-fg text-xs leading-relaxed"
			>
				{only.scope}
			</div>
		) : open && listed && more.length > 1 ? (
			<ul
				id={scopeId}
				data-approval-scope=""
				// 卡片已经到顶时列表自己滚，不把按钮推出去
				className="m-0 flex min-h-11 list-none flex-col gap-1.5 overflow-y-auto overscroll-contain p-0 *:shrink-0"
			>
				{more.map((m) => (
					<TwiceRow
						key={m.key}
						armed={armed === m.key}
						label={m.label}
						scope={m.scope}
						disabled={disabled}
						onTap={press(() => tap(m.key, m.onConfirm))}
					/>
				))}
			</ul>
		) : null;
	return (
		// biome-ignore lint/a11y/noStaticElementInteractions: 只拦按键连发与 Esc，操作都在里面的按钮上
		<div
			data-approval-step={step}
			className={`relative flex flex-col gap-2 ${listed ? "min-h-0 shrink" : "shrink-0"} ${className}`}
			onKeyDown={keys}
		>
			{step === "note" ? (
				<div className="flex flex-wrap items-center gap-2">
					<TextInput
						ref={field}
						value={text}
						onChange={(e) => {
							setText(e.target.value);
							onNote?.(e.target.value);
						}}
						onKeyDown={(e) => {
							if (
								e.key === "Enter" &&
								!e.nativeEvent.isComposing &&
								!e.repeat &&
								text.trim()
							) {
								e.preventDefault();
								denyNow();
							}
						}}
						aria-label={t("ui.approval.note")}
						placeholder={t("ui.approval.notePlaceholder")}
						className="min-w-0 flex-1"
					/>
					<Button className={BIG} onClick={goBack}>
						{t("common.back")}
					</Button>
					<Button
						variant="primary"
						className={BIG}
						disabled={!text.trim()}
						onClick={denyNow}
					>
						{t("ui.approval.denyWithNote")}
					</Button>
				</div>
			) : (
				<>
					{!outside && scope}
					<div className="flex shrink-0 flex-wrap items-center gap-2">
						<Button
							ref={denyButton}
							data-approval="deny"
							className={BIG}
							onClick={press(() => onDeny())}
						>
							{deny ?? t("ui.approval.deny")}
						</Button>
						{note && (
							<Button
								variant="ghost"
								className={BIG}
								onClick={() => {
									disarm();
									setStep("note");
								}}
							>
								{t("ui.approval.note")}
							</Button>
						)}
						{/* 放不下时这一组整个换到下一行，批准仍在右边 */}
						<div className="ml-auto flex max-w-full flex-wrap items-center justify-end gap-2">
							{only && (
								<TwiceButton
									quiet
									tone="amber"
									armed={armed === only.key}
									label={only.label}
									action={only.label}
									describedBy={armed === only.key ? scopeId : undefined}
									disabled={disabled}
									className={BIG}
									onTap={press(() => tap(only.key, only.onConfirm))}
								/>
							)}
							{open && more.length > 1 && (
								<Button
									variant="ghost"
									aria-expanded={listed}
									aria-controls={listed ? scopeId : undefined}
									disabled={disabled}
									className={BIG}
									onClick={press(() => {
										disarm();
										setListed(!listed);
									})}
								>
									{t("ui.approval.more")}
									<Icon
										name="chevronDown"
										size={11}
										aria-hidden
										className={`transition-transform duration-200 ${listed === outside ? "rotate-180" : ""}`}
									/>
								</Button>
							)}
							{!blocked && onReadAll && (
								<Button
									key="read"
									variant={outside ? "ghost" : "secondary"}
									className={BIG}
									onClick={() => {
										// 批准接着出现在同一处：焦点先移开，再按一次回车不会变成批准
										denyButton.current?.focus({ preventScroll: true });
										onReadAll();
									}}
								>
									{t("ui.approval.readAll")}
								</Button>
							)}
							{open &&
								(twice ? (
									<TwiceButton
										key="approve"
										tone="red"
										data-approval="approve"
										armed={armed === APPROVE}
										label={approve}
										action={approve}
										disabled={disabled}
										className={BIG}
										onTap={press(() => tap(APPROVE, onApprove))}
									/>
								) : (
									<Button
										key="approve"
										variant={
											level === "high"
												? "danger"
												: level === "unknown"
													? "secondary"
													: "accent"
										}
										data-approval="approve"
										className={BIG}
										disabled={disabled}
										onClick={press(onApprove)}
									>
										{approve}
									</Button>
								))}
						</div>
					</div>
					{outside && scope}
				</>
			)}
		</div>
	);
}
