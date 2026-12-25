/**
 * 设置 → Bot → 主 Bot 详情里的「后台研究」分组（M26）：总开关、四条管线（公网话题跟进、自动挖掘、内部关联、MCP 检查）、
 * 研究员的模型与思考档位（空 = 与助手相同）、每日花费上限与今天已花、研究偏好（1500 字）。
 * 每次只提交改过的字段；请求进行中先显示要改成的值。上限与偏好是文本输入：上限在失焦或回车时保存，偏好点保存。
 * 重取失败时表单照旧，错误另行显示。
 * 思考档位在模型选择器的检视栏里选：改已选中模型的档位 = 就地保存；点别的模型的档位 = 连同该档位换过去；
 * 直接选模型行 = 换模型并去掉单独设的档位（跟随助手）。
 */

import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import {
	DAILY_USD_MAX,
	DAILY_USD_MIN,
	PREFERENCES_LIMIT,
	type ResearchSettings,
	type ResearchSettingsPatch,
	usePatchResearchSettings,
	useResearchSettings,
} from "../../api/research-queries";
import { pickedModel } from "../../components/model-picker/ModelField";
import {
	ModelPicker,
	modelKey,
	type PickerThinking,
	targetKey,
} from "../../components/model-picker/ModelPicker";
import { ModelPickerPopover } from "../../components/model-picker/ModelPickerPopover";
import { GroupNote } from "../../components/settings/agent-config-ui";
import { ModelLogo } from "../../components/ui/ModelLogo";
import {
	Button,
	ErrorText,
	IconButton,
	Menu,
	TextArea,
	TextInput,
	Toggle,
} from "../../components/ui/primitives";
import { LoadError, Skeleton } from "../../components/ui/QueryState";
import {
	FormField,
	Group,
	GroupList,
	GroupPanel,
	GroupRow,
} from "../../components/ui/workbench";
import { clearSent } from "../../lib/dialog-draft";
import { formatCost } from "../../lib/format";
import { useUnsaved } from "../../lib/leave-page";
import { withEdit } from "../../lib/patch";
import { ProactiveDialog } from "./ProactiveDialog";

/** 四条管线的开关，按显示顺序。 */
const PIPELINES = ["web", "mine", "internal", "mcp"] as const;

export function ResearchCard(): ReactNode {
	const { t } = useTranslation();
	const envelope = useResearchSettings();
	// M55：主动消息的上限与偏好不占页面，从标题行的「⋯」菜单打开对话框
	const [proactive, setProactive] = useState(false);
	return (
		<Group
			id="research"
			title={t("settings.research.title")}
			action={
				<Menu
					items={[
						{
							key: "proactive",
							icon: "bell",
							label: t("settings.proactive.open"),
							onSelect: () => setProactive(true),
						},
					]}
					trigger={(p) => (
						<IconButton
							icon="more"
							box="sm"
							label={t("settings.research.menu")}
							{...p}
						/>
					)}
				/>
			}
		>
			{proactive && <ProactiveDialog onClose={() => setProactive(false)} />}
			<LoadError query={envelope} />
			{envelope.isPending ? (
				<Skeleton count={8} />
			) : envelope.isLoadingError ? null : (
				<ResearchBody
					saved={envelope.data.settings}
					spent={envelope.data.spentTodayUsd}
					capped={envelope.data.capped}
				/>
			)}
		</Group>
	);
}

