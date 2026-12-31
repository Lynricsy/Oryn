/**
 * 交付一轮改动的数据：各仓库能怎么交付、这一轮交付过没有、做完核对的结果。
 *
 * 交付过没有看对话里的交付消息（`lib/turn-ship.ts`）；带了哪些文件由环境比对那一轮首尾的提交得出，
 * agent 合并、变基过时分不清，照实写「查不出」，不当成一致。
 */
import {
	type UseQueryResult,
	useQuery,
	useQueryClient,
} from "@tanstack/react-query";
import { useEffect } from "react";
import type { Entry, Orb, Schemas } from "../../api/client";
import { useProjects } from "../../api/queries";
import { parseAttachmentBlock } from "../../lib/attachments";
import { parseDraftEditsBlock } from "../../lib/draft-edits";
import {
	parseTurnShip,
	type ShipMode,
	type ShipRepo,
	type TurnShip,
} from "../../lib/turn-ship";
import { useIndex, useThread } from "../../state/stores";
import { activeBranch } from "../../state/transcript";
import { isRecord } from "../../tool-render/util";
import { plainTextOfContent } from "../thread/rewind-model";
import { useOrbOf } from "../thread/ThreadHeader";
import {
	type GitTurn,
	type GitTurnShip,
	type GitTurnShipped,
	getTurnShip,
	getTurnShipped,
} from "./git";
import { canUndo, fileKey, useOrbBusy } from "./turn-undo";

type ThreadPull = Schemas["ThreadPull"];

/** 环境能不能说出交付会带什么；冻结的环境不带特性列表，当作可以。 */
export function canShip(orb: Orb | undefined): boolean {
	return canUndo(orb) && (orb?.features?.includes("turn-ship") ?? true);
}

export interface ShipTarget {
	mount?: string;
	/** 没有所属项目时为空 */
	name: string;
	/** `none`：没连 GitHub，只能提交 */
	kind: "hosted" | "github" | "none";
	base: string;
	/** 这个仓库的 PR，新到旧 */
	pulls: ThreadPull[];
	/** 已经打开的 PR：新的提交推给它 */
	open?: ThreadPull;
}

/** 线程的各仓库分别怎么交付。 */
export function useShipTargets(threadId: string): ShipTarget[] {
	const thread = useIndex((s) => s.threads[threadId]);
	const projects = useProjects().data?.projects ?? [];
	const linked = thread?.linkedRepos ?? [];
	const names = linked.map((r) => r.repo?.toLowerCase());
	const pulls = (repo: string | undefined | null) =>
		(thread?.pulls ?? [])
			.filter((p) =>
				repo === null
					? !names.includes(p.repo.toLowerCase())
					: p.repo.toLowerCase() === repo?.toLowerCase(),
			)
			.sort((a, b) => b.number - a.number);
	const target = (
		projectId: string | null | undefined,
		repo: string | undefined | null,
		mount?: string,
		base?: string,
	): ShipTarget => {
		const p = projects.find((x) => x.id === projectId);
		const own = pulls(repo);
		return {
			mount,
			name: mount ?? p?.name ?? "",
			kind: p?.hosted ? "hosted" : p?.github?.bound ? "github" : "none",
			base: base || p?.baseBranch || "main",
			pulls: own,
			open: own.find((x) => x.state === "open"),
		};
	};
	return [
		target(thread?.projectId, null),
		...linked.map((r) =>
			target(r.projectId, r.repo, r.mountName, r.baseBranch),
		),
	];
}

/** 能选的几种去向，第一个是默认。 */
export function shipModes(target: ShipTarget): ShipMode[] {
	if (target.kind === "hosted") return ["direct", "commit"];
	if (target.kind === "none") return ["commit"];
	return [target.open ? "update" : "pr", "push", "commit"];
}

/** `wake`：打开面板时允许叫醒环境；卡片上只在环境醒着时问。 */
export function useTurnShip(
	threadId: string,
	turn: string | undefined,
	{ wake = false, enabled = true } = {},
): UseQueryResult<GitTurnShip> {
	const orb = useOrbOf(threadId);
	const orbId = orb?.id;
	const bases = useShipTargets(threadId).map(({ mount, base }) => ({
		mount,
		base,
	}));
	return useQuery({
		queryKey: ["turn-ship", orbId, threadId, turn, bases],
		queryFn: ({ signal }) =>
			getTurnShip(
				{ orbId: orbId as string, threadId },
				turn as string,
				bases,
				signal,
			),
		enabled:
			enabled &&
			turn !== undefined &&
			canShip(orb) &&
			(wake || orb?.state === "ready"),
		staleTime: 10_000,
		// 打开面板总要重新看一遍
		refetchOnMount: wake ? "always" : true,
		retry: false,
	});
}

