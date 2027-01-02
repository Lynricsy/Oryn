/**
 * 手机线程页头（compact）：骨架是 `CompactHeader`（侧栏圆钮、标题胶囊、标题菜单，含 iOS 原生页头的登记），右边是视图菜单
 * （圆钮，ThreadPage 给）。
 * 标题胶囊两行：标题（标题卡图标 / 线程色）+ 一行状态（Space、项目、orb / runner、定时、公开）。线程的状态再多也只挤在这一行，
 * 页头的按钮不随功能增多；全部操作都在点标题打开的标题菜单里。
 *
 * 标题菜单：顶部三个常用操作（归档、分享、会话树）；然后是带说明的状态行（运行环境、定时、公开链接、关联的 GitHub PR、
 * GitHub 任务状态），只在线程真有这些状态时出现；
 * 最后是其余操作：常用的在外面，少用的收进「更多」。带子菜单的项在菜单里原地换页（顶部「返回」）。
 * 切到面板标签（`visible` 为假）时 iOS 原生页头让位。
 */

import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router";
import { useBoxOfOrb } from "../../api/box-queries";
import type { PullRef } from "../../api/github-queries";
import { useSchedule } from "../../api/schedule-queries";
import { formatCost, formatRelative } from "../../lib/format";
import type { NativeIcon, NativeMark, NativeSeg } from "../../lib/host";
import {
	glyphHex,
	markHex,
	useNativeHeaderAvailable,
} from "../../lib/native-header";
import { glyphTile, useNerdMask } from "../../lib/nerd-mask";
import { useShownOrb } from "../../lib/orb-status";
import { parseTitleCard } from "../../lib/title";
import { useThread } from "../../state/stores";
import { uiStore } from "../../state/ui";
import { boxThreadLabel } from "../boxes/box-model";
import { useSessionCost } from "../composer/ComposerMeta";
import { openPull, prIcon, prRepoLabel, prStatusText } from "../github/PrChip";
import { PullDetailDialog } from "../github/PullDetailDialog";
import { useHeaderRecovery } from "../recovery/HeaderRecovery";
import { recoveryIcon } from "../recovery/RecoveryTag";
import { ProjectBadge, StatusDot, TitleGlyph } from "../ui/data";
import { Icon } from "../ui/icons";
import { OrbBead, orbVisual } from "../ui/OrbBead";
import type { MenuItem } from "../ui/primitives";
import { badgeSeg, CompactHeader, type Row } from "./CompactHeader";
import { headerStatus, useRunStatus } from "./run-status";
import {
	githubTaskIcon,
	githubTaskText,
	githubTaskUrl,
	hueVar,
	shortPath,
	threadHue,
	useOrbOf,
	useThreadActions,
	useThreadProject,
	useThreadSpace,
} from "./ThreadHeader";

