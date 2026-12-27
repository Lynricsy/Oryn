/**
 * 交付面板：选这一轮改的哪些文件、看清去向，确认后才发给 agent（`lib/turn-ship.ts`）。
 *
 * 提交和推送由 agent 做，这里不动工作区。默认只勾这一轮的文件；会带上更早改动的标在文件上。
 * 开着的时候 agent 又动起来就锁住，停下后要刷新过才能确认，不拿旧清单去交付。
 */
import { useQueries } from "@tanstack/react-query";
import { type ReactNode, useEffect, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { actOnReview } from "../../api/review-queries";
import { confirmAction } from "../../lib/confirm";
import { uncheckedBy } from "../../lib/review";
import {
	buildTurnShipPrompt,
	type ShipMode,
	type ShipRepo,
	shipAction,
} from "../../lib/turn-ship";
import { sendGeneratedPrompt } from "../../state/actions";
import { indexStore, useThread } from "../../state/stores";
import { type RunReviewSel, uiStore } from "../../state/ui";
import { sessionCwdBefore } from "../embeds/atoms";
import { useOrbOf } from "../thread/ThreadHeader";
import { Icon, type IconName } from "../ui/icons";
import {
	Button,
	Checkbox,
	EmptyState,
	ErrorText,
	IconButton,
	Menu,
	TextArea,
} from "../ui/primitives";
import { LoadError, Skeleton } from "../ui/QueryState";
import { Segmented } from "../ui/Segmented";
import { type GitTarget, getGitDiff, getGitStatus } from "./git";
import { FileCells, Preview } from "./TurnChangesCard";
import { useTurns } from "./TurnUndo";
import { type CardFile, snapshotFiles } from "./turn-card";
import {
	type ShipTarget,
	shipModes,
	shippedPaths,
	useShipBusy,
	useShipTargets,
	useTurnShip,
} from "./turn-ship";
import { useTurnSnapshot } from "./turn-snapshot";
import {
	fileKey,
	turnRun,
	undonePaths,
	undosOf,
	useTurnList,
} from "./turn-undo";

type Scope = "turn" | "all";

const MODE_ICON: Record<ShipMode, IconName> = {
	pr: "pullRequest",
	update: "pullRequest",
	push: "upload",
	direct: "upload",
	commit: "commit",
};

/** 每个仓库现在在哪个分支、还有多少提交会跟着走。 */
interface RepoFacts {
	branch?: string;
	base?: string;
	ahead: number;
	beyond: number;
}

export function ShipPanel({
	threadId,
	review,
}: {
	threadId: string;
	review: RunReviewSel;
}): ReactNode {
	const { t } = useTranslation();
	const turnId = review.ship as string;
	const orb = useOrbOf(threadId);
	const busy = useShipBusy(threadId);
	const targets = useShipTargets(threadId);
	const list = useTurnList(threadId, false).data;
	const git = list?.turns.find((x) => x.turn === turnId);
	const snapshot = useTurnSnapshot(threadId, turnId, git?.repos);
	const ship = useTurnShip(threadId, turnId, { wake: true });
	const [scope, setScope] = useState<Scope>("turn");
	const [choice, setChoice] = useState<Record<string, boolean>>({});
	const [open, setOpen] = useState<readonly string[]>([]);
	const [modes, setModes] = useState<Record<string, ShipMode>>({});
	const [note, setNote] = useState("");
	const [sending, setSending] = useState(false);
	const [error, setError] = useState<unknown>(null);
	const [stale, setStale] = useState(false);
	useEffect(() => {
		if (busy && !sending) setStale(true);
	}, [busy, sending]);

	const turnFiles = useTurnFiles(threadId, turnId, snapshot.repos);
	const gone = undonePaths(undosOf(list?.undos ?? [], turnId), turnId);
	const landed = shippedPaths(ship.data, targets);
	const mine = turnFiles.filter(
		(f) =>
			!gone.has(f.key) &&
			f.change &&
			!pathsOf(f).every((p) => landed.has(fileKey(f.repo?.mount, p))),
	);
	const all = useAllFiles(threadId, targets, scope === "all");
	const files = scope === "turn" ? mine : all.files;

	const flags = new Map<string, boolean>();
	const mixed = new Set<string | undefined>();
	const unsure = new Set<string | undefined>();
	const facts = new Map<string | undefined, RepoFacts>(all.facts);
	for (const r of ship.data?.repos ?? []) {
		if (r.mixed) mixed.add(r.mount);
		if (r.unsure) unsure.add(r.mount);
		facts.set(r.mount, {
			branch: r.branch,
			base: r.base?.name,
			ahead: r.ahead,
			beyond: r.beyond,
		});
		for (const f of r.files) flags.set(fileKey(r.mount, f.path), f.earlier);
	}
	// 主人这期间存过文件、或有别的线程在跑时，没有编辑记录的说不准是谁改的：默认不勾（与撤回清单一样）
	const doubtful = (f: CardFile) =>
		scope === "turn" && !f.known && mixed.has(f.repo?.mount);
	const earlier = (f: CardFile) =>
		scope === "turn" &&
		pathsOf(f).some((p) => flags.get(fileKey(f.repo?.mount, p)));
	const on = (f: CardFile) => choice[f.key] ?? !doubtful(f);
	const picked = files.filter(on);

	const groups = targets
		.map((target) => {
			const key = target.mount ?? "";
			const own = files.filter((f) => f.repo?.mount === target.mount);
			const options = shipModes(target);
			const mode = modes[key] ?? (options[0] as ShipMode);
			return { key, target, options, mode, files: own, picked: own.filter(on) };
		})
		.filter((g) => g.files.length > 0);
	const going = groups.filter((g) => g.picked.length > 0);
	const many = groups.length > 1;
	const early = picked.filter(earlier).length;
	const cannotTell =
		scope === "turn" && going.some((g) => unsure.has(g.target.mount));

	const close = () => uiStore.getState().closeTurnShip(threadId);
	const refresh = async () => {
		await Promise.all([ship.refetch(), all.refetch()]);
		snapshot.refresh();
		setStale(false);
	};
	const submit = async () => {
		const now = () => indexStore.getState().threads[threadId];
		const review = now()?.review;
		const missing = uncheckedBy(review);
		if (missing) {
			const only = going.length === 1 ? going[0] : undefined;
			const action = only
				? shipAction(only.mode, only.target.base, only.target.open?.number, t)
				: t("turnShip.title");
			const ok = await confirmAction({
				title: t(`crosscheck.ship.${missing}`, {
					count: review?.items ?? 0,
				}),
				action: t(`crosscheck.ship.${missing}Go`, { action }),
			});
			// 问着的时候查完退回去改了：面板已经锁上
			if (!ok || now()?.state === "working") return;
		}
		setSending(true);
		setError(null);
		try {
			const open = now()?.review;
			if (open?.state === "checking" || open?.state === "asking")
				await actOnReview(threadId, {
					action: open.reason === "rounds" ? "accept" : "skip",
				});
			await sendGeneratedPrompt(
				threadId,
				buildTurnShipPrompt({
					turn: turnId,
					count: picked.length,
					repos: going.map(
						(g): ShipRepo => ({
							mount: g.target.mount,
							mode: g.mode,
							base: g.target.base,
							...(g.mode === "update" || g.mode === "pr"
								? {
										pull: (g.mode === "update"
											? g.target.open
											: g.target.pulls[0]
										)?.number,
									}
								: {}),
							paths: g.picked.flatMap(pathsOf),
						}),
					),
					note: note.trim() || undefined,
				}),
			);
			close();
		} catch (e) {
			setError(e);
			setSending(false);
		}
	};
	const pick = (list: readonly CardFile[], v: boolean) =>
		setChoice((c) => ({
			...c,
			...Object.fromEntries(list.map((f) => [f.key, v])),
		}));

	const loading =
		scope === "turn"
			? ship.isLoading || snapshot.status === "loading"
			: all.loading;
	const failed = scope === "turn" ? (ship.isError ? ship : null) : all.failed;
	const locked = busy || stale || sending;
	return (
		<div className="flex h-full min-h-0 flex-col" data-ship-panel="">
			<div className="flex min-h-9 shrink-0 items-center gap-1.5 border-border border-b px-2 py-1">
				<IconButton
					icon="back"
					label={t("common.cancel")}
					disabled={sending}
					onClick={close}
				/>
				<span className="font-medium text-sm">{t("turnShip.title")}</span>
				<span className="text-muted text-xs tabular-nums">
					{t("turnShip.picked", { count: picked.length, total: files.length })}
				</span>
			</div>
			{busy && !sending ? (
				<Locked icon="refresh" text={t("turnShip.busy")} />
			) : (
				stale && (
					<Locked icon="alert" text={t("turnShip.stale")}>
						<Button size="sm" onClick={() => void refresh()}>
							{t("turnShip.refresh")}
						</Button>
					</Locked>
				)
			)}
			<div
				className="@container min-h-0 flex-1 overflow-y-auto px-2 pt-2 pb-4"
				data-ship-files=""
			>
				<div className="mb-1.5 px-0.5">
					<Segmented<Scope>
						label={t("turnShip.scope")}
						value={scope}
						options={["turn", "all"]}
						attr="data-ship-scope"
						text={(v) => (
							<>
								{t(`turnShip.scopes.${v}`)}
								{v === scope && !loading && (
									<span className="text-faint tabular-nums">
										{files.length}
									</span>
								)}
							</>
						)}
						onChange={setScope}
					/>
				</div>
				{failed ? (
					<div className="p-1">
						<LoadError query={failed} />
					</div>
				) : loading ? (
					<div className="p-1" aria-busy="true">
						<Skeleton variant="rows" count={4} />
					</div>
				) : files.length === 0 ? (
					<div className="p-6">
						<EmptyState
							icon="check"
							title={t(
								scope === "turn" && landed.size > 0
									? "turnShip.landed"
									: "turnShip.none",
							)}
						/>
					</div>
				) : (
					groups.map((g) => (
						<section key={g.key} className="pb-1.5">
							{many && (
								// biome-ignore lint/a11y/noLabelWithoutControl: 控件为 Checkbox 组件（内含原生 input）
								<label className="flex min-h-8 cursor-pointer items-center gap-2 px-2 text-sm @max-md:min-h-9">
									<Checkbox
										checked={g.picked.length === g.files.length}
										indeterminate={
											g.picked.length > 0 && g.picked.length < g.files.length
										}
										disabled={locked}
										onChange={(e) => pick(g.files, e.currentTarget.checked)}
									/>
									<span className="min-w-0 flex-1 truncate font-medium">
										{g.target.name}
									</span>
									<span className="text-faint text-xs tabular-nums">
										{`${g.picked.length} / ${g.files.length}`}
									</span>
								</label>
							)}
							{g.files.map((f) => (
								<FileRow
									key={f.key}
									file={f}
									checked={on(f)}
									disabled={locked}
									open={open.includes(f.key)}
									tags={[
										...(earlier(f)
											? [{ text: t("turnShip.earlier"), warn: true }]
											: []),
										...(doubtful(f)
											? [{ text: t("turnUndo.group.mixed"), warn: true }]
											: scope === "turn" && !f.known
												? [{ text: t("turnUndo.unsure"), warn: false }]
												: []),
									]}
									onCheck={(v) => pick([f], v)}
									onToggle={() =>
										setOpen((o) =>
											o.includes(f.key)
												? o.filter((k) => k !== f.key)
												: [...o, f.key],
										)
									}
								>
									<Preview
										file={f}
										threadId={threadId}
										turn={scope === "turn" ? turnId : "all"}
										snapshot={
											scope === "turn"
												? snapshot
												: {
														load: (repo, file, signal, context) =>
															getGitDiff(
																{
																	orbId: orb?.id as string,
																	threadId,
																	mount: repo.mount,
																	scope: { scope: "uncommitted" },
																},
																file,
																false,
																signal,
																context,
															),
													}
										}
									/>
								</FileRow>
							))}
						</section>
					))
				)}
			</div>
			<div className="flex shrink-0 flex-col gap-2 border-border border-t px-3 py-2.5 pb-[max(0.625rem,env(safe-area-inset-bottom))]">
				{going
					.filter((g) => g.mode === "direct")
					.map((g) => (
						<div
							key={g.key}
							role="note"
							data-ship-direct={g.key}
							className="flex min-h-10 items-center gap-2 rounded-md border border-warn/40 bg-warn/10 py-1 pr-1.5 pl-3 text-sm"
						>
							<Icon
								name="alert"
								size={15}
								className="shrink-0 text-warn"
								aria-hidden
							/>
							<span className="min-w-0 flex-1 font-medium">
								{t(many ? "turnShip.directRepo" : "turnShip.direct", {
									repo: g.target.name,
									base: g.target.base,
								})}
							</span>
							<ModeMenu
								target={g.target}
								mode={g.mode}
								options={g.options}
								disabled={locked}
								onChange={(m) => setModes((c) => ({ ...c, [g.key]: m }))}
							/>
						</div>
					))}
				{early > 0 && (
					<Line icon="history">
						{t("turnShip.earlierNote", { count: early })}
					</Line>
				)}
				{cannotTell && <Line icon="info">{t("turnShip.unsure")}</Line>}
				{going.map((g) => {
					const f = facts.get(g.target.mount);
					// 开 PR、直推看比基线多出的；只推分支看没推送过的
					const more =
						g.mode === "commit"
							? 0
							: g.mode === "pr" || g.mode === "direct"
								? (f?.beyond ?? 0)
								: (f?.ahead ?? 0);
					return more > 0 ? (
						<Line key={g.key} icon="commit">
							{t(many ? "turnShip.commitsRepo" : "turnShip.commits", {
								count: more,
								repo: g.target.name,
							})}
						</Line>
					) : null;
				})}
				{going
					.filter((g) => g.target.kind === "none")
					.map((g) => (
						<Line key={g.key} icon="info">
							{t(many ? "turnShip.noRemoteRepo" : "turnShip.noRemote", {
								repo: g.target.name,
							})}
						</Line>
					))}
				{going
					.filter((g) => g.mode !== "direct")
					.map((g) => (
						<Destination
							key={g.key}
							target={g.target}
							mode={g.mode}
							options={g.options}
							branch={facts.get(g.target.mount)?.branch}
							label={many ? g.target.name : undefined}
							disabled={locked}
							onChange={(m) => setModes((c) => ({ ...c, [g.key]: m }))}
						/>
					))}
				<TextArea
					mono={false}
					rows={1}
					value={note}
					disabled={sending}
					aria-label={t("turnShip.note")}
					placeholder={t("turnShip.note")}
					className="field-sizing-content max-h-28 min-h-9 resize-none text-sm"
					onChange={(e) => setNote(e.currentTarget.value)}
				/>
				<ErrorText error={error} />
				<div className="flex items-end justify-end gap-2">
					<Button disabled={sending} onClick={close}>
						{t("common.cancel")}
					</Button>
					<Button
						variant="primary"
						className={`min-w-0 ${going.length > 1 ? "h-auto! min-h-11 py-1.5" : ""}`}
						data-ship-submit=""
						icon={
							going.length === 1 && going[0]
								? MODE_ICON[going[0].mode]
								: undefined
						}
						busy={sending}
						disabled={going.length === 0 || locked || loading || !!failed}
						onClick={() => void submit()}
					>
						{going.length === 0 ? (
							t("turnShip.pickFirst")
						) : (
							<span className="flex min-w-0 flex-col text-left leading-5">
								{going.map((g) => (
									<span key={g.key} className="truncate">
										{going.length > 1 &&
											`${g.target.name}${t("turnUndo.colon")}`}
										{shipAction(
											g.mode,
											g.target.base,
											g.target.open?.number,
											t,
										)}
									</span>
								))}
							</span>
						)}
					</Button>
				</div>
			</div>
		</div>
	);
}

function pathsOf(f: CardFile): string[] {
	return f.change?.status === "renamed" && f.change.oldPath
		? [f.path, f.change.oldPath]
		: [f.path];
}

function useTurnFiles(
	threadId: string,
	turnId: string,
	repos: Parameters<typeof snapshotFiles>[0],
): CardFile[] {
	const turn = useTurns(threadId).find((x) => x.id === turnId);
	const entries = useThread(threadId, (s) => s.entries);
	const threadCwd = useThread(threadId, (s) => s.thread?.cwd);
	const cwd = sessionCwdBefore(entries, turnId) ?? threadCwd;
	const run = useMemo(
		() => (turn ? turnRun(turn, cwd) : { files: [], edits: 0, sig: "" }),
		[turn, cwd],
	);
	return snapshotFiles(repos, run, cwd);
}

/** 「全部改动」：各仓库里还没提交的。 */
function useAllFiles(
	threadId: string,
	targets: readonly ShipTarget[],
	enabled: boolean,
) {
	const orbId = useOrbOf(threadId)?.id;
	const queries = useQueries({
		queries: targets.map(({ mount }) => ({
			queryKey: ["ship-status", orbId, threadId, mount ?? ""],
			queryFn: ({ signal }: { signal: AbortSignal }) => {
				const target: GitTarget = {
					orbId: orbId as string,
					threadId,
					mount,
					scope: { scope: "uncommitted" },
				};
				return getGitStatus(target, false, signal);
			},
			enabled: enabled && orbId !== undefined,
			staleTime: 0,
			gcTime: 0,
			retry: false,
		})),
	});
	const files: CardFile[] = [];
	const facts: [string | undefined, RepoFacts][] = [];
	queries.forEach((q, i) => {
		const { mount, name } = targets[i] as ShipTarget;
		if (!q.data) return;
		facts.push([
			mount,
			{ branch: q.data.branch, base: q.data.base?.name, ahead: 0, beyond: 0 },
		]);
		const repo = {
			mount,
			label: name,
			files: q.data.files,
			truncated: q.data.truncated,
		};
		for (const change of q.data.files)
			files.push({
				key: fileKey(mount, change.path),
				repo,
				path: change.path,
				change,
				known: true,
			});
	});
	return {
		files,
		facts,
		loading: queries.some((q) => q.isLoading),
		failed: queries.find((q) => q.isError) ?? null,
		refetch: () =>
			enabled ? Promise.all(queries.map((q) => q.refetch())) : undefined,
	};
}

function Locked({
	icon,
	text,
	children,
}: {
	icon: IconName;
	text: string;
	children?: ReactNode;
}): ReactNode {
	return (
		<div
			role="status"
			data-ship-locked=""
			className="flex min-h-10 shrink-0 items-center gap-2 border-border border-b bg-inset px-3 text-sm"
		>
			<Icon name={icon} size={14} className="shrink-0 text-faint" aria-hidden />
			<span className="min-w-0 flex-1">{text}</span>
			{children}
		</div>
	);
}

function Line({
	icon,
	children,
}: {
	icon: IconName;
	children: ReactNode;
}): ReactNode {
	return (
		<p className="m-0 flex items-start gap-2 px-0.5 text-muted text-xs leading-5">
			<Icon name={icon} size={14} className="mt-[3px] shrink-0" aria-hidden />
			<span className="min-w-0">{children}</span>
		</p>
	);
}

/** 勾选与看代码是两件事：左边勾，其余整行点开看改动。 */
function FileRow({
	file,
	checked,
	disabled,
	open,
	tags,
	onCheck,
	onToggle,
	children,
}: {
	file: CardFile;
	checked: boolean;
	disabled: boolean;
	open: boolean;
	/** 说明这个文件要当心什么；`warn` 是会影响交付内容的 */
	tags: readonly { text: string; warn: boolean }[];
	onCheck(v: boolean): void;
	onToggle(): void;
	children: ReactNode;
}): ReactNode {
	return (
		<div data-ship-file={file.path}>
			<div className="flex min-h-8 items-stretch rounded-sm transition-colors duration-150 hover:bg-hover @max-md:min-h-9">
				{/* biome-ignore lint/a11y/noLabelWithoutControl: 控件为 Checkbox 组件（内含原生 input） */}
				<label className="grid w-8 shrink-0 cursor-pointer place-items-center">
					<Checkbox
						checked={checked}
						disabled={disabled}
						aria-label={file.path}
						onChange={(e) => onCheck(e.currentTarget.checked)}
					/>
				</label>
				<button
					type="button"
					aria-expanded={open}
					title={file.path}
					className={`group/file flex min-w-0 flex-1 flex-col justify-center pr-1.5 text-left text-sm ${tags.length > 0 ? "py-1.5" : ""} ${checked ? "" : "opacity-60"}`}
					onClick={onToggle}
				>
					<span className="flex w-full min-w-0 items-center gap-2">
						<FileCells file={{ ...file, repo: undefined }} />
					</span>
					{tags.length > 0 && (
						<span className="flex gap-2 pl-6 text-xs leading-4">
							{tags.map((x) => (
								<span
									key={x.text}
									className={x.warn ? "text-warn" : "text-muted"}
								>
									{x.text}
								</span>
							))}
						</span>
					)}
				</button>
			</div>
			{open && children}
		</div>
	);
}

/** 从哪个分支到哪里；换种方式的菜单收在后面，动作写在确认按钮上。 */
function Destination({
	target,
	mode,
	options,
	branch,
	label,
	disabled,
	onChange,
}: {
	target: ShipTarget;
	mode: ShipMode;
	options: readonly ShipMode[];
	branch?: string;
	label?: string;
	disabled: boolean;
	onChange(mode: ShipMode): void;
}): ReactNode {
	const { t } = useTranslation();
	const code = (text: string) => (
		<code className="min-w-0 truncate rounded-xs bg-inset px-1.5 py-0.5 text-xs">
			{text}
		</code>
	);
	const from = branch && branch !== target.base ? branch : undefined;
	return (
		<div
			className="flex min-h-8 min-w-0 items-center gap-1.5 text-sm"
			data-ship-target={target.mount ?? ""}
		>
			{label && (
				<span className="mr-1 min-w-0 max-w-[35%] shrink-0 truncate font-medium">
					{label}
				</span>
			)}
			{mode === "commit"
				? branch && code(branch)
				: code(from ?? t("turnShip.newBranch"))}
			{(mode === "pr" || mode === "update") && (
				<>
					<Icon
						name="chevronRight"
						size={11}
						className="shrink-0 text-faint"
						aria-hidden
					/>
					{code(target.base)}
				</>
			)}
			<span className="flex-1" />
			<ModeMenu {...{ target, mode, options, disabled, onChange }} />
		</div>
	);
}

/** 换一种交付方式；只有一种时不出现。 */
function ModeMenu({
	target,
	mode,
	options,
	disabled,
	onChange,
}: {
	target: ShipTarget;
	mode: ShipMode;
	options: readonly ShipMode[];
	disabled: boolean;
	onChange(mode: ShipMode): void;
}): ReactNode {
	const { t } = useTranslation();
	if (options.length < 2) return null;
	return (
		<Menu
			side="top"
			trigger={(p) => (
				<IconButton
					{...p}
					icon="more"
					box="sm"
					disabled={disabled}
					label={t("turnShip.change")}
				/>
			)}
			items={options.map((m) => ({
				key: m,
				icon: MODE_ICON[m],
				label: shipAction(m, target.base, target.open?.number, t),
				checked: m === mode,
				onSelect: () => onChange(m),
			}))}
		/>
	);
}
