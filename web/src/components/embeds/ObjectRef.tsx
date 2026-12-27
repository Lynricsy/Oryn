/**
 * 控制面对象引用（M51）：`[文字](oryn://<kind>/<id>)` 与 `<oryn://<kind>/<id>>`。
 * 元数据来自 `refs/resolve`（`api/refs-queries`：同一线程同一轮的请求合并、按 ref 缓存），规则按本线程的可见性。
 *
 * - 句中：药丸。agent 写了链接文字时以它为标签，否则用解析出的标题；autolink 指向线程时是 `ThreadChip`（实时标题与状态）。
 *   有站内路由（`href`）时可点，artifact 优先走转录的 `openArtifact`（线程页开右面板）。
 * - 独占一段：卡片。artifact 用 `ArtifactCard`；线程是实时标题 + 状态的卡片；其余是图标、标题、说明。
 * - 不存在或无权（`unavailable`）：删除线、变淡的药丸 / 卡片，不可点。
 * - kind 不认得或 id 不合法：按普通链接文字显示，不可点、不请求。
 * - 只读页（分享）：不解析，只显示 agent 写的文字（autolink 显示 `kind/id`），不可点。
 * - 流式中还在长的段：不请求，先显示文字药丸。
 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router";
import { useArtifact } from "../../api/artifact-queries";
import type { ThreadState } from "../../api/client";
import { type ThreadRef, useThreadRef } from "../../api/refs-queries";
import { isArtifactKind, kindIcon } from "../../lib/artifacts/kinds";
import {
	type OrynKind,
	type OrynRef,
	parseOrynRef,
} from "../../lib/embed-target";
import { parseTitleCard } from "../../lib/title";
import type { TokenCategory, TokenKind } from "../../lib/token-style";
import { useIndex } from "../../state/stores";
import { useUi } from "../../state/ui";
import { ArtifactCard } from "../artifacts/ArtifactCard";
import { ThreadChip } from "../transcript/ActivityLine";
import type { IconName } from "../ui/icons";
import { ThreadStateIcon } from "../ui/primitives";
import { WorkItemChip } from "../workitems/WorkItemChip";
import type { EmbedEnv } from "./env";
import { RefCard, RefPill } from "./RefParts";

const LOOK: Record<
	OrynKind,
	{ icon: IconName; tone: TokenKind; category?: TokenCategory }
> = {
	thread: { icon: "chats", tone: "mention", category: "chat" },
	artifact: { icon: "sparkle", tone: "paste" },
	secret: { icon: "key", tone: "secret" },
	project: { icon: "folder", tone: "mention", category: "vcs" },
	box: { icon: "box", tone: "mention", category: "ssh" },
	item: { icon: "target", tone: "mention", category: "mcp" },
	model: { icon: "cpu", tone: "mention", category: "models" },
};

/** 链接文字里的事项标题：Bot 写的 `[#12 标题](oryn://item/12)` 去掉开头的 `#12`。 */
function itemTitleOf(text: string, id: string): string {
	const head = `#${id}`;
	return (text.startsWith(head) ? text.slice(head.length) : text).trim();
}

/** artifact 的说明（「类型 · vN」）里开头的类型；认不出时 web。 */
function artifactKindOf(detail: string | undefined): string {
	const head = detail?.split(/[\s·]/)[0]?.toLowerCase();
	return isArtifactKind(head) ? head : "web";
}

export function ObjectRef({
	env,
	target,
	text,
	solo,
	live,
}: {
	env: EmbedEnv;
	target: string;
	/** agent 写的链接文字；autolink 时为空串 */
	text: string;
	solo: boolean;
	live: boolean;
}): ReactNode {
	const ref = parseOrynRef(target);
	if (!ref || env.readOnly)
		return (
			<span className="md-ref-text" title={target}>
				{text || (ref ? `${ref.kind}/${ref.id}` : target)}
			</span>
		);
	return (
		<ResolvedRef env={env} oryn={ref} text={text} solo={solo} live={live} />
	);
}

