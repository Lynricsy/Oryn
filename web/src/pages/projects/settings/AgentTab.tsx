/**
 * 项目设置「Agent」（M24）：项目级中央 omp 配置（M12.2）、项目记忆开关（记忆页「项目」卡的同一行）与
 * agent 崩溃后自动续跑的项目覆盖（issue #9：继承全局 / 开 / 关）。
 * 记忆的项目列表只含未归档项目，归档项目在这里只给说明。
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
import { useAsync } from "../../../components/settings/useAsync";
import { Card } from "../../../components/ui/data";
import { Button, ErrorText, Select } from "../../../components/ui/primitives";
import { Skeleton } from "../../../components/ui/QueryState";
import { MemoryError } from "../../settings/agent/memory/errors";
import { MemoryProjectRow } from "../../settings/agent/memory/ToggleCard";
import { ProjectAgentConfigCard } from "../ProjectAgentConfig";

type AutoResumeChoice = "inherit" | "on" | "off";

/** 崩溃后自动续跑：选了就 PATCH（null = 改回继承），保存后刷新项目。 */
function AutoResumeCard({ project }: { project: Project }): ReactNode {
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
		<Card title={t("projectSettings.autoResume.title")} icon="restart">
			<div className="flex flex-col gap-2">
				<p className="text-faint text-xs">
					{t("projectSettings.autoResume.hint")}
				</p>
				<Select<AutoResumeChoice>
					className="w-56"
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
				<ErrorText error={save.error} />
			</div>
		</Card>
	);
}

function MemoryCard({ project }: { project: Project }): ReactNode {
	const { t } = useTranslation();
	const q = useMemoryProjects();
	const put = usePutMemoryProject();
	const mine = q.data?.items.find((m) => m.projectId === project.id);
	return (
		<Card title={t("projectSettings.memory.title")} icon="brain">
			{/* 记忆服务的错误码各有专门的原因与建议，留用 MemoryError，另给重试 */}
			{q.error && (
				<div className="flex flex-col items-start gap-2">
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
			{!q.data ? (
				q.isPending && <Skeleton variant="block" height={64} />
			) : !mine ? (
				<p className="text-faint text-sm">
					{t("projectSettings.memory.archived")}
				</p>
			) : (
				<div className="flex flex-col gap-2">
					<p className="text-faint text-xs">{t("memoryPage.projects.hint")}</p>
					<ul className="-mx-2">
						<MemoryProjectRow
							project={mine}
							busy={put.isPending}
							onChange={(enabled) => put.mutate({ id: project.id, enabled })}
						/>
					</ul>
					<MemoryError step="saveProject" error={put.error} />
				</div>
			)}
		</Card>
	);
}

export function AgentTab({ project }: { project: Project }): ReactNode {
	return (
		<>
			<ProjectAgentConfigCard project={project} />
			<MemoryCard project={project} />
			<AutoResumeCard project={project} />
		</>
	);
}
