/**
 * 交付一轮的改动：发给 agent 的提示词，以及从消息里把它读回来。
 *
 * 提交、推送、开 PR 都由 agent 做，这里只能要求它带哪些文件，不能保证；做完由环境核对（`turn-ship` 接口）。
 * 哪一轮交付过、选了哪些文件只记在这条消息里：换设备、刷新、环境释放之后都还在，不另存一份。
 * 所以两个方向在同一个文件里，改措辞时一起改；路径用 JSON 字符串写，换行和反引号不会断开格式。
 */

import type { TFunction } from "i18next";
import { hostedPushSteps } from "./ship-prompt";

/** `update` = 已有打开的 PR，推送更新；`direct` = 托管仓库，直接推上基线。 */
export type ShipMode = "pr" | "update" | "push" | "commit" | "direct";

export interface ShipRepo {
	/** 关联仓库的挂载名；缺省 = 主仓库 */
	mount?: string;
	mode: ShipMode;
	/** 基线分支 */
	base: string;
	/** `update`：推送给哪个 PR；`pr`：发出时这个仓库已有的最大 PR 号，之后更大的才是这次开的 */
	pull?: number;
	/** 仓库内路径；改名的新旧两个都在 */
	paths: string[];
}

export interface TurnShip {
	/** 这一轮首条用户消息的 entryId */
	turn: string;
	repos: ShipRepo[];
	/** 界面上算几个文件（改名算一个） */
	count: number;
	note?: string;
}

const HEAD = "Deliver the file changes from turn";
const NOTE = "Note from the user:";
const MODES: readonly ShipMode[] = ["pr", "update", "push", "commit", "direct"];

function steps({ mode, base, pull }: ShipRepo): string[] {
	const b = `\`${base}\``;
	switch (mode) {
		case "pr":
			return [
				`If HEAD is on ${b}, create a new branch with a short descriptive name first.`,
				"Commit the files with a clear message and push the branch to origin.",
				`Open a pull request against ${b} with \`gh pr create\`; the body should summarize what changed and how it was verified.`,
			];
		case "update":
			return [
				`Commit the files with a clear message and push to the branch of ${pull ? `pull request #${pull}` : "the open pull request"}.`,
				"Update the pull request description if it no longer matches.",
			];
		case "push":
			return [
				`If HEAD is on ${b}, create a new branch with a short descriptive name first.`,
				"Commit the files with a clear message and push the branch to origin. Do not open a pull request.",
			];
		case "commit":
			return ["Commit the files with a clear message. Do not push."];
		case "direct":
			return [
				"1. Commit the files with a clear message. The other changes stay uncommitted, so rebase with `--autostash` in the next step.",
				...hostedPushSteps(base),
			];
	}
}

export function buildTurnShipPrompt(ship: TurnShip): string {
	const out = [
		`${HEAD} ${ship.turn} (${ship.count} ${ship.count === 1 ? "file" : "files"}).`,
		"",
		"Commit only the files listed below, each in full, including deletions. Leave every other change in the working tree uncommitted. Do not amend, squash or rewrite existing commits. If a listed file has nothing left to commit, skip it. If the change cannot work without another file, say so in your reply instead of adding it.",
	];
	for (const r of ship.repos) {
		out.push(
			"",
			r.mount
				? `## Linked repository ${JSON.stringify(r.mount)} (~/workspace/linked/${r.mount})`
				: "## Current repository",
			`Action: ${r.mode} ${JSON.stringify(r.base)}${r.pull ? ` ${r.mode === "update" ? "" : "after "}#${r.pull}` : ""}`,
			"Files:",
			...r.paths.map((p) => `- ${JSON.stringify(p)}`),
			"Steps:",
			...(r.mode === "direct"
				? steps(r)
				: steps(r).map((s, i) => `${i + 1}. ${s}`)),
		);
	}
	out.push(
		"",
		"Reply with the pull request URL or the commits you made, and the checks you ran with their result.",
	);
	if (ship.note) out.push("", NOTE, ship.note);
	return out.join("\n");
}

const HEAD_RE = new RegExp(
	`^${HEAD} ([A-Za-z0-9_-]{1,128}) \\((\\d+) files?\\)\\.$`,
);
const REPO_RE =
	/^## (?:Current repository|Linked repository ("(?:[^"\\]|\\.)*") \(.*\))$/;
const ACTION_RE = /^Action: (\w+) ("(?:[^"\\]|\\.)*")(?: (?:after )?#(\d+))?$/;
const FILE_RE = /^- ("(?:[^"\\]|\\.)*")$/;

function unquote(s: string): string | undefined {
	try {
		const v: unknown = JSON.parse(s);
		return typeof v === "string" ? v : undefined;
	} catch {
		return undefined;
	}
}

/** 不是交付消息、或格式对不上时返回 null。 */
export function parseTurnShip(text: string): TurnShip | null {
	if (!text.startsWith(HEAD)) return null;
	const at = text.indexOf(`\n\n${NOTE}\n`);
	const lines = (at < 0 ? text : text.slice(0, at)).split("\n");
	const head = HEAD_RE.exec(lines[0] ?? "");
	if (!head?.[1]) return null;
	const repos: ShipRepo[] = [];
	for (const line of lines.slice(1)) {
		const repo = REPO_RE.exec(line);
		if (repo) {
			repos.push({
				...(repo[1] ? { mount: unquote(repo[1]) } : {}),
				mode: "commit",
				base: "",
				paths: [],
			});
			continue;
		}
		const cur = repos.at(-1);
		if (!cur) continue;
		const action = ACTION_RE.exec(line);
		const mode = MODES.find((m) => m === action?.[1]);
		if (action?.[2] && mode) {
			cur.mode = mode;
			cur.base = unquote(action[2]) ?? "";
			if (action[3]) cur.pull = Number(action[3]);
			continue;
		}
		const path = FILE_RE.exec(line)?.[1];
		const p = path && unquote(path);
		if (p) cur.paths.push(p);
	}
	if (repos.length === 0) return null;
	const note = at < 0 ? "" : text.slice(at + NOTE.length + 3).trim();
	return {
		turn: head[1],
		count: Number(head[2]),
		repos,
		...(note ? { note } : {}),
	};
}

/** 动作加去向，按钮和气泡用同一句。 */
export function shipAction(
	mode: ShipMode,
	base: string,
	pull: number | undefined,
	t: TFunction,
): string {
	return mode === "update" && pull === undefined
		? t("turnShip.mode.updateAny")
		: t(`turnShip.mode.${mode}`, { base, number: pull });
}

/** 交付消息在对话里显示的样子；不是交付消息时为 null。 */
export function shipText(text: string, t: TFunction): string | null {
	const ship = parseTurnShip(text);
	if (!ship) return null;
	const many = ship.repos.length > 1;
	const lines = ship.repos.map((r) => {
		const action = shipAction(
			r.mode,
			r.base,
			r.mode === "update" ? r.pull : undefined,
			t,
		);
		return many
			? `${r.mount ?? t("turnCard.mainRepo")}${t("turnUndo.colon")}${action}`
			: action;
	});
	const sent = t("turnShip.sent", { count: ship.count });
	return [
		many ? sent : `${sent}${t("turnUndo.colon")}${lines[0]}`,
		...(many ? lines : []),
		...(ship.note ? [ship.note] : []),
	].join("\n");
}
