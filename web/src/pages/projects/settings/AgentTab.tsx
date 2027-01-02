/**
 * 项目设置「Agent」（M24）：项目级中央 omp 配置（M12.2）占满窗口剩下的高度，文件列表和编辑区各滚各的；
 * 底下是项目记忆开关与 agent 崩溃后自动续跑的项目覆盖（issue #9：继承全局 / 开 / 关），点了就生效。
 * 窗口太矮放不下时整列才滚。记忆的项目列表只含未归档项目，归档项目在这里只给说明。
 */
import { useQueryClient } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { useAgentAutoResumeSettings } from "../../../api/agent-auto-resume-queries";
import { api, type Project, unwrap } from "../../../api/client";
import {
	useMemoryProjects,
	usePutMemoryProject,
} from "../../../api/memory-queries";
import { qk } from "../../../api/queries";
import { SettingRow } from "../../../components/settings/SettingRow";
import { useAsync } from "../../../components/settings/useAsync";
import { Badge, Card } from "../../../components/ui/data";
import {
	Button,
	ErrorText,
	Select,
	Toggle,
} from "../../../components/ui/primitives";
import { Skeleton } from "../../../components/ui/QueryState";
import { MemoryError } from "../../settings/agent/memory/errors";
import { ProjectAgentConfig } from "../ProjectAgentConfig";

type AutoResumeChoice = "inherit" | "on" | "off";

/** 崩溃后自动续跑：选了就 PATCH（null = 改回继承），保存后刷新项目。 */
function AutoResumeRow({ project }: { project: Project }): ReactNode {
	const { t } = useTranslation();
	const qc = useQueryClient();
	const save = useAsync();
	const global = useAgentAutoResumeSettings().data?.enabled;
	const override = project.agentAutoResume;
	const inherit =
		global === undefined
			? t("projectSettings.autoResume.inherit")
			: t("projectSettings.autoResume.inheritWith", {
					value: t(
						global
							? "projectSettings.autoResume.on"
							: "projectSettings.autoResume.off",
					),
				});
	return (
		<div>
			<SettingRow
				stack
				title={t("projectSettings.autoResume.title")}
				note={t("projectSettings.autoResume.hint")}
			>
				<Select<AutoResumeChoice>
					className="w-full sm:w-44"
					aria-label={t("projectSettings.autoResume.title")}
					value={override === undefined ? "inherit" : override ? "on" : "off"}
					disabled={save.busy}
					options={[
						{ value: "inherit", label: inherit },
						{ value: "on", label: t("projectSettings.autoResume.on") },
						{ value: "off", label: t("projectSettings.autoResume.off") },
					]}
					onChange={(c) =>
						void save.run(async () => {
							await unwrap(
								api.PATCH("/api/v1/projects/{id}", {
									params: { path: { id: project.id } },
									body: {
										agentAutoResume: c === "inherit" ? null : c === "on",
									},
								}),
							);
							await qc.invalidateQueries({ queryKey: qk.projects });
						})
					}
				/>
			</SettingRow>
			<ErrorText error={save.error} />
		</div>
	);
}

function MemoryRow({ project }: { project: Project }): ReactNode {
	const { t } = useTranslation();
	const q = useMemoryProjects();
	const put = usePutMemoryProject();
	const mine = q.data?.items.find((m) => m.projectId === project.id);
	return (
		<div>
			<SettingRow
				title={t("projectSettings.memory.title")}
				badge={
					mine &&
					!mine.overridden && (
						<Badge>{t("memoryPage.projects.followsGlobal")}</Badge>
					)
				}
				tip={mine && t("projectSettings.memory.tip")}
				note={
					q.data &&
					t(
						mine
							? "projectSettings.memory.hint"
							: "projectSettings.memory.archived",
					)
				}
			>
				{mine ? (
					<Toggle
						hideLabel
						checked={put.isPending ? put.variables.enabled : mine.enabled}
						busy={put.isPending}
						onChange={(enabled) => put.mutate({ id: project.id, enabled })}
						label={t("projectSettings.memory.title")}
					/>
				) : (
					q.isPending && <Skeleton variant="text" count={1} />
				)}
			</SettingRow>
			{/* 记忆服务的错误码各有专门的原因与建议，留用 MemoryError，另给重试 */}
			{q.error && (
				<div className="flex flex-col items-start gap-2 pb-2">
					<MemoryError step="loadProjects" error={q.error} />
					<Button
						size="sm"
						icon="refresh"
						busy={q.isFetching}
						onClick={() => void q.refetch()}
					>
						{t("loadState.retry")}
					</Button>
				</div>
			)}
			<MemoryError step="saveProject" error={put.error} />
		</div>
	);
}

export function AgentTab({ project }: { project: Project }): ReactNode {
	return (
		<div className="flex h-full min-h-0 flex-col gap-3 overflow-y-auto pb-3 sm:pb-6">
			<ProjectAgentConfig project={project} />
			<Card className="@container shrink-0">
				{/* 右边带选择框和长一点的说明，分宽一些 */}
				<div className="-my-2 grid @max-2xl:divide-y @max-2xl:divide-border @2xl:grid-cols-[2fr_3fr] @2xl:gap-8">
					<MemoryRow project={project} />
					<AutoResumeRow project={project} />
				</div>
			</Card>
		</div>
	);
}
