/**
 * Boxes 总览 `/boxes`（M23 步骤 7.3）：没有 box 时是介绍页（`BoxesHero`），有 box 时是 box 列表与全部 box 的最近活动。
 * 页头右侧「新建 Box」只在有 box 时出现（介绍页自己有主按钮）。存在 app 却没有地址（未配置 portal_domain）时页顶提示。
 * 滚动区带 `data-testid="boxes-scroll"`（截图的溢出断言量它）。
 */

import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router";
import { useBoxActivity, useBoxes } from "../api/box-queries";
import { BoxActivityList } from "../components/boxes/BoxActivityList";
import { BoxesHero } from "../components/boxes/BoxesHero";
import {
	BOX_STATE_TONE,
	boxStateText,
	lastDeployedApp,
} from "../components/boxes/box-model";
import { NewBoxDialog } from "../components/boxes/NewBoxDialog";
import { PageHeader, PageTop } from "../components/layout/PageHeader";
import { PAGE_LIST, PAGE_PAD } from "../components/layout/page-width";
import {
	Callout,
	Card,
	ListRow,
	Sheet,
	StatusDot,
} from "../components/ui/data";
import { Icon } from "../components/ui/icons";
import { Button } from "../components/ui/primitives";
import { LoadError, QueryState, Skeleton } from "../components/ui/QueryState";
import { formatRelative } from "../lib/format";
import { useBreakpoint } from "../lib/viewport";

export function BoxesPage(): ReactNode {
	const { t } = useTranslation();
	const navigate = useNavigate();
	const bp = useBreakpoint();
	const boxes = useBoxes();
	const list = boxes.data?.boxes ?? [];
	const activity = useBoxActivity("all");
	const [creating, setCreating] = useState(false);
	const noUrl = list.some((b) => b.apps.some((a) => !a.url));

	let body: ReactNode;
	if (!boxes.data)
		body = boxes.isPending && (
			<div className={PAGE_LIST}>
				<Skeleton variant="rows" count={5} />
			</div>
		);
	else if (list.length === 0)
		body = (
			<BoxesHero wide={bp === "expanded"} onCreate={() => setCreating(true)} />
		);
	else
		body = (
			<div className={`${PAGE_LIST} flex flex-col gap-8`}>
				{noUrl && <Callout tone="warn">{t("boxes.noUrl")}</Callout>}
				<section>
					<h2 className="mb-2 px-2 font-medium text-faint text-xs">
						{t("boxes.list.title")}
					</h2>
					<Card>
						<div data-testid="boxes-list" className="-mx-2 flex flex-col">
							{list.map((b) => {
								const last = lastDeployedApp(b);
								return (
									<ListRow
										key={b.id}
										onClick={() => navigate(`/boxes/${b.id}`)}
										leading={
											<StatusDot
												tone={BOX_STATE_TONE[b.state]}
												pulse={b.state === "starting" || b.state === "stopping"}
												label={boxStateText(b, t)}
											/>
										}
										title={
											<span className="truncate font-medium">{b.name}</span>
										}
										meta={
											<>
												<span>{b.type}</span>
												<span aria-hidden>·</span>
												<span>
													{t("boxes.list.apps", { count: b.apps.length })}
												</span>
												{last?.live && (
													<>
														<span aria-hidden>·</span>
														<span className="truncate">
															{last.name}{" "}
															{formatRelative(last.live.activatedAt)}
														</span>
													</>
												)}
											</>
										}
										trailing={
											<Icon
												name="chevronRight"
												size={14}
												className="text-faint"
											/>
										}
									/>
								);
							})}
						</div>
					</Card>
				</section>
				<section>
					<h2 className="mb-2 px-2 font-medium text-faint text-xs">
						{t("boxes.list.recent")}
					</h2>
					<QueryState
						query={activity}
						skeleton={<Skeleton variant="rows" count={3} />}
					>
						{(data) => (
							<Card>
								<div className="-mx-2">
									<BoxActivityList items={data.items} showBox />
								</div>
							</Card>
						)}
					</QueryState>
				</section>
			</div>
		);

	return (
		<Sheet
			inset={bp === "expanded"}
			className="relative flex h-full min-h-0 flex-col"
		>
			<PageHeader
				icon="hardDrives"
				title={t("boxes.title")}
				actions={
					list.length > 0 && (
						<Button
							variant="primary"
							size="sm"
							icon="plus"
							onClick={() => setCreating(true)}
						>
							{t("boxes.new.open")}
						</Button>
					)
				}
				nav={{
					id: "page:boxes",
					tools:
						list.length > 0
							? [
									{
										id: "new",
										icon: "plus",
										label: t("boxes.new.open"),
										onSelect: () => setCreating(true),
									},
								]
							: [],
					menu: [
						[
							{
								key: "new",
								icon: "plus",
								label: t("boxes.new.open"),
								onSelect: () => setCreating(true),
							},
						],
					],
				}}
			/>
			<div
				data-testid="boxes-scroll"
				className={`min-h-0 flex-1 overflow-y-auto ${PAGE_PAD}`}
			>
				<PageTop />
				<LoadError query={boxes} />
				{body}
			</div>
			{creating && <NewBoxDialog onClose={() => setCreating(false)} />}
		</Sheet>
	);
}
