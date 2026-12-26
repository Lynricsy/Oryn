/**
 * 「我的提问」：一个线程里主人的每一次提问，点一条跳过去（没加载的先加载）。手机上是底部抽屉。
 * 内容来自对话目录接口，不论加载了多少都是全的。
 */
import { useQuery } from "@tanstack/react-query";
import { type ReactNode, useLayoutEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { api, type Schemas, unwrap } from "../../api/client";
import { formatShortDateTime } from "../../lib/format";
import { Button, Dialog, ErrorText, Spinner } from "../ui/primitives";
import type { OutlineTurn } from "./turn-rail";

const FILTERS = {
	all: () => true,
	stopped: (x: OutlineTurn) => x.stopped !== undefined,
	edited: (x: OutlineTurn) => x.edited,
} as const;
type Filter = keyof typeof FILTERS;
const FILTER_KEYS = ["all", "stopped", "edited"] as const;

export function QuestionList({
	threadId,
	version,
	current,
	onPick,
	onClose,
}: {
	threadId: string;
	/** 哪一份转录的哪条分支：换了就重取 */
	version: string;
	/** 打开时正看到哪一问（序号） */
	current: number | null;
	onPick: (turn: OutlineTurn) => void;
	onClose: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const [filter, setFilter] = useState<Filter>("all");
	const query = useQuery({
		queryKey: ["thread-questions", threadId, version],
		queryFn: ({ signal }) =>
			unwrap<Schemas["ThreadOutline"]>(
				api.GET("/api/v1/threads/{id}/outline", {
					params: { path: { id: threadId } },
					signal,
				}),
			),
		gcTime: 0,
	});
	const turns = query.data?.turns;
	const shown = turns
		?.map((turn, i) => ({ turn, no: i + 1 }))
		.filter((x) => FILTERS[filter](x.turn));
	const at =
		current === null ? undefined : turns?.findLast((x) => x.seq <= current);
	const here = useRef<HTMLButtonElement>(null);
	const ready = turns !== undefined;
	useLayoutEffect(() => {
		if (!ready || !here.current) return;
		here.current.scrollIntoView?.({ block: "center" });
		here.current.focus({ preventScroll: true });
	}, [ready]);

	return (
		<Dialog
			open
			onClose={onClose}
			title={t("transcript.questions.title")}
			unsaved={false}
		>
			<div className="flex min-h-40 flex-col gap-2">
				<fieldset
					aria-label={t("transcript.questions.filter")}
					className="sticky -top-2 z-10 -mt-2 flex gap-1.5 bg-panel pt-2 pb-1"
				>
					{FILTER_KEYS.map((key) => (
						<button
							key={key}
							type="button"
							aria-pressed={filter === key}
							className={`tap h-7 rounded-full px-3 text-xs ${filter === key ? "bg-accent-soft font-semibold text-accent-ink" : "text-muted hover:bg-hover"}`}
							onClick={() => setFilter(key)}
						>
							{t(`transcript.questions.${key}`)}
						</button>
					))}
				</fieldset>
				{query.isError ? (
					<div className="flex flex-col items-start gap-2 py-4">
						<ErrorText error={query.error} />
						<Button onClick={() => void query.refetch()}>
							{t("artifacts.viewer.retry")}
						</Button>
					</div>
				) : !shown ? (
					<div className="flex justify-center py-8 text-muted">
						<Spinner />
					</div>
				) : shown.length === 0 ? (
					<p className="py-8 text-center text-muted text-sm">
						{t(`transcript.questions.empty.${filter}`)}
					</p>
				) : (
					<ol className="-mx-2 flex flex-col">
						{shown.map(({ turn, no }) => (
							<li key={turn.seq}>
								<button
									ref={turn === at ? here : undefined}
									type="button"
									aria-current={turn === at ? "location" : undefined}
									className={`grid min-h-13 w-full grid-cols-[2rem_1fr] items-baseline gap-x-2 rounded-lg px-2 py-2 text-left text-sm ${turn === at ? "bg-accent-soft" : "hover:bg-hover"}`}
									onClick={() => onPick(turn)}
								>
									<span className="text-right text-faint text-xs tabular-nums">
										{no}
									</span>
									<span className="line-clamp-2 min-w-0 break-words leading-snug">
										{turn.text || t("transcript.rail.noText")}
									</span>
									<span className="col-start-2 flex gap-2.5 text-faint text-xs">
										{turn.at !== undefined && formatShortDateTime(turn.at)}
										{turn.stopped && (
											<span className="text-err">
												{t("transcript.rail.stopped")}
											</span>
										)}
										{turn.edited && (
											<span>{t("transcript.questions.edited")}</span>
										)}
									</span>
								</button>
							</li>
						))}
					</ol>
				)}
			</div>
		</Dialog>
	);
}
