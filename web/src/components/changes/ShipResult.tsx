/**
 * 交付之后写回卡片的结果。带的文件和选的一致时只把按钮换成去向（PR 链接、分支名）；
 * 不一致、失败、查不出，或涉及多个仓库时才在卡片下面展开，而且只写不一样的文件。
 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { insertIntoComposer } from "../../state/composer-drafts";
import { uiStore } from "../../state/ui";
import { FileTypeIcon } from "../ui/FileTypeIcon";
import { Icon } from "../ui/icons";
import { Button, buttonClass, Spinner } from "../ui/primitives";
import {
	type ShipRepoResult,
	type ShipState,
	type ShipTarget,
	shipFailed,
	shipPull,
	useShipTargets,
} from "./turn-ship";

const ASK = {
	diff: "turnShip.fix",
	conflict: "turnShip.resolve",
} as { [K in ShipRepoResult["state"]]?: "turnShip.fix" | "turnShip.resolve" };

/** 到了要去的地方；直推冲突的还没有。 */
const arrived = (r: ShipRepoResult) =>
	!r.state.startsWith("not_") &&
	(r.state !== "conflict" || r.mode !== "direct");

/** 去向：有 PR 给链接，其余写推到了哪里。 */
function Landing({
	result,
	target,
	check = false,
	className = "",
}: {
	result: Pick<ShipRepoResult, "mode" | "base" | "pull">;
	target: ShipTarget | undefined;
	/** 没有 PR 链接时带个勾 */
	check?: boolean;
	className?: string;
}): ReactNode {
	const { t } = useTranslation();
	const pull = shipPull(result, target);
	if (pull)
		return (
			<a
				href={pull.url}
				target="_blank"
				rel="noreferrer"
				data-ship-pull=""
				className={className}
			>
				<Icon name="pullRequest" size={14} aria-hidden />
				{`PR #${pull.number}`}
			</a>
		);
	return (
		<span className="inline-flex items-center gap-1.5 text-muted text-xs">
			{check && <Icon name="check" size={13} className="text-ok" aria-hidden />}
			{result.mode === "commit"
				? t("turnShip.done.commit")
				: result.mode === "direct"
					? t("turnShip.done.direct", { base: result.base })
					: t("turnShip.done.push")}
		</span>
	);
}

/** 卡片按钮位置上的状态：交付中、唯一去向，或失败后再来一次。 */
export function ShipStatus({
	threadId,
	state,
	wide = "",
}: {
	threadId: string;
	state: ShipState;
	wide?: string;
}): ReactNode {
	const { t } = useTranslation();
	const targets = useShipTargets(threadId);
	if (state.state !== "done") {
		return (
			<span
				role="status"
				className={`inline-flex h-7 items-center justify-center gap-1.5 px-2 text-muted text-xs ${wide}`}
			>
				<Spinner size={12} />
				{t(
					state.state === "running" ? "turnShip.running" : "turnShip.checking",
				)}
			</span>
		);
	}
	if (shipFailed(state))
		return (
			<Button
				size="sm"
				variant="primary"
				className={wide}
				onClick={() =>
					uiStore.getState().openTurnShip(threadId, state.sent.ship.turn)
				}
			>
				{t("turnShip.again")}
			</Button>
		);
	const [only, second] = state.repos;
	if (!only || second) return null;
	return (
		<Landing
			check
			result={only}
			target={targets.find((x) => x.mount === only.mount)}
			className={`${buttonClass("secondary", "sm")} ${wide}`}
		/>
	);
}

/** 需要主人留意的部分；一切如愿时不出现。 */
export function ShipResult({
	threadId,
	state,
}: {
	threadId: string;
	state: ShipState | null;
}): ReactNode {
	const { t } = useTranslation();
	const targets = useShipTargets(threadId);
	if (state?.state !== "done") return null;
	const { repos } = state;
	if (repos.length === 1 && repos[0]?.state === "ok") return null;
	return (
		<div data-ship-result="" role="status" className="mt-1.5 flex flex-col">
			{repos.map((r) => {
				const target = targets.find((x) => x.mount === r.mount);
				const tone =
					r.state === "ok"
						? (["check", "text-ok"] as const)
						: r.state.startsWith("not_")
							? (["close", "text-err"] as const)
							: r.state === "diff" || r.state === "conflict"
								? (["alert", "text-warn"] as const)
								: (["info", "text-faint"] as const);
				return (
					<div
						key={r.mount ?? ""}
						data-ship-state={r.state}
						className="border-border border-t pt-1.5 pb-1"
					>
						<div className="flex min-h-7 flex-wrap items-center gap-x-2 px-1.5 text-sm">
							<span className="grid w-4 shrink-0 place-items-center">
								<Icon
									name={tone[0]}
									size={14}
									className={tone[1]}
									aria-hidden
								/>
							</span>
							{repos.length > 1 && (
								<span className="font-medium">
									{r.mount ?? target?.name ?? t("turnCard.mainRepo")}
								</span>
							)}
							{(r.state !== "ok" || repos.length === 1) && (
								<span className="min-w-0">
									{t(`turnShip.state.${r.state}`, { base: r.base })}
								</span>
							)}
							{repos.length > 1 && arrived(r) && (
								<Landing
									result={r}
									target={target}
									className="inline-flex items-center gap-1.5 rounded-xs text-accent text-xs hover:underline"
								/>
							)}
							{r.state !== "ok" && !r.state.startsWith("not_") && (
								<Button
									size="sm"
									variant="ghost"
									className="ml-auto"
									onClick={() => insertIntoComposer(threadId, askText(r))}
								>
									{t(ASK[r.state] ?? "turnShip.askFiles")}
								</Button>
							)}
						</div>
						{r.extra.length + r.missing.length + r.conflicts.length > 0 && (
							<ul>
								{[
									...r.conflicts.map((p) => [p, "conflict"] as const),
									...r.extra.map((p) => [p, "extra"] as const),
									...r.missing.map((p) => [p, "missing"] as const),
								].map(([p, kind]) => (
									<li
										key={p}
										title={p}
										className="flex min-h-7 min-w-0 items-center gap-2 px-1.5 text-sm"
									>
										<span className="grid size-4 shrink-0 place-items-center">
											<FileTypeIcon name={p} size={16} />
										</span>
										<span className="min-w-0 truncate">{p}</span>
										<span className="shrink-0 text-warn text-xs">
											{t(`turnShip.${kind}`)}
										</span>
									</li>
								))}
							</ul>
						)}
					</div>
				);
			})}
		</div>
	);

	function askText(r: ShipRepoResult): string {
		const list = (paths: string[]) => paths.join(t("turnCard.listSep"));
		if (r.state === "conflict")
			return t("turnShip.resolveText", {
				base: r.base,
				files: list(r.conflicts),
			});
		return r.state === "unknown"
			? t("turnShip.askFilesText")
			: [
					r.extra.length > 0 &&
						t("turnShip.fixExtra", { files: list(r.extra) }),
					r.missing.length > 0 &&
						t("turnShip.fixMissing", { files: list(r.missing) }),
				]
					.filter(Boolean)
					.join(t("turnUndo.semicolon"));
	}
}