function ResolvedRef({
	env,
	oryn,
	text,
	solo,
	live,
}: {
	env: EmbedEnv;
	oryn: OrynRef;
	text: string;
	solo: boolean;
	live: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const q = useThreadRef(env.threadId, oryn.ref, !live);
	// Space 协调者可能引用已删掉的对象：触屏没有悬停提示，所以把「不可用」写在标签后面
	const inSpace = useIndex((s) => s.threads[env.threadId]?.kind === "space");
	const opened = useUi(
		(s) => oryn.kind === "thread" && s.beside?.id === oryn.id,
	);
	const look = LOOK[oryn.kind];
	const fallback = text || `${oryn.kind}/${oryn.id}`;
	const r = q.data;
	// 事项：不等解析，直接是 chip（chip 自己读事项、实时更新）；只有确认不存在 / 无权时退回不可用的药丸
	if (oryn.kind === "item" && !live && r?.status !== "unavailable")
		return (
			<WorkItemChip
				number={Number(oryn.id)}
				title={itemTitleOf(text, oryn.id) || r?.title}
			/>
		);
	if (!r || live || r.status !== "ok") {
		const unavailable = r?.status === "unavailable";
		const title = unavailable ? t("embed.refUnavailable") : oryn.ref;
		if (solo && !live)
			return (
				<RefCard
					marker={`oryn-${oryn.kind}`}
					g={{ icon: look.icon }}
					title={fallback}
					detail={unavailable ? t("embed.unavailable") : undefined}
					hint={title}
					tone={look.tone}
					category={look.category}
					unavailable={unavailable}
				/>
			);
		return (
			<RefPill
				marker={`oryn-${oryn.kind}`}
				g={{ icon: look.icon }}
				label={fallback}
				title={title}
				tone={look.tone}
				category={look.category}
				unavailable={unavailable}
				note={unavailable && inSpace ? t("embed.unavailableNote") : undefined}
			/>
		);
	}
	if (solo) return <ObjectCard env={env} oryn={oryn} r={r} text={text} />;
	if (oryn.kind === "thread" && !text && r.id)
		return <ThreadChip threadId={r.id} title={r.title} state={r.state} />;
	const open =
		oryn.kind === "artifact" && r.id && env.openArtifact
			? () => env.openArtifact?.(r.id ?? "")
			: undefined;
	return (
		<RefPill
			marker={`oryn-${oryn.kind}`}
			g={{
				icon:
					oryn.kind === "artifact"
						? kindIcon(artifactKindOf(r.detail))
						: look.icon,
			}}
			label={text || r.title || fallback}
			title={[r.title, r.detail].filter(Boolean).join(" · ") || oryn.ref}
			tone={look.tone}
			category={look.category}
			to={open ? undefined : r.href}
			opened={opened}
			onOpen={open}
		/>
	);
}

function ObjectCard({
	env,
	oryn,
	r,
	text,
}: {
	env: EmbedEnv;
	oryn: OrynRef;
	r: ThreadRef;
	text: string;
}): ReactNode {
	const look = LOOK[oryn.kind];
	if (oryn.kind === "artifact" && r.id)
		return <ArtifactRefCard env={env} id={r.id} r={r} />;
	if (oryn.kind === "thread" && r.id)
		return <ThreadRefCard id={r.id} r={r} text={text} />;
	return (
		<RefCard
			marker={`oryn-${oryn.kind}`}
			g={{ icon: look.icon }}
			title={r.title || text || `${oryn.kind}/${oryn.id}`}
			detail={[r.detail, r.state].filter(Boolean).join(" · ") || undefined}
			hint={oryn.ref}
			tone={look.tone}
			category={look.category}
			to={r.href}
		/>
	);
}

/** 线程卡片：标题与状态取线程索引里的当前值（实时），索引里没有时用解析结果的快照。 */
function ThreadRefCard({
	id,
	r,
	text,
}: {
	id: string;
	r: ThreadRef;
	text: string;
}): ReactNode {
	const { t } = useTranslation();
	const thread = useIndex((s) => s.threads[id]);
	const title =
		(thread && parseTitleCard(thread.title).text) ||
		r.title ||
		text ||
		t("thread.untitled");
	const state = (thread?.state ?? r.state) as ThreadState | undefined;
	const glyph = parseTitleCard(thread?.title || r.title || "").icon;
	const opened = useUi((s) => s.beside?.id === id);
	return (
		<RefCard
			marker="oryn-thread"
			opened={opened}
			g={glyph ? { glyph } : { icon: LOOK.thread.icon }}
			title={title}
			detail={r.detail}
			hint={`oryn://thread/${id}`}
			tone={LOOK.thread.tone}
			category={LOOK.thread.category}
			to={r.href ?? `/t/${id}`}
			aside={
				state ? (
					<ThreadStateIcon
						state={state}
						size={14}
						error={thread?.error}
						review={thread?.review}
					/>
				) : undefined
			}
		/>
	);
}

/** artifact 卡片：详情到了用完整数据（缩略图、类型），之前用解析结果拼一张。 */
function ArtifactRefCard({
	env,
	id,
	r,
}: {
	env: EmbedEnv;
	id: string;
	r: ThreadRef;
}): ReactNode {
	const navigate = useNavigate();
	const detail = useArtifact(id, r.version);
	const artifact = detail.data?.artifact ?? {
		id,
		title: r.title ?? id,
		kind: artifactKindOf(r.detail) as "web",
		version: r.version ?? 1,
	};
	return (
		<div className="md-ref-artifact" data-embed-ref="oryn-artifact">
			<ArtifactCard
				artifact={{
					...artifact,
					version: detail.data?.version ?? artifact.version,
				}}
				form={env.compact ? "row" : "tile"}
				onOpen={(aid) =>
					env.openArtifact
						? env.openArtifact(aid)
						: navigate(r.href ?? `/artifacts/${aid}`)
				}
			/>
		</div>
	);
}