function ResearchBody({
	saved,
	spent,
	capped,
}: {
	saved: ResearchSettings;
	spent: number;
	capped: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const patch = usePatchResearchSettings();
	// 请求进行中先显示要改成的值
	const current = withEdit(
		saved,
		patch.isPending ? patch.variables : undefined,
	);
	const save = (body: ResearchSettingsPatch, onSuccess?: () => void) =>
		patch.mutate(body, { onSuccess });
	// null = 没在编辑，显示当前值
	const [cap, setCap] = useState<string | null>(null);
	const [prefs, setPrefs] = useState<string | null>(null);
	useUnsaved(prefs !== null && prefs !== saved.preferences);
	const [picking, setPicking] = useState(false);
	const busy = patch.isPending;
	const capText = cap ?? String(current.dailyUsd);
	const capValue = Number(capText);
	const capValid =
		capText.trim() !== "" &&
		Number.isFinite(capValue) &&
		capValue >= DAILY_USD_MIN &&
		capValue <= DAILY_USD_MAX;
	const commitCap = () => {
		if (cap === null) return;
		if (capValid && capValue !== current.dailyUsd) save({ dailyUsd: capValue });
		if (capValid) setCap(null);
	};
	const prefsText = prefs ?? current.preferences;
	const prefsCount = [...prefsText].length;
	const prefsOver = prefsCount > PREFERENCES_LIMIT;
	const model = current.model;
	const thinking = current.thinkingLevel;
	const selected = model ? modelKey(model) : undefined;
	const pickerThinking: PickerThinking = {
		value: (target) => (targetKey(target) === selected ? thinking : undefined),
		onChange: (target, level) => {
			if (targetKey(target) === selected) {
				save({ thinkingLevel: level ?? null });
				return;
			}
			const picked = pickedModel(target);
			if (!picked) return;
			save({ model: picked, thinkingLevel: level ?? null });
			setPicking(false);
		},
	};
	return (
		<div data-testid="research-card" className="flex flex-col gap-1.5">
			<GroupList>
				<GroupRow
					icon="search"
					title={t("settings.research.enabled")}
					trailing={
						<Toggle
							hideLabel
							checked={current.enabled}
							disabled={busy}
							label={t("settings.research.enabled")}
							onChange={(enabled) => save({ enabled })}
						/>
					}
				/>
				{PIPELINES.map((key) => (
					<GroupRow
						key={key}
						title={
							<span className="font-normal">
								{t(`settings.research.pipeline.${key}`)}
							</span>
						}
						trailing={
							<Toggle
								hideLabel
								checked={current[key]}
								disabled={busy}
								label={t(`settings.research.pipeline.${key}`)}
								onChange={(on) => save({ [key]: on })}
							/>
						}
					/>
				))}
			</GroupList>
			<GroupNote>{t("settings.research.hint")}</GroupNote>
			<GroupList>
				<GroupRow
					icon="cpu"
					title={t("settings.research.model")}
					meta={
						model ? (
							<span
								data-testid="research-model"
								className="inline-flex min-w-0 items-center gap-1.5"
							>
								<ModelLogo
									model={model.id}
									provider={model.provider}
									size={12}
								/>
								<span className="truncate font-mono">
									{`${model.provider}/${model.id}${thinking ? `:${thinking}` : ""}`}
								</span>
							</span>
						) : (
							t("settings.research.modelDefault")
						)
					}
					trailing={
						<>
							{model && (
								<Button
									size="sm"
									variant="ghost"
									pending={busy}
									onClick={() => save({ model: null, thinkingLevel: null })}
								>
									{t("settings.research.modelReset")}
								</Button>
							)}
							<span className="relative inline-flex">
								<Button
									size="sm"
									aria-expanded={picking}
									pending={busy}
									onClick={() => setPicking((v) => !v)}
								>
									{t("settings.research.modelChange")}
								</Button>
								{picking && (
									<ModelPickerPopover
										title={t("settings.research.model")}
										onClose={() => setPicking(false)}
									>
										<ModelPicker
											free="model"
											selected={selected}
											thinking={pickerThinking}
											onPick={(target) => {
												const picked = pickedModel(target);
												if (!picked) return;
												// 直接选模型行：换模型，不再单独指定档位
												save({ model: picked, thinkingLevel: null });
												setPicking(false);
											}}
										/>
									</ModelPickerPopover>
								)}
							</span>
						</>
					}
				/>
				<GroupRow
					icon="coin"
					title={t("settings.research.dailyUsd")}
					meta={
						<>
							<span data-testid="research-spent" className="tabular-nums">
								{t("settings.research.spent", {
									spent: formatCost(spent),
									cap: formatCost(saved.dailyUsd),
								})}
							</span>
							{capped && (
								<span className="text-warn">
									{t("settings.research.capped")}
								</span>
							)}
							<span>{t("settings.research.dailyHint")}</span>
						</>
					}
					trailing={
						<TextInput
							type="number"
							inputMode="decimal"
							min={DAILY_USD_MIN}
							max={DAILY_USD_MAX}
							step="any"
							className="w-24"
							aria-label={t("settings.research.dailyUsd")}
							aria-invalid={!capValid || undefined}
							disabled={busy}
							value={capText}
							onChange={(e) => setCap(e.target.value)}
							onBlur={commitCap}
							onKeyDown={(e) => {
								if (e.key === "Enter") commitCap();
							}}
						/>
					}
				>
					{!capValid && (
						<p role="alert" className="text-err text-xs">
							{t("settings.research.dailyInvalid", {
								min: DAILY_USD_MIN,
								max: DAILY_USD_MAX,
							})}
						</p>
					)}
				</GroupRow>
			</GroupList>
			<GroupPanel>
				<FormField
					label={t("settings.research.preferences")}
					aside={t("settings.research.preferencesHint")}
				>
					{(p) => (
						<TextArea
							{...p}
							mono={false}
							rows={4}
							aria-invalid={prefsOver || undefined}
							data-draft-kept=""
							value={prefsText}
							onChange={(e) => setPrefs(e.target.value)}
						/>
					)}
				</FormField>
				<div className="flex flex-wrap items-center justify-between gap-3 text-xs">
					<span role={prefsOver ? "alert" : undefined} className="text-err">
						{prefsOver
							? t("settings.research.tooLong", { limit: PREFERENCES_LIMIT })
							: ""}
					</span>
					<span className="ml-auto flex shrink-0 items-center gap-2">
						<span
							data-testid="research-preferences-count"
							className={`tabular-nums ${prefsOver ? "text-err" : "text-faint"}`}
						>
							{prefsCount} / {PREFERENCES_LIMIT}
						</span>
						<Button
							size="sm"
							pending={busy}
							disabled={prefs === null || prefsOver}
							onClick={() =>
								save({ preferences: prefsText }, () =>
									setPrefs(clearSent<string | null>(prefsText, null)),
								)
							}
						>
							{t("settings.research.savePreferences")}
						</Button>
					</span>
				</div>
			</GroupPanel>
			<ErrorText error={patch.error} />
		</div>
	);
}