/** 一次交付：发出去的消息，与它那一轮。 */
export interface SentShip {
	entryId: string;
	ship: TurnShip;
	/** 后面没有别的用户消息了：agent 还在跑的话跑的就是它 */
	last: boolean;
}

const sentCache = new WeakMap<
	readonly Entry[],
	{ leaf: string | undefined; ships: Map<string, SentShip> }
>();

/** 当前对话分支里交付过的轮次；同一轮交付过几次时取最后一次。 */
export function sentShips(
	entries: readonly Entry[],
	leaf: string | undefined,
): ReadonlyMap<string, SentShip> {
	const hit = sentCache.get(entries);
	if (hit && hit.leaf === leaf) return hit.ships;
	const ships = new Map<string, SentShip>();
	let last: SentShip | undefined;
	for (const e of activeBranch(entries, leaf).flat()) {
		const m = e.type === "message" ? e.payload.message : undefined;
		if (!isRecord(m) || m.role !== "user") continue;
		if (last) last.last = false;
		const ship = parseTurnShip(messageText(m.content));
		last = ship ? { entryId: e.entryId, ship, last: true } : undefined;
		if (last) ships.set(last.ship.turn, last);
	}
	sentCache.set(entries, { leaf, ships });
	return ships;
}

function messageText(content: unknown): string {
	const { text } = parseAttachmentBlock(plainTextOfContent(content));
	return parseDraftEditsBlock(text).text;
}

export interface ShipRepoResult extends ShipRepo {
	state:
		| "ok"
		| "diff"
		| "conflict"
		| "not_pushed"
		| "not_committed"
		| "unknown";
	/** 没选却提交了的 */
	extra: string[];
	/** 选了却没提交完的 */
	missing: string[];
	/** 和基线冲突的 */
	conflicts: string[];
}

/** 交付对应的 PR。开 PR 的只认发出之后才有的，还没登记到时不拿旧的充数。 */
export function shipPull(
	{ mode, pull }: Pick<ShipRepo, "mode" | "pull">,
	target: ShipTarget | undefined,
): ThreadPull | undefined {
	return target?.pulls.find((p) =>
		mode === "update"
			? p.number === pull
			: mode === "pr" && p.number > (pull ?? 0),
	);
}

/**
 * 对一个仓库的核对。环境说不清时宁可写「查不出」。
 * 直推要看提交进没进基线：推到别的分支不算。PR 已经合并或关闭的不再提冲突。
 */
export function checkShipped(
	repo: ShipRepo,
	shipped: GitTurnShipped,
	target?: ShipTarget,
): ShipRepoResult {
	const r = shipped.repos.find((x) => x.mount === repo.mount);
	const none = { ...repo, extra: [], missing: [], conflicts: [] };
	if (!r?.known) return { ...none, state: "unknown" };
	const left = new Set(r.left);
	const missing = repo.paths.filter((p) => left.has(p));
	if (!r.moved && missing.length > 0)
		return { ...none, state: "not_committed" };
	const chosen = new Set(repo.paths);
	const extra = (r.committed ?? []).filter((p) => !chosen.has(p));
	const arrived =
		repo.mode === "commit" || (repo.mode === "direct" ? r.landed : r.pushed);
	const pr = repo.mode === "pr" || repo.mode === "update";
	if (
		r.conflicts &&
		(!arrived || (pr && (shipPull(repo, target)?.state ?? "open") === "open"))
	)
		return { ...none, conflicts: r.conflicts, state: "conflict" };
	if (!arrived) return { ...none, extra, missing, state: "not_pushed" };
	return {
		...none,
		extra,
		missing,
		state:
			extra.length + missing.length > 0
				? "diff"
				: r.moved && !r.committed
					? "unknown"
					: "ok",
	};
}

export type ShipState =
	| { state: "running"; sent: SentShip }
	/** 结果还没读到，或环境没醒着读不到 */
	| { state: "checking"; sent: SentShip }
	| { state: "done"; sent: SentShip; repos: ShipRepoResult[] };

/** 收拍比回合结束晚一点；过了这么多次还没好就不等了。 */
const MAX_POLLS = 12;

