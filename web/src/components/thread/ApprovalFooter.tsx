/**
 * 审批卡的底栏与轻重标签：工具审批、守门人卡、助手确认卡共用（`docs/design/web-guidelines.md`「审批卡」）。
 *
 * 防误触：
 * - 卡片刚出现、换成下一张、或刚进入第二步后的 {@link ARM_MS} 内不接点击，按住回车或空格的连发也不接；
 * - 高风险点两次：第二步在卡里。「返回」占住原来「拒绝」的位置，「确认」挨着它，第一次点的右边空着：
 *   连点两下、顺手去点「拒绝」都不会批准。焦点落在「返回」；
 * - 范围更大的选项（以后都不问）一律再确认一次；
 * - 没有快捷键：数字键与输入框里的回车不会批准任何东西。
 *
 * 对话以外（{@link OutsideContext}：收件箱、Bot 侧栏）一点就批：高风险不要第二下，长内容不要求先看全文，只标明（主人定的）。
 */
import {
	createContext,
	type KeyboardEvent,
	type ReactNode,
	use,
	useEffect,
	useLayoutEffect,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import type { ApprovalLevel } from "../../lib/tool-approval";
import { Badge } from "../ui/data";
import { InfoTip } from "../ui/InfoTip";
import { Button, TextInput } from "../ui/primitives";

export const ARM_MS = 450;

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
	/** 按钮上的动作，第二步里也是它 */
	label: string;
	/** 第二步写明的范围 */
	scope: ReactNode;
	onConfirm: () => void;
}

type Step = "ask" | "sure" | "note" | "more" | ApprovalMore;

export function ApprovalFooter({
	armKey,
	level,
	approve,
	sure,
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
	/** 第二步的动作：「确认运行」 */
	sure: string;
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
	const armed = useRef(0);
	const back = useRef<HTMLButtonElement>(null);
	const field = useRef<HTMLInputElement>(null);
	const denyButton = useRef<HTMLButtonElement>(null);
	// biome-ignore lint/correctness/useExhaustiveDependencies: 换了一件就回到第一步
	useLayoutEffect(() => {
		setStep(said ? "note" : "ask");
		setText(said ?? "");
	}, [armKey]);
	// biome-ignore lint/correctness/useExhaustiveDependencies: 换了一件或换了一步，按钮的位置和意思都变了，重新计时
	useLayoutEffect(() => {
		armed.current = performance.now() + ARM_MS;
	}, [armKey, step]);
	const was = useRef(step);
	useEffect(() => {
		if (was.current === step) return;
		const from = was.current;
		was.current = step;
		if (step === "note") field.current?.focus();
		else if (step !== "ask") back.current?.focus({ preventScroll: true });
		else if (from !== "ask") denyButton.current?.focus({ preventScroll: true });
	}, [step]);
	const press = (act: () => void) => () => {
		if (performance.now() >= armed.current) act();
	};
	const goBack = () => setStep("ask");
	const keys = (e: KeyboardEvent) => {
		if (e.repeat && (e.key === "Enter" || e.key === " ")) e.preventDefault();
		if (e.key === "Escape" && step !== "ask") {
			e.stopPropagation();
			goBack();
		}
	};
	const denyNow = press(() => onDeny(text.trim() || undefined));
	const second = typeof step === "object" ? step : null;
	const [only] = more;
	const big = "pointer-coarse:h-11";
	return (
		// biome-ignore lint/a11y/noStaticElementInteractions: 只拦按键连发与 Esc，操作都在里面的按钮上
		<div
			data-approval-step={typeof step === "string" ? step : "scope"}
			className={`flex shrink-0 flex-col gap-2 ${className}`}
			onKeyDown={keys}
		>
			{second && (
				<div className="min-w-0 text-fg text-xs leading-relaxed">
					{second.scope}
				</div>
			)}
			{step === "more" && (
				<div className="flex flex-col items-start gap-1">
					{more.map((m) => (
						<Button
							key={m.key}
							variant="ghost"
							className={`max-w-full ${big}`}
							onClick={press(() => setStep(m))}
						>
							<span className="min-w-0 truncate">{m.label}</span>
						</Button>
					))}
				</div>
			)}
			<div className="flex flex-wrap items-center gap-2">
				{step === "more" ? (
					<Button ref={back} className={big} onClick={goBack}>
						{t("common.back")}
					</Button>
				) : step === "note" ? (
					<>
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
						<Button className={big} onClick={goBack}>
							{t("common.back")}
						</Button>
						<Button
							variant="primary"
							className={big}
							disabled={!text.trim()}
							onClick={denyNow}
						>
							{t("ui.approval.denyWithNote")}
						</Button>
					</>
				) : step === "sure" || second ? (
					<>
						<Button ref={back} className={big} onClick={goBack}>
							{t("common.back")}
						</Button>
						<Button
							variant={level === "high" ? "danger" : "primary"}
							data-approval="sure"
							className={big}
							disabled={disabled}
							onClick={press(second ? second.onConfirm : onApprove)}
						>
							{second ? second.label : sure}
						</Button>
					</>
				) : (
					<>
						<Button
							ref={denyButton}
							data-approval="deny"
							className={big}
							onClick={press(() => onDeny())}
						>
							{deny ?? t("ui.approval.deny")}
						</Button>
						{note && (
							<Button
								variant="ghost"
								className={big}
								onClick={() => setStep("note")}
							>
								{t("ui.approval.note")}
							</Button>
						)}
						{/* 放不下时这一组整个换到下一行，批准仍在右边 */}
						<div className="ml-auto flex items-center gap-2">
							{!blocked && (!onReadAll || outside) && only && (
								<Button
									variant="ghost"
									className={big}
									disabled={disabled}
									onClick={press(() =>
										setStep(more.length > 1 ? "more" : only),
									)}
								>
									{more.length > 1 ? t("ui.approval.more") : only.label}
								</Button>
							)}
							{!blocked && onReadAll && (
								<Button
									key="read"
									variant={outside ? "ghost" : "secondary"}
									className={big}
									onClick={() => {
										// 批准接着出现在同一处：焦点先移开，再按一次回车不会变成批准
										denyButton.current?.focus({ preventScroll: true });
										onReadAll();
									}}
								>
									{t("ui.approval.readAll")}
								</Button>
							)}
							{!blocked && (!onReadAll || outside) && (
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
									className={big}
									disabled={disabled}
									onClick={press(twice ? () => setStep("sure") : onApprove)}
								>
									{twice
										? t("ui.approval.ellipsis", { action: approve })
										: approve}
								</Button>
							)}
						</div>
					</>
				)}
			</div>
		</div>
	);
}