export function CompactThreadHeader({
	threadId,
	veil,
	safeTop = 0,
	viewMenu,
	visible = true,
}: {
	threadId: string;
	/** 渐进模糊纱的高度（px） */
	veil: number;
	/** 页面铺到状态栏下面时的顶部安全区（px，ThreadPage 给） */
	safeTop?: number;
	/** 右上角的视图菜单（`ThreadViewMenu round`） */
	viewMenu?: ReactNode;
	/** 转录纸面是否看得见；切到面板标签时为假，原生页头当帧让位 */
	visible?: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const thread = useThread(threadId, (s) => s.thread);
	const orb = useShownOrb(useOrbOf(threadId));
	const navigate = useNavigate();
	// box 线程（M23）：拿到 box 之后环境写成 `<box> · <app 或 机器>`；之前保持 orb 的文案与图标
	const box = useBoxOfOrb(orb?.box ? orb.id : undefined);
	const boxText = boxThreadLabel(orb, thread, box ? [box] : undefined, t);
	const project = useThreadProject(thread?.projectId);
	const space = useThreadSpace(thread?.spaceId);
	const runSchedule = useSchedule(thread?.scheduleRun?.scheduleId);
	const { cost } = useSessionCost(threadId);
	const { items, error, openSchedule, archiveDialog } =
		useThreadActions(threadId);
	const [pullDetail, setPullDetail] = useState<PullRef | null>(null);
	// 页头在切线程（返回 / 前进）时被复用：PR 详情是上一个线程的，立刻收起
	const [detailThread, setDetailThread] = useState(threadId);
	if (detailThread !== threadId) {
		setDetailThread(threadId);
		setPullDetail(null);
	}
	const nativeOn = useNativeHeaderAvailable();

	const card = parseTitleCard(thread?.title ?? "");
	// 原生页头画不了 Nerd 字形：可能接管原生页头时先在网页里画成模板图（见 nerd-mask.ts）
	const titleMask = useNerdMask(card.icon, nativeOn);
	const projectMask = useNerdMask(project?.icon ?? undefined, nativeOn);
	const spaceMask = useNerdMask(space?.icon ?? undefined, nativeOn);
	const hue = threadHue(thread?.color);
	const title = card.text || t("thread.untitled");
	const working = thread?.state === "working";
	const runner = orb?.kind === "runner";
	const run = useRunStatus(threadId);
	const env = orb ? headerStatus(orb, run, t) : null;
	const runnerName = orb?.providerName ?? t("runner.label");
	const shares = thread?.publicShares ?? 0;
	const schedule = thread?.schedule;
	const scheduleLive = schedule?.enabled && schedule.nextRunAt !== undefined;
	const scheduleRun = thread?.scheduleRun;
	const runName = runSchedule.data?.name || t("sidebar.scheduledRuns");

	const byKey = new Map(items.map((i) => [i.key, i]));
	const pick = (keys: string[]): MenuItem[] =>
		keys.flatMap((k) => {
			const item = byKey.get(k);
			return item ? [item] : [];
		});

	const quick = [
		...pick(["archive", "share"]),
		{
			key: "tree",
			icon: "tree",
			label: t("thread.tree"),
			onSelect: () => uiStore.getState().open({ kind: "tree" }),
		} satisfies MenuItem,
	];

	const repoLabel = (p: PullRef) =>
		prRepoLabel(p, project?.github?.fullName, thread?.linkedRepos);
	const detailPull =
		pullDetail &&
		thread?.pulls?.find(
			(p) => p.repo === pullDetail.repo && p.number === pullDetail.number,
		);

	const status: Row[] = [];
	if (orb && env) {
		// 说明行文字：网页与原生共用同一串
		const envText = `${
			runner
				? orb.state === "ready"
					? t("runner.online")
					: t("runner.offline")
				: env.label
		}${runner && thread?.cwd ? ` · ${shortPath(thread.cwd)}` : ""}`;
		status.push({
			key: "env",
			icon: boxText ? "hardDrives" : runner ? "device" : "box",
			label: boxText
				? t("titleMenu.runsOn", { name: boxText })
				: runner
					? t("titleMenu.runsOn", { name: runnerName })
					: t("thread.orb"),
			sub: (
				<span className="inline-flex min-w-0 items-center gap-1.5">
					{env.failed ? (
						<StatusDot tone="err" />
					) : (
						<OrbBead state={orb.state} active={working} size={9} />
					)}
					<span className={`truncate ${env.failed ? "text-err" : ""}`}>
						{envText}
					</span>
				</span>
			),
			native: {
				sub: {
					text: envText,
					icon: { orb: env.failed ? "err" : orbVisual(orb.state, working) },
					...(env.failed && { tone: "err" as const }),
				},
			},
			// 只有一件事可做时点行直接打开信息页；box 线程另有「打开 box」，才用子菜单二选一
			...(box && boxText
				? {
						children: [
							{
								key: "info",
								icon: "info",
								label: t("titleMenu.envInfo"),
								onSelect: () => uiStore.getState().setThreadTab("info"),
							},
							{
								key: "box",
								icon: "hardDrives",
								label: t("boxes.openBox"),
								onSelect: () => navigate(`/boxes/${box.id}`),
							},
						] satisfies MenuItem[],
					}
				: { onSelect: () => uiStore.getState().setThreadTab("info") }),
		});
	}
	if (schedule)
		status.push({
			key: "scheduled",
			icon: "clock",
			label: t("titleMenu.schedule"),
			sub: scheduleLive
				? t("titleMenu.scheduleNext", {
						when: formatRelative(schedule.nextRunAt ?? Date.now()),
					})
				: t("schedule.paused"),
			onSelect: () => openSchedule({ mode: "thread" }),
		});
	if (scheduleRun)
		status.push({
			key: "scheduleRun",
			icon: "repeat",
			label: t("sidebar.scheduledRuns"),
			sub: `${runName} #${scheduleRun.run}`,
			onSelect: () =>
				openSchedule({ mode: "new_thread", id: scheduleRun.scheduleId }),
		});
	if (shares > 0)
		status.push({
			key: "public",
			icon: "globe",
			label: t("share.header.badge"),
			sub: t("titleMenu.publicLinks", { count: shares }),
			onSelect: () => uiStore.getState().open({ kind: "share" }),
		});
	for (const p of thread?.pulls ?? [])
		status.push({
			key: `pr-${p.repo}-${p.number}`,
			icon: prIcon(p),
			label: `${repoLabel(p) ?? ""}#${p.number} ${p.title}`,
			sub: prStatusText(p, t),
			children: [
				{
					key: "detail",
					icon: "info",
					label: t("thread.pr.detail.open"),
					onSelect: () => setPullDetail(p),
				},
				{
					key: "open",
					icon: "external",
					label: t("thread.pr.open"),
					onSelect: () => openPull(p),
				},
			],
		});
	const task = thread?.githubTask;
	if (task) {
		const { subject, state } = githubTaskText(task, t);
		status.push({
			key: "githubTask",
			icon: githubTaskIcon(task),
			label: `${task.repo} ${subject}`,
			sub: state,
			onSelect: () => window.open(githubTaskUrl(task), "_blank", "noopener"),
		});
	}
	// 原生菜单的说明行：网页说明是字符串的原样给原生（运行环境行上面自己给了带状态珠的那份）
	for (const row of status)
		if (typeof row.sub === "string")
			row.native = { ...row.native, sub: { text: row.sub } };

	const costItem = byKey.get("costUsage");
	// 原生菜单只有一层子页：自己带子页的（颜色、稍后提醒）不能放进来
	const more = [
		pick([
			"labels",
			"mute",
			// 已有定时时由上面的状态行打开
			...(schedule ? [] : ["schedule"]),
		]),
		[
			...pick(["swapOrb", "export"]),
			...(costItem ? [{ ...costItem, hint: formatCost(cost) }] : []),
		],
		pick(["link", "systemShare", "openInApp"]),
		pick(["debug", "forgetMemory"]),
	].flatMap((group) => group.map((item, i) => ({ ...item, divider: i === 0 })));
	const groups: MenuItem[][] = [
		pick(["questions", "find"]),
		pick(["rename", "pin", "snooze", "color"]),
		[
			...pick(["fork", "attachments"]),
			{ key: "more", icon: "more", label: t("titleMenu.more"), children: more },
		],
		pick(["archiveShipped"]),
		pick(["delete"]),
	];

	const held = useHeaderRecovery(threadId);
	// 状态行：线程的状态再多也只挤在胶囊第二行，按 Space / 项目 / 运行环境 / 定时 / 公开 的顺序
	const meta: ReactNode[] = [];
	if (space)
		meta.push(
			<span key="space" className="inline-flex min-w-0 items-center gap-1">
				<ProjectBadge name={space.name} icon={space.icon} size={13} />
				<span className="truncate">{space.name}</span>
			</span>,
		);
	if (project)
		meta.push(
			<span key="project" className="inline-flex min-w-0 items-center gap-1">
				<ProjectBadge name={project.name} icon={project.icon} size={13} />
				<span className="truncate">{project.name}</span>
			</span>,
		);
	// 在等额度、停下时写这个，让掉环境那一段：窄的地方只放得下一样
	if (held) {
		const { name, weight } = recoveryIcon(held);
		meta.push(
			<span
				key="recovery"
				data-testid="title-recovery"
				data-g={held.own ? "own" : held.group}
				className="rc-ink inline-flex shrink-0 items-center gap-1"
			>
				<Icon name={name} weight={weight} size={11} className="shrink-0" />
				<b className="font-semibold">{held.tag}</b>
				{held.short && (
					<span className="text-muted tabular-nums">{held.short}</span>
				)}
			</span>,
		);
	} else if (orb && env)
		meta.push(
			<span
				key="env"
				data-testid="title-env"
				className={`inline-flex min-w-0 shrink-0 items-center gap-1 ${env.failed ? "text-err" : ""}`}
			>
				{boxText ? (
					<Icon name="hardDrives" size={11} className="shrink-0" />
				) : env.failed ? (
					<StatusDot tone="err" />
				) : (
					<OrbBead state={orb.state} active={working} size={9} />
				)}
				<span className="max-w-24 truncate">
					{boxText ?? (runner ? runnerName : env.label)}
				</span>
			</span>,
		);
	const marks = [
		schedule && (
			<Icon
				key="schedule"
				name="clock"
				size={11}
				className={scheduleLive ? "" : "text-ghost"}
			/>
		),
		scheduleRun && <Icon key="run" name="repeat" size={11} />,
		shares > 0 && <Icon key="public" name="globe" size={11} />,
		(thread?.pulls?.length ?? 0) > 0 && (
			<Icon key="pr" name="pullRequest" size={11} />
		),
	].filter(Boolean);
	if (marks.length > 0)
		meta.push(
			<span
				key="marks"
				aria-hidden
				className="inline-flex shrink-0 items-center gap-1 text-faint"
			>
				{marks}
			</span>,
		);

	// 原生页头的胶囊第二行：与上面的 meta / marks 一一对应
	const nativeContent = ({ dark }: { dark: boolean }) => {
		const nativeMeta: NativeSeg[] = [];
		if (space) nativeMeta.push(badgeSeg(space, spaceMask, dark));
		if (project) nativeMeta.push(badgeSeg(project, projectMask, dark));
		if (held)
			nativeMeta.push({
				text: held.short ? `${held.tag} ${held.short}` : held.tag,
				icon: {
					symbol: held.ready
						? "checkmark"
						: held.group === "stop"
							? "pause.fill"
							: "hourglass",
				},
			});
		else if (orb && env)
			nativeMeta.push(
				boxText
					? { text: boxText, icon: { symbol: "externaldrive" } }
					: {
							text: runner ? runnerName : env.label,
							icon: { orb: env.failed ? "err" : orbVisual(orb.state, working) },
							...(env.failed && { tone: "err" as const }),
						},
			);
		const nativeMarks: NativeMark[] = [];
		if (schedule)
			nativeMarks.push({
				symbol: "clock",
				...(scheduleLive ? {} : { dim: true }),
			});
		if (scheduleRun) nativeMarks.push({ symbol: "clock.arrow.2.circlepath" });
		if (shares > 0) nativeMarks.push({ symbol: "globe" });
		if ((thread?.pulls?.length ?? 0) > 0)
			nativeMarks.push({ symbol: "arrow.triangle.pull" });
		const hueDot: NativeIcon | undefined =
			hue !== undefined ? { dot: markHex(hue, dark) } : undefined;
		return {
			icon: card.icon
				? (glyphTile(card.icon, titleMask, glyphHex(dark)) ?? hueDot)
				: hueDot,
			meta: nativeMeta,
			marks: nativeMarks,
		};
	};

	return (
		<CompactHeader
			id={threadId}
			testId="compact-thread-header"
			titleTestId="thread-title"
			metaTestId="title-meta"
			veil={veil}
			safeTop={safeTop}
			visible={visible}
			title={title}
			glyph={
				card.icon ? (
					<TitleGlyph icon={card.icon} />
				) : (
					hue !== undefined && (
						<span
							aria-hidden
							className="thread-mark h-2 w-2 shrink-0 rounded-full"
							style={hueVar(hue)}
						/>
					)
				)
			}
			meta={meta}
			error={error ?? undefined}
			quick={quick}
			status={status}
			groups={groups}
			native={nativeContent}
			// iPhone Duo 竖栏在时视图菜单登记进竖栏、这里不画（ThreadViewMenu），侧栏钮由竖栏顶上的开关取代
			trailing={viewMenu}
		>
			{archiveDialog}
			{detailPull && (
				<PullDetailDialog
					threadId={threadId}
					pull={detailPull}
					repoLabel={repoLabel(detailPull)}
					status={prStatusText(detailPull, t)}
					onClose={() => setPullDetail(null)}
				/>
			)}
		</CompactHeader>
	);
}
