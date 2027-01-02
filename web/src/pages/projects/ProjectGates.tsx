/**
 * 推送、开 PR 前的检查（M15，R19；项目设置「GitHub」分组）：由出站代理强制执行，命令由 orb 内的 `github_prepare` 跑。
 * 开关点了就生效；命令与 PR 标题要打字，改过才出现保存条。两个检查都关着时只有两行开关，存过的命令留在服务端。
 * 服务端整体替换 `githubGates`，所以发的都是最新的服务端值加上这次改的。
 */
import { useMutation, useQueryClient } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import type { Project } from "../../api/client";
import type { GitHubGates } from "../../api/github-queries";
import { qk } from "../../api/queries";
import { Reveal } from "../../components/settings/Reveal";
import { SettingGroup, SettingRow } from "../../components/settings/SettingRow";
import { Badge, Card } from "../../components/ui/data";
import { GrowingTextArea } from "../../components/ui/GrowingTextArea";
import { ErrorText, Toggle } from "../../components/ui/primitives";
import { changedFields, useFieldEdits } from "../../lib/field-edits";
import { patchProject } from "./save-project";
import { ProjectEditForm } from "./settings/ProjectEditForm";

/** 项目还没配置门禁时的值（默认关闭）。 */
export const DEFAULT_GATES: GitHubGates = {
	push: false,
	pr: false,
	prHeadings: [],
	requireClosingRef: false,
};

/** 保存前整理：命令去掉首尾空白、空命令省略；标题去掉 `## ` 前缀与空行。 */
export function normalizeGates(g: GitHubGates): GitHubGates {
	const cmd = (k: "fixCmd" | "checkCmd" | "testCmd") => {
		const v = g[k]?.trim();
		return v ? { [k]: v } : {};
	};
	return {
		push: g.push,
		pr: g.pr,
		...cmd("fixCmd"),
		...cmd("checkCmd"),
		...cmd("testCmd"),
		prHeadings: (g.prHeadings ?? [])
			.map((h) => h.trim().replace(/^#+\s*/, ""))
			.filter((h) => h !== ""),
		requireClosingRef: g.requireClosingRef ?? false,
	};
}

const gatesOf = (p: Project): GitHubGates => ({
	...DEFAULT_GATES,
	...p.githubGates,
});

type Switch = "push" | "pr" | "requireClosingRef";

const PLACEHOLDER = {
	fixCmd: "bun run format",
	checkCmd: "bun run check",
	testCmd: "bun run test",
} as const;

/** 只对绑定了 GitHub 的项目出现。 */
export function ProjectGatesCard({ project }: { project: Project }): ReactNode {
	const { t } = useTranslation();
	const qc = useQueryClient();
	const form = useFieldEdits(gatesOf(project));
	const flip = useMutation({
		mutationFn: (patch: Partial<Record<Switch, boolean>>) =>
			patchProject(project, (p) => ({
				githubGates: normalizeGates({ ...gatesOf(p), ...patch }),
			})),
		onSuccess: (saved) => {
			form.adopt(gatesOf(saved));
			return qc.invalidateQueries({ queryKey: qk.projects });
		},
	});
	if (!project.github) return null;
	const v = flip.isPending ? { ...form.value, ...flip.variables } : form.value;
	const unsaved = changedFields(form.server, form.edits);
	const edited = (k: keyof GitHubGates) => unsaved.includes(k);
	// 关掉开关时还有没保存的字：那几行留着，存了或还原了再收
	const prOpen = v.pr || edited("testCmd") || edited("prHeadings");
	const open = v.push || prOpen || edited("fixCmd") || edited("checkCmd");
	// 门禁照样拦没跑过 github_prepare 的提交，只是没有命令可跑：看存着的，写了没存的不算
	const has = form.server;
	const noCmd =
		(v.push || v.pr) && !has.fixCmd && !has.checkCmd && !(v.pr && has.testCmd);
	const toggle = (k: Switch, tip?: string, note?: string) => (
		<SettingRow title={t(`github.gates.${k}`)} tip={tip} note={note}>
			<Toggle
				hideLabel
				checked={v[k] ?? false}
				busy={flip.isPending}
				onChange={(on) => flip.mutate({ [k]: on })}
				label={t(`github.gates.${k}`)}
			/>
		</SettingRow>
	);
	const command = (k: keyof typeof PLACEHOLDER) => (
		<SettingRow
			stack
			title={t(`github.gates.${k}`)}
			note={t(`github.gates.${k}Hint`)}
		>
			<GrowingTextArea
				spellCheck={false}
				autoCapitalize="off"
				autoCorrect="off"
				className="w-full sm:w-72"
				aria-label={t(`github.gates.${k}`)}
				placeholder={PLACEHOLDER[k]}
				value={v[k] ?? ""}
				onChange={(e) => form.set(k, e.target.value || undefined)}
			/>
		</SettingRow>
	);
	return (
		<Card title={t("github.gates.title")} icon="shield">
			<div data-testid="project-gates">
				<ProjectEditForm
					project={project}
					form={form}
					formOf={gatesOf}
					body={(gates) => ({ githubGates: normalizeGates(gates) })}
					rowLabel={(k) => t(`github.gates.${k}`)}
					show={(_, x) => (Array.isArray(x) ? x.join("\n") : undefined)}
				>
					{toggle("push", t("github.gates.pushTip"))}
					{toggle("pr", t("github.gates.prTip"))}
					{flip.error && (
						<div className="pb-2">
							<ErrorText error={flip.error} />
						</div>
					)}
					<Reveal open={open}>
						<SettingGroup
							title={t("github.gates.steps")}
							badge={
								noCmd && <Badge tone="warn">{t("github.gates.noCmd")}</Badge>
							}
							note={noCmd && t("github.gates.noCmdHint")}
						>
							{command("fixCmd")}
							{command("checkCmd")}
							<Reveal open={prOpen}>
								<div className="border-border border-t">
									{command("testCmd")}
								</div>
								<SettingGroup title={t("github.gates.prBody")}>
									<SettingRow
										stack
										title={t("github.gates.prHeadings")}
										note={t("github.gates.prHeadingsHint")}
									>
										<GrowingTextArea
											spellCheck={false}
											className="w-full sm:w-72"
											aria-label={t("github.gates.prHeadings")}
											placeholder={"Repro\nCause\nFix"}
											value={(v.prHeadings ?? []).join("\n")}
											onChange={(e) =>
												form.set(
													"prHeadings",
													e.target.value === ""
														? []
														: e.target.value.split("\n"),
												)
											}
										/>
									</SettingRow>
									{toggle(
										"requireClosingRef",
										undefined,
										t("github.gates.requireClosingRefHint"),
									)}
								</SettingGroup>
							</Reveal>
						</SettingGroup>
					</Reveal>
				</ProjectEditForm>
			</div>
		</Card>
	);
}
