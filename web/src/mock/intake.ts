/**
 * mock 后端的分享落点列表（M52）：`GET /api/v1/intake/targets`，顺序与字段同 orynd（`internal/api/intake.go`）：
 * 全局助手 → 最近 8 条未归档的工作线程（`lastPromptAt` 降序，没有时按 `updatedAt`）→ 未归档的专职 Bot →
 * 未归档的 Space。只读：主线还没有时省略 `threadId`，不创建。
 */
import type { Schemas, Thread } from "../api/client";
import { PRIMARY_BOT_ID } from "../lib/bots";
import { parseTitleCard } from "../lib/title";

type IntakeTarget = Schemas["IntakeTarget"];
type Avatar = Schemas["NotificationAvatar"];

export interface IntakeDeps {
	threads: Iterable<Thread>;
	/** 未归档的 Bot，主 Bot 在前（`MockBots.activeBots`） */
	bots: Schemas["Bot"][];
	/** Bot 的显示名（`MockBots.name`） */
	botName: (id: string) => string;
	spaces: Schemas["Space"][];
	projects: Schemas["Project"][];
	attachmentBytes: number;
}

/** 同 orynd `library.MaxBytes` */
const LIBRARY_BYTES = 100 * 1024 * 1024;
const RECENT = 8;

function threadAvatar(t: Thread | undefined): Avatar {
	const av: Avatar = { kind: "thread" };
	const icon = t ? parseTitleCard(t.title).icon : undefined;
	if (icon) av.icon = icon;
	if (t?.color) av.color = t.color;
	return av;
}

function botAvatar(b: Schemas["Bot"]): Avatar {
	return b.avatarIcon
		? { kind: "assistant", icon: b.avatarIcon }
		: { kind: "assistant" };
}

export function intakeTargets(d: IntakeDeps): Schemas["IntakeTargets"] {
	const all = [...d.threads];
	const mainOf = new Map<string, Thread>();
	for (const t of all)
		if (t.main && !t.archivedAt) mainOf.set(t.botId ?? PRIMARY_BOT_ID, t);
	const bot = (b: Schemas["Bot"], kind: "assistant" | "bot"): IntakeTarget => {
		const main = mainOf.get(b.id);
		return {
			kind,
			...(kind === "bot" ? { botId: b.id } : {}),
			...(main ? { threadId: main.id } : {}),
			title: d.botName(b.id),
			avatar: botAvatar(b),
			pool: "library",
		};
	};
	const targets: IntakeTarget[] = [];
	const primary = d.bots.find((b) => b.id === PRIMARY_BOT_ID);
	if (primary) targets.push(bot(primary, "assistant"));
	const recent = all
		.filter((t) => (t.kind ?? "work") === "work" && !t.archivedAt)
		.sort(
			(a, b) =>
				(b.lastPromptAt ?? b.updatedAt) - (a.lastPromptAt ?? a.updatedAt) ||
				a.id.localeCompare(b.id),
		)
		.slice(0, RECENT);
	for (const t of recent)
		targets.push({
			kind: "thread",
			threadId: t.id,
			title: parseTitleCard(t.title).text,
			avatar: threadAvatar(t),
			pool: "attachments",
		});
	for (const b of d.bots)
		if (b.id !== PRIMARY_BOT_ID) targets.push(bot(b, "bot"));
	const byId = new Map(all.map((t) => [t.id, t]));
	for (const s of [...d.spaces].sort((a, b) => a.name.localeCompare(b.name)))
		if (!s.archivedAt)
			targets.push({
				kind: "space",
				spaceId: s.id,
				threadId: s.threadId,
				title: parseTitleCard(s.name).text,
				avatar: threadAvatar(byId.get(s.threadId)),
				pool: "library",
			});
	return {
		targets,
		projects: d.projects
			.filter((p) => !p.archivedAt)
			.map((p) => ({ id: p.id, name: p.name }))
			.sort((a, b) => a.name.localeCompare(b.name)),
		limits: {
			attachmentBytes: d.attachmentBytes,
			libraryBytes: LIBRARY_BYTES,
			maxFiles: 20,
		},
	};
}
