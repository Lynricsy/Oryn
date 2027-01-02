/**
 * 项目设置「环境」：「现在」卡（上次初始化、快照、预热）、新线程用的环境与脚本（改了才出现保存条）、
 * 外部触发的线程能用的凭据（M38）。
 */
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import type { Project } from "../../../api/client";
import {
	useBrowserProfiles,
	useOrbs,
	useProviders,
} from "../../../api/queries";
import { SettingRow } from "../../../components/settings/SettingRow";
import { Badge, Card } from "../../../components/ui/data";
import { typeHasDocker } from "../../../components/ui/OrbBadges";
import {
	IconButton,
	Select,
	TextArea,
	Toggle,
} from "../../../components/ui/primitives";
import { LoadError } from "../../../components/ui/QueryState";
import { Segmented } from "../../../components/ui/Segmented";
import type { ProjectForm, SetField } from "../project-form";
import { latestSetupOrb } from "../project-orbs";
import { EnvNowCard } from "./EnvNowCard";
import { KeepUnpushedRow } from "./KeepUnpushedRow";
import { ProjectSectionForm, useProjectForm } from "./ProjectSectionForm";
import { UntrustedCredentialsCard } from "./UntrustedCredentialsCard";

/** 每个项目至多预热的 orb 数（服务端同样校验，越界 400）。 */
const MAX_WARM_ORBS = 3;

const SCRIPTS = ["setupScript", "resumeScript"] as const;
type Script = (typeof SCRIPTS)[number];

interface FieldProps {
	f: ProjectForm;
	set: SetField;
}

/** 在哪跑（节点与它的规格）、浏览器 Profile。 */
function WhereRows({ f, set }: FieldProps): ReactNode {
	const { t } = useTranslation();
	const providers = useProviders();
	const profiles = useBrowserProfiles();
	const list = providers.data?.providers ?? [];
	const provider = list.find((p) => p.name === f.defaultProvider);
	return (
		<>
			<SettingRow title={t("projectSettings.fields.where")} stack>
				<Select
					className="min-w-0 flex-1 sm:w-36 sm:flex-none"
					aria-label={t("projectSettings.fields.provider")}
					value={f.defaultProvider ?? ""}
					onChange={(v) => {
						set("defaultProvider", v || undefined);
						// 新 provider 没有当前规格时回到继承，免得存下「B + 只有 A 才有的规格」
						const next = list.find((p) => p.name === v);
						if (
							f.defaultOrbType &&
							!next?.orbTypes.some((ot) => ot.name === f.defaultOrbType)
						)
							set("defaultOrbType", undefined);
					}}
					options={[
						{ value: "", label: t("projectSettings.fields.followGlobal") },
						...list.map((p) => ({ value: p.name, label: p.name })),
					]}
				/>
				<Select
					className="min-w-0 flex-1 sm:w-36 sm:flex-none"
					aria-label={t("projectSettings.fields.orbType")}
					value={f.defaultOrbType ?? ""}
					onChange={(v) => set("defaultOrbType", v || undefined)}
					options={[
						{ value: "", label: t("projectSettings.fields.defaultType") },
						...(provider?.orbTypes ?? []).map((ot) => ({
							value: ot.name,
							label: ot.name,
							hint: typeHasDocker(ot) ? t("accel.docker") : undefined,
						})),
					]}
				/>
			</SettingRow>
			<SettingRow
				title={t("projectSettings.fields.profile")}
				tip={t("projectSettings.fields.profileTip")}
			>
				<Select
					className="w-36"
					aria-label={t("projectSettings.fields.profile")}
					value={f.defaultBrowserProfileId ?? ""}
					onChange={(v) => set("defaultBrowserProfileId", v || undefined)}
					options={[
						{ value: "", label: t("projectSettings.fields.profileNone") },
						...(profiles.data?.profiles ?? []).map((p) => ({
							value: p.id,
							label: p.name,
						})),
					]}
				/>
			</SettingRow>
			<LoadError query={providers} />
			<LoadError query={profiles} />
		</>
	);
}

