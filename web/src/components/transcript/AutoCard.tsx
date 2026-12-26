/**
 * 不是主人说的消息（控制面代发、别的 agent 写的、环境与崩溃提示）共用的卡片：铺满正文列，页眉是来源图标 + 来源标签，
 * 需要留意的给图标方块与描边上色。有正文时页眉可点开合，收起后只剩一行：来源 + 一句话摘要。
 */
import { type ReactNode, useContext, useId, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import type { OrynTone } from "../../lib/oryn-message";
import { useRevealOpen } from "../../lib/reveal-open";
import { Icon, type IconName } from "../ui/icons";
import { TranscriptContext } from "./context";

/** 语气 → 图标方块、外框与页眉分隔线的颜色；好消息只给图标方块上色，不让描边喧宾夺主。 */
const TONE: Record<OrynTone, { chip: string; card: string; rule: string }> = {
	neutral: {
		chip: "border-border bg-panel text-muted",
		card: "border-border",
		rule: "border-border",
	},
	ok: {
		chip: "border-ok/25 bg-ok/12 text-ok",
		card: "border-border",
		rule: "border-border",
	},
	warn: {
		chip: "border-warn/30 bg-warn/15 text-warn-ink",
		card: "border-warn/40",
		rule: "border-warn/25",
	},
	err: {
		chip: "border-err/25 bg-err/10 text-err",
		card: "border-err/35",
		rule: "border-err/20",
	},
};

/** 手动开合过的卡片：转录是虚拟列表，滚出视口就卸载，回来时要是原来的样子。 */
const toggled = new Map<string, boolean>();

const HEADER =
	"flex min-h-10 min-w-0 items-center gap-2.5 pointer-coarse:min-h-11";

export function AutoCard({
	id,
	icon,
	avatar,
	label,
	source,
	href,
	summary = "",
	tone = "neutral",
	defaultOpen,
	dim = false,
	trailing,
	testId = "oryn-message",
	kind,
	children,
}: {
	/** 记住手动开合用的键；缺省时只在挂载期间记住 */
	id?: string;
	icon: IconName;
	/** 代替来源图标的头像 */
	avatar?: ReactNode;
	/** 来源；也是整张卡的无障碍名 */
	label: string;
	/** 来源的画法；缺省按文字显示 `label` */
	source?: ReactNode;
	/** 发起方的站内地址：头像与来源标签合成一个链接，开合钮在它右边 */
	href?: string;
	/** 收起时跟在来源后面的一句话 */
	summary?: string;
	tone?: OrynTone;
	defaultOpen: boolean;
	dim?: boolean;
	/** 页眉右端、开合钮之外的内容 */
	trailing?: ReactNode;
	testId?: string;
	/** 消息种类，写进 `data-kind` */
	kind?: string;
	/** 正文；没有时只有一行页眉，不能开合 */
	children?: ReactNode;
}): ReactNode {
	const { t } = useTranslation();
	// 分叉出的线程带着相同的条目：开合按线程分开记
	const scope = useContext(TranscriptContext)?.threadId ?? "";
	const key = id === undefined ? undefined : `${scope}/${id}`;
	const [open, setOpen] = useState(
		() => (key !== undefined ? toggled.get(key) : undefined) ?? defaultOpen,
	);
	const bodyId = useId();
	const style = TONE[tone];
	const foldable = children !== undefined && children !== null;
	useRevealOpen(() => setOpen(true));
	const shown = foldable && open;
	const brief = shown ? "" : summary;
	const toggle = () => {
		if (key !== undefined) toggled.set(key, !open);
		setOpen(!open);
	};
	const lead = (
		<>
			{avatar ? (
				<span aria-hidden className="inline-flex shrink-0">
					{avatar}
				</span>
			) : (
				<span
					aria-hidden
					data-testid="oryn-source-icon"
					className={`inline-grid size-6 shrink-0 place-items-center rounded-md border ${style.chip}`}
				>
					<Icon name={icon} size={13} />
				</span>
			)}
			{source ?? (
				<span
					title={label}
					data-source-label=""
					className="min-w-0 truncate font-medium text-[13px] text-fg"
				>
					{label}
				</span>
			)}
		</>
	);
	// 摘要占掉剩下的宽度；来源太长时最多让到一半多一点
	const leadWidth = brief ? "max-w-[62%] shrink-0" : "flex-1";
	const briefText = brief && (
		<span
			title={brief}
			data-testid="oryn-summary"
			className="min-w-0 flex-1 truncate text-muted text-xs"
		>
			{brief}
		</span>
	);
	const chevron = (
		<Icon
			name="chevronRight"
			size={13}
			aria-hidden
			className={`shrink-0 text-faint transition-transform duration-150 ${shown ? "rotate-90" : ""}`}
		/>
	);
	const row = `flex min-w-0 items-center gap-2.5 self-stretch text-left`;
	const press =
		"transition-colors duration-150 hover:bg-fg/5 focus-visible:outline-2 focus-visible:outline-accent focus-visible:-outline-offset-2";
	return (
		<section
			data-testid={testId}
			data-tone={tone}
			data-kind={kind}
			data-open={foldable ? open : undefined}
			aria-label={label}
			className={`@container w-full min-w-0 overflow-hidden rounded-xl border bg-panel/60 ${style.card} ${dim ? "opacity-80" : ""}`}
		>
			<header
				className={`${HEADER} bg-inset/40 ${shown ? `border-b ${style.rule}` : ""}`}
			>
				<span className="sr-only">{t("transcript.automated")}</span>
				{href ? (
					<>
						<Link
							to={href}
							data-testid="oryn-source-link"
							className={`${row} ${press} ${leadWidth} rounded-md pl-2.5 hover:[&_[data-source-label]]:underline`}
						>
							{lead}
						</Link>
						{foldable && (
							<button
								type="button"
								aria-expanded={open}
								aria-controls={shown ? bodyId : undefined}
								aria-label={t(open ? "oryn.close" : "oryn.open", { label })}
								onClick={toggle}
								className={`${row} ${press} justify-end px-3 ${brief ? "flex-1" : "shrink-0"}`}
							>
								{briefText}
								{chevron}
							</button>
						)}
					</>
				) : foldable ? (
					<button
						type="button"
						aria-expanded={open}
						aria-controls={shown ? bodyId : undefined}
						onClick={toggle}
						className={`${row} ${press} flex-1 pr-3 pl-2.5`}
					>
						<span className={`flex min-w-0 items-center gap-2.5 ${leadWidth}`}>
							{lead}
						</span>
						{briefText}
						{chevron}
					</button>
				) : (
					<div className={`${row} flex-1 pr-3 pl-2.5`}>
						<span className={`flex min-w-0 items-center gap-2.5 ${leadWidth}`}>
							{lead}
						</span>
						{briefText}
					</div>
				)}
				{trailing && (
					<span className="flex shrink-0 items-center gap-1 pr-2">
						{trailing}
					</span>
				)}
			</header>
			{shown && (
				<div
					id={bodyId}
					className="flex min-w-0 flex-col gap-2 px-3.5 py-3 text-fg"
				>
					{children}
				</div>
			)}
		</section>
	);
}
