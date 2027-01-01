/**
 * 手机侧栏的一行：左边大图标，状态是图标角上的小标；右边标题一行，第二行写正在做什么、在等什么、为什么停下，空闲的写谁做的。
 * 圆的是人（role、Bot），方的是事（线程、空间、项目）。线程色画在图标底上。
 * 子 agent、子线程、复核行由 `ThreadRow` 照旧挂在下面。
 */
import {
	type CSSProperties,
	createContext,
	type ReactNode,
	useEffect,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import type { Schemas, Thread, ThreadState } from "../../../api/client";
import { formatRelative, formatUptime } from "../../../lib/format";
import { activityOf } from "../../../lib/inbox";
import { threadHue } from "../../../lib/thread-color";
import { workAlert, workStateDetails } from "../../../lib/work-state";
import { useThreadFace } from "../../rail/thread-face";
import { IdentityAvatar } from "../../ui/IdentityAvatar";
import { Icon, type IconName } from "../../ui/icons";
import { threadStateLabel } from "../../ui/primitives";
import { ReviewMark } from "../ReviewBranch";

/** 这棵树画在手机侧栏里：最外层的线程行换成大行。 */
export const PhoneLook = createContext(false);

/** 子行的缩进：引导线对着大图标的中线（行内边距 14px + 图标半宽 22px）。 */
export const PHONE_DEPTH = 1.375;

/** 图标角上的状态。空闲不标；空闲但有东西还没推送时是上传图标。 */
export function Corner({
	state,
	thread,
}: {
	state: ThreadState;
	/** 给了才看推送状态与出错的原因 */
	thread?: Thread;
}): ReactNode {
	const { t } = useTranslation();
	const push = thread ? workAlert(state, thread) : null;
	if (push && thread)
		return (
			<span
				role="img"
				className="ps-corner"
				data-st="push"
				data-work={push}
				aria-label={workStateDetails(t, thread)}
			>
				<Icon name="upload" size={13} aria-hidden />
			</span>
		);
	if (state === "idle") return null;
	return (
		<span
			role="img"
			className="ps-corner"
			data-st={state}
			aria-label={threadStateLabel(t, state, thread?.error)}
		>
			{state === "awaiting_input" ? (
				<i data-mark="?" />
			) : state === "error" ? (
				<i data-mark="!" />
			) : (
				<span className="ps-run">
					<svg
						className="animate-spin will-change-transform"
						viewBox="0 0 16 16"
						aria-hidden="true"
					>
						<circle cx="8" cy="8" r="5.2" />
						<path d="M8 2.8a5.2 5.2 0 0 1 5.2 5.2" />
					</svg>
				</span>
			)}
		</span>
	);
}

/** 线程的图：自己的图标；没有图标时是做事的人。 */
export function ThreadPic({
	thread,
	icon,
	size = 40,
}: {
	thread: Thread;
	icon?: string;
	size?: number;
}): ReactNode {
	const face = useThreadFace(thread);
	const hue = threadHue(thread.color);
	if (icon)
		return (
			<span
				aria-hidden
				className="ps-tile"
				data-glyph={icon}
				data-hue={hue === undefined ? undefined : ""}
				style={{ "--s": `${size}px`, "--h": hue } as CSSProperties}
			/>
		);
	return (
		<span
			aria-hidden
			className="ps-face"
			data-row-face={face.of}
			data-hue={hue === undefined ? undefined : ""}
			style={{ "--s": `${size}px`, "--h": hue } as CSSProperties}
		>
			<IdentityAvatar
				identity={face.identity}
				of={face.of}
				size={size}
				shape="circle"
				{...(face.glyph ? { glyph: face.glyph } : {})}
			/>
		</span>
	);
}

function Mark({
	icon,
	label,
	bad = false,
	off = false,
	n,
}: {
	icon: IconName;
	label: string;
	bad?: boolean;
	/** 画一道斜线：关掉了 */
	off?: boolean;
	n?: string;
}): ReactNode {
	return (
		<span
			role="img"
			aria-label={label}
			data-bad={bad ? "" : undefined}
			data-off={off ? "" : undefined}
			data-n={n}
			className="ps-mark"
		>
			<Icon name={icon} size={13} aria-hidden />
		</span>
	);
}

/** 第二行右边的小标：所属项目、置顶、定时、静音、PR、派出几条。 */
function Marks({
	thread,
	project,
}: {
	thread: Thread;
	project?: Schemas["Project"];
}): ReactNode {
	const { t } = useTranslation();
	const pulls = thread.pulls ?? [];
	return (
		<span className="ps-marks">
			{project && (
				<span aria-hidden className="ps-tag" data-name={project.name} />
			)}
			{thread.review?.state === "passed" && (
				<ReviewMark review={thread.review} />
			)}
			{thread.pinned && <Mark icon="pin" label={t("sidebar.pinned")} />}
			{thread.schedule?.enabled && (
				<Mark icon="clock" label={t("sidebar.scheduled")} />
			)}
			{thread.muted && <Mark icon="bell" label={t("sidebar.muted")} off />}
			{pulls.length > 0 && (
				<Mark
					icon={
						pulls.every((p) => p.state === "merged") ? "merge" : "pullRequest"
					}
					label={t("sidebar.pullRequest")}
					bad={pulls.some((p) => p.checks === "failure" && p.state === "open")}
				/>
			)}
			{thread.childCount ? (
				<Mark
					icon="fork"
					label={t("sidebar.childrenDone", {
						done: thread.childDoneCount ?? 0,
						count: thread.childCount,
					})}
					n={`${thread.childDoneCount ?? 0}/${thread.childCount}`}
				/>
			) : null}
		</span>
	);
}

/** 链接里的文字只有标题和要你知道的那句；时间、活动、图标都走 data 属性。 */
export function PhoneLine({
	thread,
	title,
	icon,
	state,
	say,
	more,
	activity,
	now,
	time,
	project,
}: {
	thread: Thread;
	title: string;
	icon?: string;
	state: ThreadState;
	/** 在等什么、为什么停下 */
	say?: string;
	/** 连着问了几题 */
	more?: number;
	activity?: string;
	now: number;
	time?: string;
	project?: Schemas["Project"];
}): ReactNode {
	const { t, i18n } = useTranslation();
	const face = useThreadFace(thread);
	const waits = thread.state === "awaiting_input";
	const d = formatUptime(
		Math.max(0, now - thread.stateChangedAt),
		i18n.language,
	);
	const long = t("attention.waited", { d });
	const when =
		time ??
		(waits
			? t("sidebar.waited", { d })
			: formatRelative(activityOf(thread), now));
	return (
		<>
			<span className="ps-pic">
				<ThreadPic thread={thread} {...(icon ? { icon } : {})} />
				<Corner state={state} thread={thread} />
			</span>
			<span
				className="ps-mid"
				data-st={thread.state}
				data-new={thread.unread ? "" : undefined}
			>
				<span className="ps-l1">
					<span className="ps-ti">{title}</span>
					<span
						aria-hidden
						className="ps-time"
						data-time={when}
						{...(waits ? { title: long } : {})}
					/>
					{waits && <span className="sr-only">{long}</span>}
				</span>
				<span className="ps-l2">
					{say || waits ? (
						<span
							className="ps-tx"
							{...(waits ? { "data-waiting-for": "" } : { "data-failure": "" })}
						>
							{say || t("sidebar.asking")}
						</span>
					) : (
						<span
							aria-hidden
							className="ps-tx"
							data-say={activity ?? face.name}
						/>
					)}
					{more && (
						<span
							aria-hidden
							className="ps-tag"
							data-name={t("attention.ask.count", { count: more })}
						/>
					)}
					<Marks thread={thread} {...(project ? { project } : {})} />
					{thread.unread && (
						<span
							role="img"
							aria-label={t("sidebar.unread")}
							className="ps-dot"
						/>
					)}
				</span>
			</span>
		</>
	);
}

/** 一段会展开收起的内容；收起的过渡走完才卸下。 */
export function Fold({
	open,
	children,
}: {
	open: boolean;
	children: () => ReactNode;
}): ReactNode {
	const [kept, setKept] = useState(open);
	useEffect(() => {
		if (open) {
			setKept(true);
			return;
		}
		const timer = setTimeout(() => setKept(false), 280);
		return () => clearTimeout(timer);
	}, [open]);
	return (
		<div className="ps-fold" data-open={open ? "" : undefined} inert={!open}>
			<div>{(open || kept) && children()}</div>
		</div>
	);
}

/** 块里最后一行：还收着几条，点一下全出来。 */
export function Rest({
	open,
	label,
	minis,
	push,
	onToggle,
}: {
	open: boolean;
	label: string;
	/** 收着的里面有几条还没推送 */
	push?: string;
	minis?: ReactNode;
	onToggle: () => void;
}): ReactNode {
	return (
		<button
			type="button"
			className="ps-rest"
			aria-expanded={open}
			data-project-more=""
			onClick={onToggle}
		>
			<span aria-hidden className="ps-minis">
				{open ? null : minis}
			</span>
			{label}
			<Icon name={open ? "chevronUp" : "chevronDown"} size={14} aria-hidden />
			{push && (
				<span className="ps-held">
					<Icon name="upload" size={13} aria-hidden />
					{push}
				</span>
			)}
		</button>
	);
}

/** 一行入口：小图标、名字、右边的箭头或数。 */
export function simpleRow(icon: IconName, label: string): ReactNode {
	return (
		<>
			<span aria-hidden className="ps-sic">
				<Icon name={icon} size={18} />
			</span>
			<span className="ps-name">{label}</span>
		</>
	);
}
