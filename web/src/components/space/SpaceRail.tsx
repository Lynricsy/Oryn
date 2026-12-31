/**
 * Space 页的侧栏：「现在」（等你的、在做、停下、走势）、「笔记」、「定时」三页，点一条线程在侧栏里打开（`WorkerLayer`）。
 * 骨架与 Bot、群聊的侧栏相同（`RailHost`、`RailTabs`），没有台面：协调者不是一个人物。
 */
import { type ReactNode, useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import type { Space } from "../../api/space-queries";
import { uiStore } from "../../state/ui";
import { WorkerLayer } from "../assistant/WorkerLayer";
import { ChromeTail } from "../layout/WindowControls";
import { useBeside } from "../rail/beside";
import { RailHost } from "../rail/RailLayer";
import { type RailTab, RailTabs } from "../rail/RailTabs";
import { RailCollapse } from "../rail/RailToggle";
import { SpaceNotes } from "./SpaceNotes";
import { SpaceSchedules } from "./SpaceSchedules";
import { SpaceNow } from "./SpaceThreads";
import type { SpaceWaiting } from "./space-waiting";

type TabId = "now" | "notes" | "schedule";

export function SpaceRail({
	space,
	waiting,
	cover = false,
	wide = false,
	onClose,
	onAnswer,
}: {
	space: Space;
	waiting: SpaceWaiting;
	/** 手机整页：点开的一层连页头一起盖住 */
	cover?: boolean;
	/** 平板上一整页：内容不拉满 */
	wide?: boolean;
	/** 能收起时给（宽屏并排） */
	onClose?: (() => void) | undefined;
	/** 去对话里答协调者的提问 */
	onAnswer: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const [tab, setTab] = useState<TabId>("now");
	const [open, setOpen] = useState<string | null>(null);
	const tabs: RailTab<TabId>[] = [
		{
			id: "now",
			label: t("rail.tab.now"),
			icon: "list",
			count: waiting.count,
		},
		{ id: "notes", label: t("space.notes.title"), icon: "fileText" },
		{ id: "schedule", label: t("rail.tab.schedule"), icon: "calendar" },
	];
	const at = tabs.findIndex((x) => x.id === tab);
	const prev = useRef(at);
	useEffect(() => {
		prev.current = at;
	}, [at]);
	const column = wide ? "mx-auto w-full max-w-2xl" : "";
	// 从对话里点开的线程，盖在上面
	const besideId = useBeside(space.threadId);
	const layerId = besideId ?? open;
	const closeLayer = () =>
		besideId ? uiStore.getState().closeBeside() : setOpen(null);
	return (
		<RailHost
			label={t("nav.infoPanel")}
			testId="space-rail"
			cover={cover}
			layer={
				layerId && (
					<WorkerLayer
						key={layerId}
						threadId={layerId}
						// 窄屏上从对话点开的，返回就是对话
						back={besideId && !onClose ? t("rail.back") : space.name}
						onBack={closeLayer}
					/>
				)
			}
			onLayerClose={closeLayer}
			onClose={onClose}
		>
			<div
				data-window-drag={onClose ? "" : undefined}
				className={`flex h-14 shrink-0 items-center gap-2 px-3 ${onClose ? "pr-2" : column}`}
			>
				<div className="min-w-0 flex-1">
					<RailTabs
						labels
						label={t("rail.tabs")}
						tabs={tabs}
						at={at}
						onTab={setTab}
					/>
				</div>
				{onClose && (
					<>
						<RailCollapse onClose={onClose} />
						<ChromeTail />
					</>
				)}
			</div>
			<div
				role="tabpanel"
				aria-label={tabs[at]?.label}
				className="min-h-0 flex-1 overflow-y-auto overscroll-contain px-1 pt-1 pb-safe"
			>
				<div
					key={tab}
					className={`rail-pane pb-5 ${column}`}
					style={{
						["--from" as string]: `${at >= prev.current ? 14 : -14}px`,
					}}
				>
					{tab === "now" ? (
						<SpaceNow
							space={space}
							waiting={waiting}
							onOpen={setOpen}
							onAnswer={onAnswer}
						/>
					) : tab === "notes" ? (
						<SpaceNotes space={space} />
					) : (
						<SpaceSchedules space={space} />
					)}
				</div>
			</div>
		</RailHost>
	);
}
