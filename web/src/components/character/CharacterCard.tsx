/** 对话里制作角色的卡片：画的时候是进度，做好了在台面上看各种样子、换上。 */
import { type ReactNode, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import {
	type CharacterInfo,
	type CharacterJob,
	useCancelCharacterJob,
	useCharacterJob,
	useMadeCharacter,
	useWearCharacter,
} from "../../api/character-queries";
import type { Schemas } from "../../api/client";
import { formatCost } from "../../lib/format";
import { showToast } from "../../state/toasts";
import { Icon } from "../ui/icons";
import { Button } from "../ui/primitives";
import { Segmented } from "../ui/Segmented";
import { VIEW_SHELL, VIEW_TITLE } from "../view/shell";
import { CharacterAvatar } from "./CharacterAvatar";
import { CharacterStage } from "./CharacterStage";
import type { Character, CharacterState, CharacterWork } from "./format";

const STATES = ["idle", "run", "wait", "err", "done"] as const;
/** 看「在做」时轮流演的几样，各演几秒。 */
const WORKS: readonly CharacterWork[] = [
	"read",
	"edit",
	"shell",
	"web",
	"think",
];
const WORK_MS = 5000;

export function CharacterCard({
	jobId,
	title,
}: {
	jobId: string;
	title: string;
}): ReactNode {
	const job = useCharacterJob(jobId).data;
	const made = useMadeCharacter(job?.characterId, job?.version).data;
	return (
		<div
			data-testid="character-card"
			data-state={job?.state}
			className={`${VIEW_SHELL} max-w-[26rem]`}
		>
			{made && job ? (
				<Made title={title} job={job} {...made} />
			) : (
				<>
					<h3 className={VIEW_TITLE}>{title}</h3>
					{job?.picture && <Draft key={job.picture} src={job.picture} />}
					{job && <Progress job={job} />}
				</>
			)}
		</div>
	);
}

/** 正在照着画的那张：选中的草稿，或改之前的样子。停了、清掉后取不到就不显示。 */
function Draft({ src }: { src: string }): ReactNode {
	const { t } = useTranslation();
	const [gone, setGone] = useState(false);
	if (gone) return null;
	return (
		<div
			className="ch-preview"
			data-theme={document.documentElement.dataset.theme}
		>
			<img
				src={src}
				alt={t("character.card.draft")}
				className="ch-preview-draft"
				onError={() => setGone(true)}
			/>
		</div>
	);
}

function Progress({ job }: { job: CharacterJob }): ReactNode {
	const { t } = useTranslation();
	const cancel = useCancelCharacterJob();
	const ended = job.state === "failed" || job.state === "cancelled";
	const text =
		job.state === "making"
			? job.waiting
				? t("character.card.waiting")
				: t("character.card.making", { done: job.done, total: job.total })
			: job.state === "stuck"
				? t("character.card.stuck", { count: job.problems?.length ?? 0 })
				: job.state === "failed"
					? t("character.card.failed")
					: job.state === "cancelled"
						? t("character.card.cancelled")
						: t("character.card.checking");
	return (
		<>
			{!ended && (
				<div
					role="progressbar"
					aria-label={text}
					aria-valuenow={job.done}
					aria-valuemax={job.total}
					className="h-1.5 overflow-hidden rounded-full bg-inset"
				>
					<div
						className="h-full rounded-full bg-accent transition-[width] duration-500"
						style={{ width: `${(job.done / Math.max(1, job.total)) * 100}%` }}
					/>
				</div>
			)}
			<div className="flex min-h-7 items-center justify-between gap-3 text-muted text-xs">
				<span className="min-w-0 tabular-nums">
					{text}
					{ended && job.cost.pictures > 0 && <Spent cost={job.cost} after />}
				</span>
				{!ended && (
					<Button
						size="sm"
						variant="ghost"
						pending={cancel.isPending}
						onClick={() =>
							cancel.mutate(job.id, {
								onError: () =>
									showToast({
										text: t("character.changeFailed"),
										tone: "err",
									}),
							})
						}
					>
						{t("character.card.stop")}
					</Button>
				)}
			</div>
		</>
	);
}

/** 实际花了多少：按标价算的合计，没有标价、不知道收没收费的另外说，不当成 0。 */
function Spent({
	cost,
	after = false,
}: {
	cost: Schemas["CharacterCost"];
	/** 接在一句话后面 */
	after?: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const parts = [
		...(cost.usd > 0
			? [t("character.card.cost", { usd: formatCost(cost.usd) })]
			: []),
		...(cost.unpriced
			? [t("character.card.unpriced", { count: cost.unpriced })]
			: []),
		...(cost.unknown
			? [t("character.card.unknown", { count: cost.unknown })]
			: []),
	];
	return (
		<span data-testid="character-cost">
			{after && parts.length > 0 && " · "}
			{parts.join(" · ")}
		</span>
	);
}

function Made({
	title,
	job,
	character,
	pack,
}: {
	title: string;
	job: CharacterJob;
	character: CharacterInfo;
	pack: Character;
}): ReactNode {
	const { t } = useTranslation();
	const [state, setState] = useState<(typeof STATES)[number]>("idle");
	const [night, setNight] = useState(
		() => document.documentElement.dataset.theme === "dark",
	);
	const [work, setWork] = useState(0);
	useEffect(() => {
		if (state !== "run") return;
		const timer = setInterval(() => setWork((n) => n + 1), WORK_MS);
		return () => clearInterval(timer);
	}, [state]);
	return (
		<>
			<div className="flex min-w-0 items-center justify-between gap-3">
				<h3 className={`${VIEW_TITLE} truncate`}>{title}</h3>
				<button
					type="button"
					aria-pressed={night}
					aria-label={t("character.card.night")}
					title={t("character.card.night")}
					onClick={() => setNight(!night)}
					className="-my-1 grid size-7 shrink-0 place-items-center rounded-full text-muted hover:bg-hover hover:text-fg"
				>
					<Icon name={night ? "sun" : "moon"} size={15} aria-hidden />
				</button>
			</div>
			<div data-theme={night ? "dark" : "light"} className="ch-preview">
				<div className="ch-preview-figure">
					<CharacterStage
						character={pack}
						state={state satisfies CharacterState}
						action={WORKS[work % WORKS.length]}
						poke
					/>
				</div>
				<div className="ch-preview-faces">
					<CharacterAvatar character={pack} size={40} />
					<CharacterAvatar character={pack} size={24} />
				</div>
			</div>
			<Segmented
				label={t("character.card.states")}
				value={state}
				options={STATES}
				attr="data-character-state"
				text={(s) => t(`character.card.state.${s}`)}
				onChange={setState}
			/>
			<div className="flex min-h-7 items-center justify-between gap-3">
				<span className="min-w-0 text-muted text-xs tabular-nums">
					<Spent cost={job.cost} />
				</span>
				<Wear job={job} character={character} />
			</div>
		</>
	);
}

function Wear({
	job,
	character,
}: {
	job: CharacterJob;
	character: CharacterInfo;
}): ReactNode {
	const { t } = useTranslation();
	const wear = useWearCharacter(job.botId);
	const { version } = job;
	if (version === undefined) return null;
	if (character.deletedAt !== undefined)
		return (
			<span className="text-muted text-xs">{t("character.card.deleted")}</span>
		);
	if (character.wornBy.includes(job.botId) && character.version === version)
		return (
			<span className="inline-flex items-center gap-1 text-muted text-xs">
				<Icon name="check" size={13} aria-hidden />
				{t("character.card.worn")}
			</span>
		);
	const failed = () =>
		showToast({ text: t("character.changeFailed"), tone: "err" });
	return (
		<Button
			size="sm"
			variant="primary"
			pending={wear.isPending}
			onClick={() => {
				// 换上之后这个按钮就卸下了，挂在 mutate 上的回调不会再触发，所以等 Promise
				wear.mutateAsync({ character, version }).then(
					(undo) =>
						showToast({
							id: `character-${character.id}`,
							text: t("character.card.changed"),
							action: {
								label: t("character.undo"),
								run: () => void undo().catch(failed),
							},
						}),
					failed,
				);
			}}
		>
			{t("character.card.wear")}
		</Button>
	);
}
