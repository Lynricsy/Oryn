/**
 * 项目设置「Agent」里的文件编辑（M12.2）：浏览、编辑、上传该项目的中央 omp 配置层，占满上面给的高度。
 * 编辑 UI 与设置页的全局 Agent 配置同一套（`FileBrowser` + `projectAgentConfigSource`）；手机上点开文件铺满整屏。
 * 项目层不做密钥抽取，写入结果只有 `possible_secret` 之类的警告，逐条显示在编辑区下方。
 */
import { type ReactNode, useMemo, useState } from "react";
import { Trans, useTranslation } from "react-i18next";
import { Link } from "react-router";
import type { Project, Schemas } from "../../api/client";
import { FileBrowser } from "../../components/files/FileBrowser";
import { Callout } from "../../components/ui/data";
import { InfoTip } from "../../components/ui/InfoTip";
import { projectAgentConfigSource } from "../../lib/file-source";

export function ProjectAgentConfig({
	project,
}: {
	project: Project;
}): ReactNode {
	const { t } = useTranslation();
	const [result, setResult] = useState<
		Schemas["AgentConfigWriteResult"] | null
	>(null);
	// 来源须稳定：FileBrowser 以 sources 为依赖加载根
	const sources = useMemo(
		() => [projectAgentConfigSource(project.id, setResult)],
		[project.id],
	);
	// 弹着键盘时至少占满看得到的高度：搜文件、改文件时整块都给它，下面的设置滚下去再看
	return (
		<div className="flex min-h-[min(100%,var(--kb-inset)*100)] shrink-0 grow flex-col gap-3">
			<p className="flex shrink-0 items-center gap-1.5 text-muted text-xs">
				<span>
					<Trans
						i18nKey="projectsPage.agentConfig.secretHint"
						components={{
							secrets: (
								<Link
									to={`/projects/${project.id}/settings/secrets`}
									className="text-accent-ink underline"
								/>
							),
							code: <code className="font-mono" />,
						}}
					/>
				</span>
				<InfoTip
					label={t("ui.tipOf", { name: t("projectsPage.agentConfig.title") })}
				>
					{t("projectsPage.agentConfig.hint")}
				</InfoTip>
			</p>
			<section
				aria-label={t("projectsPage.agentConfig.title")}
				className="h-0 min-h-64 grow overflow-hidden rounded-lg border border-border bg-panel"
			>
				<FileBrowser
					sources={sources}
					storageKey={`project.${project.id}.agent-config`}
					openFirst
					overlay
				/>
			</section>
			{result && result.warnings.length > 0 && (
				<div className="flex shrink-0 flex-col gap-1.5">
					{result.warnings.map((w) => (
						<Callout key={`${w.path}:${w.line ?? 0}:${w.kind}`} tone="warn">
							{`${w.path}${w.line ? `:${w.line}` : ""} — ${w.message}`}
						</Callout>
					))}
				</div>
			)}
		</div>
	);
}