/** 这一轮交付到哪一步了；没交付过时为 null。 */
export function useShipState(
	threadId: string,
	turn: string | undefined,
): ShipState | null {
	const orb = useOrbOf(threadId);
	const orbId = orb?.id;
	const running = useThread(threadId, (s) => s.running);
	const sent = useThread(threadId, (s) =>
		turn ? sentShips(s.entries, s.leafEntryId).get(turn) : undefined,
	);
	const busy = sent?.last === true && running;
	const targets = useShipTargets(threadId);
	const client = useQueryClient();
	const queryKey = ["turn-shipped", orbId, threadId, sent?.entryId];
	const q = useQuery({
		queryKey,
		queryFn: ({ signal }) =>
			getTurnShipped(
				{ orbId: orbId as string, threadId },
				sent?.entryId as string,
				sent?.ship.repos ?? [],
				signal,
			),
		enabled:
			sent !== undefined && !busy && canShip(orb) && orb?.state === "ready",
		staleTime: Number.POSITIVE_INFINITY,
		refetchInterval: (query) =>
			query.state.dataUpdateCount < MAX_POLLS &&
			query.state.data !== undefined &&
			!settled(query.state.data)
				? 1500
				: false,
		retry: false,
	});
	const repos =
		sent && q.data
			? sent.ship.repos.map((r) =>
					checkShipped(
						r,
						q.data,
						targets.find((x) => x.mount === r.mount),
					),
				)
			: [];
	// 没交付成的，agent 之后可能又推上去了：每次停下重新核对
	const open = repos.some((r) => FAILED.has(r.state));
	const { refetch } = q;
	useEffect(() => {
		if (open && !running && orb?.state === "ready") void refetch();
	}, [open, running, orb?.state, refetch]);
	if (!sent) return null;
	if (busy) return { state: "running", sent };
	const polls = client.getQueryState(queryKey)?.dataUpdateCount ?? 0;
	if (!q.data || (!settled(q.data) && polls < MAX_POLLS))
		return { state: "checking", sent };
	return { state: "done", sent, repos };
}

function settled(d: GitTurnShipped): boolean {
	return d.repos.length > 0 && d.repos.every((r) => r.known);
}

const FAILED = new Set<ShipRepoResult["state"]>([
	"conflict",
	"not_pushed",
	"not_committed",
]);

/** 交付过、而且带的和选的一致（或只差说不清）的不用再交付；失败、没提交的可以再来一次。 */
export function shipFailed(state: ShipState | null): boolean {
	return (
		state?.state === "done" &&
		state.repos.some(
			(r) =>
				FAILED.has(r.state) && (r.state !== "conflict" || r.mode === "direct"),
		)
	);
}

/**
 * 不用再交付的路径，键见 `fileKey`：直推的要进基线，连了 GitHub 的推送过就算，没连的提交过就算。
 * 这一轮之后取消挂载的仓库交付不了，也不列。
 */
export function shippedPaths(
	ship: GitTurnShip | undefined,
	targets: readonly ShipTarget[],
): Set<string> {
	const out = new Set<string>();
	for (const r of ship?.repos ?? []) {
		const kind = targets.find((x) => x.mount === r.mount)?.kind;
		for (const { path, state } of r.files)
			if (
				kind === undefined ||
				state === "landed" ||
				(kind === "github" && state === "pushed") ||
				(kind === "none" && state !== "to_commit")
			)
				out.add(fileKey(r.mount, path));
	}
	return out;
}

/** 同一环境里有线程在跑，先不能交付。只是等主人定检查结果的不算：交付就是一种答复。 */
export const useShipBusy = (threadId: string): boolean =>
	useOrbBusy(
		threadId,
		(t) => t.state === "awaiting_input" && t.review?.state === "asking",
	);

/** 卡片上放不放「交付…」：线程属于某个项目，而且还有没交付的文件。环境没醒着时按有算，点开再看。 */
export function useShipOffer(
	threadId: string,
	turn: string | undefined,
	git: GitTurn | undefined,
	enabled: boolean,
): boolean {
	const orb = useOrbOf(threadId);
	const mounts = (git?.repos ?? []).filter((r) => r.files > 0);
	const targets = useShipTargets(threadId);
	const can =
		enabled &&
		turn !== undefined &&
		canShip(orb) &&
		mounts.some((r) =>
			targets.some((x) => x.mount === r.mount && x.name !== ""),
		);
	const ship = useTurnShip(threadId, turn, { enabled: can }).data;
	const shipped = shippedPaths(ship, targets);
	return (
		can &&
		(ship === undefined ||
			ship.repos.some((r) =>
				r.files.some((f) => !shipped.has(fileKey(r.mount, f.path))),
			))
	);
}