/** 从快照启动、预热几台、浅克隆。 */
function StartRows({ f, set }: FieldProps): ReactNode {
	const { t } = useTranslation();
	const warm = Math.min(MAX_WARM_ORBS, Math.max(0, f.warmOrbs ?? 0));
	return (
		<>
			<SettingRow
				title={t("projectSettings.fields.fromSnapshot")}
				tip={t("projectSettings.fields.fromSnapshotTip")}
			>
				<Toggle
					hideLabel
					checked={f.snapshots ?? true}
					onChange={(v) => set("snapshots", v)}
					label={t("projectSettings.fields.fromSnapshot")}
				/>
			</SettingRow>
			<SettingRow
				title={t("projectSettings.fields.warm")}
				tip={t("projectSettings.fields.warmTip")}
				note={t("projectSettings.fields.warmNote")}
			>
				<div className="-mr-1.5 inline-flex items-center gap-1">
					<IconButton
						icon="minus"
						box="sm"
						label={t("projectSettings.fields.warmDec")}
						disabled={warm <= 0}
						onClick={() => set("warmOrbs", warm - 1)}
					/>
					<output
						data-testid="warm-orbs-value"
						aria-live="polite"
						className="w-6 text-center font-semibold text-sm tabular-nums"
					>
						{warm}
					</output>
					<IconButton
						icon="plus"
						box="sm"
						label={t("projectSettings.fields.warmInc")}
						disabled={warm >= MAX_WARM_ORBS}
						onClick={() => set("warmOrbs", warm + 1)}
					/>
				</div>
			</SettingRow>
			<SettingRow
				title={t("projects.shallowClone")}
				tip={t("projectSettings.fields.shallowTip")}
			>
				<Toggle
					hideLabel
					checked={f.shallowClone}
					onChange={(v) => set("shallowClone", v)}
					label={t("projects.shallowClone")}
				/>
			</SettingRow>
		</>
	);
}

/** 初始化与唤醒两段脚本：切换时两个编辑框都还在，光标、撤销记录和滚动位置不丢。 */
function ScriptFields({
	f,
	set,
	inRepo,
}: FieldProps & { inRepo: boolean }): ReactNode {
	const { t } = useTranslation();
	const [shown, setShown] = useState<Script>("setupScript");
	return (
		<div className="flex flex-col gap-2 border-border border-t pt-2.5">
			<div className="flex min-h-8 flex-wrap items-center gap-2">
				<span className="flex-1 font-medium text-sm">
					{t("projectSettings.fields.scripts")}
				</span>
				{inRepo && (
					<Badge icon="folder" title=".oryn/">
						{t("projectSettings.fields.repoScript")}
					</Badge>
				)}
				<Segmented
					label={t("projectSettings.fields.scripts")}
					attr="data-script"
					value={shown}
					options={SCRIPTS}
					onChange={setShown}
					text={(s) =>
						t(s === "setupScript" ? "envNow.setup" : "envNow.resume")
					}
				/>
			</div>
			{SCRIPTS.map((s) => (
				<TextArea
					key={s}
					hidden={s !== shown}
					rows={6}
					spellCheck={false}
					autoCapitalize="off"
					autoCorrect="off"
					aria-label={t(`projects.${s}`)}
					placeholder={t(`projectSettings.fields.${s}Hint`)}
					value={f[s] ?? ""}
					onChange={(e) => set(s, e.target.value || undefined)}
				/>
			))}
		</div>
	);
}

export function EnvironmentTab({ project }: { project: Project }): ReactNode {
	const { t } = useTranslation();
	const orbList = useOrbs();
	const setup = latestSetupOrb(
		(orbList.data?.orbs ?? []).filter((o) => o.projectId === project.id),
	);
	const form = useProjectForm(project);
	const { value: f, set } = form;
	return (
		<>
			<EnvNowCard project={project} setup={setup} />
			<Card title={t("projectSettings.newThreads")} icon="settings">
				<ProjectSectionForm section="environment" project={project} form={form}>
					<div className="flex flex-col">
						<WhereRows f={f} set={set} />
						<StartRows f={f} set={set} />
						<KeepUnpushedRow
							projectId={project.id}
							checked={f.keepUnpushed ?? true}
							onChange={(v) => set("keepUnpushed", v)}
						/>
						<ScriptFields
							f={f}
							set={set}
							inRepo={!!setup?.lastSetup.hasRepoScript}
						/>
					</div>
				</ProjectSectionForm>
			</Card>
			<UntrustedCredentialsCard project={project} />
		</>
	);
}
