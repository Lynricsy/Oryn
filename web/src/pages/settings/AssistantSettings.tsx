/**
 * 设置 → Bot → 通用设置（M19 步骤 1.6 / 4.4，M41，M44）：对主 Bot 和所有专职 Bot 生效的几项。
 * 1. 模型与思考档位：默认使用的模型与思考档位（留空跟随系统默认）；改动同时切换主线，已有其他对话不变。
 * 2. 自定义提示词：附加到系统提示词中的指令（最多 8000 字，不影响内置工具与安全规则）；改动后未归档助手对话在空闲后自动应用。
 * 3. 联网与 MCP：助手沙箱经 orynd 代理访问公网的总开关（关掉后 `web_search` 与读网页失败）；MCP 服务器只放指向
 *    「设置 → MCP 服务器」的入口（Bots 侧开关、使用范围、授权与研究可用工具都在那里，一个设置只有一个家）。
 * 4. 助手的电脑：创建它时用的 provider 与 orb 类型（都留空走 orb 的默认解析）；只影响下一次创建。
 * 5. 只属于主 Bot 的后台研究在它自己的详情里，这里放一行入口：研究花费到上限的通知仍落到这一页。
 * 1–4 共用一份助手设置：加载与加载失败在页内统一处理一次；每次只提交改过的字段，请求进行中先显示要改成的值；
 * 保存失败的错误显示在发起改动的那一组下方，重取失败时各组照旧。
 */
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import {
	type AssistantSettings as Settings,
	type AssistantSettingsPatch as SettingsPatch,
	useAssistantSettings,
	usePatchAssistantSettings,
} from "../../api/assistant-queries";
import { useProviders } from "../../api/queries";
import { pickedModel } from "../../components/model-picker/ModelField";
import {
	ModelPicker,
	modelKey,
} from "../../components/model-picker/ModelPicker";
import { ModelPickerPopover } from "../../components/model-picker/ModelPickerPopover";
import { GroupNote } from "../../components/settings/agent-config-ui";
import { Icon } from "../../components/ui/icons";
import { ModelLogo } from "../../components/ui/ModelLogo";
import { typeHasDocker } from "../../components/ui/OrbBadges";
import {
	Button,
	ErrorText,
	Menu,
	type MenuItem,
	Select,
	TextArea,
	Toggle,
} from "../../components/ui/primitives";
import { LoadError, Skeleton } from "../../components/ui/QueryState";
import { LevelGlyph, type LevelKey } from "../../components/ui/ThinkingDial";
import {
	Group,
	GroupList,
	GroupPanel,
	GroupRow,
} from "../../components/ui/workbench";
import { useUnsaved } from "../../lib/leave-page";
import { THINKING_LEVELS } from "../../lib/omp-config";
import { withEdit } from "../../lib/patch";
import { RESEARCH_PATH } from "../../lib/settings-index";
import { useModelCaps } from "../../state/model-caps";
import { LINK_BUTTON } from "./link-button";

/** 自定义附加系统提示词的字数上限（同服务端）。 */
const SYSTEM_PROMPT_LIMIT = 8000;

/** 发起保存的分组：保存失败的错误显示在它下方。 */
type Area = "model" | "prompt" | "titles" | "web" | "computer";

interface Editor {
	/** 服务端的值 */
	saved: Settings;
	/** 请求进行中是要改成的值，否则同 `saved` */
	current: Settings;
	busy: boolean;
	save: (at: Area, patch: SettingsPatch, onSuccess?: () => void) => void;
	/** 最近一次保存由这一组发起且失败时的错误 */
	saveError: (at: Area) => ReactNode;
}

export default function AssistantSettings(): ReactNode {
	const settings = useAssistantSettings();
	const patch = usePatchAssistantSettings();
	// 最近一次保存由哪一组发起
	const [area, setArea] = useState<Area>("model");
	const editor: Editor | undefined = settings.data && {
		saved: settings.data,
		current: withEdit(
			settings.data,
			patch.isPending ? patch.variables : undefined,
		),
		busy: patch.isPending,
		save: (at, body, onSuccess) => {
			setArea(at);
			patch.mutate(body, { onSuccess });
		},
		saveError: (at) => (area === at ? <ErrorText error={patch.error} /> : null),
	};
	return (
		<>
			<LoadError query={settings} />
			{settings.isPending && <Skeleton count={4} />}
			{editor && <MainGroups editor={editor} />}
			{editor && <ComputerGroup editor={editor} />}
			<PrimaryOnlyGroup />
		</>
	);
}

/** 只属于主 Bot 的设置在它的详情里。 */
function PrimaryOnlyGroup(): ReactNode {
	const { t } = useTranslation();
	return (
		<Group title={t("bots.primaryOnly")}>
			<GroupList>
				<GroupRow
					icon="globe"
					title={t("settings.research.title")}
					meta={t("bots.primaryOnlyHint")}
					trailing={
						<Link to={RESEARCH_PATH} className={LINK_BUTTON}>
							{t("bots.primaryOnlyOpen")}
							<Icon name="chevronRight" size={13} aria-hidden />
						</Link>
					}
				/>
			</GroupList>
		</Group>
	);
}

/** 模型与思考、提示词、主线时间线、联网与 MCP。 */
function MainGroups({ editor }: { editor: Editor }): ReactNode {
	const { t } = useTranslation();
	const { saved, current, busy, save, saveError } = editor;
	// 正在弹出全局助手模型选择器
	const [pickingModel, setPickingModel] = useState(false);
	// 自定义提示词草稿（null = 未编辑，显示服务端值）
	const [promptDraft, setPromptDraft] = useState<string | null>(null);
	const model = current.model;
	const thinking = current.thinkingLevel ?? "";
	const modelCaps = useModelCaps(model ? `${model.provider}/${model.id}` : "");
	const thinkingUnsupported =
		model !== undefined &&
		modelCaps !== undefined &&
		modelCaps.thinking.length === 0;
	const thinkingOptions: readonly string[] = (() => {
		if (thinkingUnsupported) return thinking ? ["", thinking] : [""];
		const base: readonly string[] =
			model && modelCaps ? ["auto", ...modelCaps.thinking] : THINKING_LEVELS;
		return thinking && !base.includes(thinking)
			? ["", thinking, ...base]
			: ["", ...base];
	})();
	const thinkingLabel = (l: string) =>
		l === ""
			? t("assistantSettings.thinkingDefault")
			: t(`model.levels.${l as LevelKey}`);
	const thinkingItems: MenuItem[] = thinkingOptions.map((l) => ({
		key: l || "default",
		label: thinkingLabel(l),
		leading: <LevelGlyph level={l} size={14} />,
		checked: l === thinking,
		onSelect: () => save("model", { thinkingLevel: l || null }),
	}));
	const savedPrompt = current.systemPrompt ?? "";
	const promptText = promptDraft ?? savedPrompt;
	const promptCount = [...promptText].length;
	const promptOver = promptCount > SYSTEM_PROMPT_LIMIT;
	const promptDirty =
		promptDraft !== null && promptDraft.trim() !== savedPrompt;
	// 与服务端的值比：保存在途、可能失败时仍算没保存
	useUnsaved(
		promptDraft !== null && promptDraft.trim() !== (saved.systemPrompt ?? ""),
	);
	return (
		<>
			<Group id="assistant-model" title={t("assistantSettings.modelTitle")}>
				<div data-testid="assistant-model-card" className="contents">
					<GroupList>
						<GroupRow
							icon="cpu"
							title={t("assistantSettings.model")}
							meta={
								model ? (
									<span
										data-testid="assistant-model"
										className="inline-flex min-w-0 items-center gap-1.5"
									>
										<ModelLogo
											model={model.id}
											provider={model.provider}
											size={12}
										/>
										<span className="truncate font-mono">{`${model.provider}/${model.id}`}</span>
									</span>
								) : (
									<span data-testid="assistant-model-default">
										{t("assistantSettings.modelDefault")}
									</span>
								)
							}
							trailing={
								<>
									{model && (
										<Button
											size="sm"
											variant="ghost"
											pending={busy}
											onClick={() => save("model", { model: null })}
										>
											{t("assistantSettings.modelReset")}
										</Button>
									)}
									<span className="relative inline-flex">
										<Button
											size="sm"
											aria-expanded={pickingModel}
											pending={busy}
											onClick={() => setPickingModel((v) => !v)}
										>
											{t("assistantSettings.modelChange")}
										</Button>
										{pickingModel && (
											<ModelPickerPopover
												title={t("assistantSettings.model")}
												onClose={() => setPickingModel(false)}
											>
												<ModelPicker
													free="model"
													selected={model ? modelKey(model) : undefined}
													onPick={(target) => {
														const picked = pickedModel(target);
														if (!picked) return;
														save("model", { model: picked });
														setPickingModel(false);
													}}
												/>
											</ModelPickerPopover>
										)}
									</span>
								</>
							}
						/>
						<GroupRow
							icon="brain"
							title={t("assistantSettings.thinking")}
							meta={
								thinkingUnsupported
									? t("assistantSettings.thinkingUnsupported")
									: undefined
							}
							trailing={
								<>
									{thinking && (
										<Button
											size="sm"
											variant="ghost"
											pending={busy}
											onClick={() => save("model", { thinkingLevel: null })}
										>
											{t("assistantSettings.modelReset")}
										</Button>
									)}
									{!(thinkingUnsupported && !thinking) && (
										<Menu
											side="bottom"
											align="right"
											items={thinkingItems}
											className="inline-flex"
											trigger={(p) => (
												<Button
													size="sm"
													data-testid="assistant-thinking"
													pending={busy}
													aria-label={t("model.thinkingButton", {
														level: thinkingLabel(thinking),
													})}
													{...p}
												>
													<LevelGlyph level={thinking} size={13} />
													<span>{thinkingLabel(thinking)}</span>
													<Icon
														name="chevronDown"
														size={12}
														className="text-muted"
													/>
												</Button>
											)}
										/>
									)}
								</>
							}
						/>
					</GroupList>
				</div>
				<GroupNote>{t("assistantSettings.modelHint")}</GroupNote>
				{saveError("model")}
			</Group>
			<Group id="assistant-prompt" title={t("assistantSettings.promptTitle")}>
				<GroupPanel>
					<div
						data-testid="assistant-prompt-card"
						className="flex flex-col gap-2"
					>
						<TextArea
							mono={false}
							rows={5}
							aria-label={t("assistantSettings.promptTitle")}
							aria-invalid={promptOver || undefined}
							data-draft-kept=""
							placeholder={t("assistantSettings.promptPlaceholder")}
							disabled={busy}
							value={promptText}
							onChange={(e) => setPromptDraft(e.target.value)}
						/>
						<div className="flex flex-wrap items-center justify-between gap-3 text-xs">
							<span
								role={promptOver ? "alert" : undefined}
								className="text-err"
							>
								{promptOver
									? t("assistantSettings.promptTooLong", {
											limit: SYSTEM_PROMPT_LIMIT,
										})
									: ""}
							</span>
							<span className="ml-auto flex shrink-0 items-center gap-2">
								<span
									data-testid="assistant-prompt-count"
									className={`tabular-nums ${promptOver ? "text-err" : "text-faint"}`}
								>
									{promptCount} / {SYSTEM_PROMPT_LIMIT}
								</span>
								{savedPrompt && (
									<Button
										size="sm"
										variant="ghost"
										pending={busy}
										onClick={() =>
											save("prompt", { systemPrompt: null }, () =>
												setPromptDraft(null),
											)
										}
									>
										{t("assistantSettings.promptClear")}
									</Button>
								)}
								<Button
									size="sm"
									variant="primary"
									pending={busy}
									disabled={!promptDirty || promptOver}
									onClick={() =>
										save(
											"prompt",
											{ systemPrompt: promptText.trim() || null },
											() => setPromptDraft(null),
										)
									}
								>
									{t("common.save")}
								</Button>
							</span>
						</div>
					</div>
				</GroupPanel>
				<GroupNote>{t("assistantSettings.promptHint")}</GroupNote>
				{saveError("prompt")}
			</Group>
			<Group title={t("assistantSettings.turnTitlesTitle")}>
				<GroupList>
					<GroupRow
						id="turn-titles"
						icon="sparkle"
						title={t("assistantSettings.turnTitles")}
						meta={t("assistantSettings.turnTitlesHint")}
						trailing={
							<Toggle
								hideLabel
								checked={current.turnTitles !== false}
								disabled={busy}
								label={t("assistantSettings.turnTitles")}
								onChange={(turnTitles) => save("titles", { turnTitles })}
							/>
						}
					/>
				</GroupList>
				{saveError("titles")}
			</Group>
			<Group title={t("assistantSettings.webMcpTitle")}>
				<GroupList>
					<GroupRow
						id="web-access"
						icon="globe"
						title={t("assistantSettings.webAccess")}
						meta={t("assistantSettings.webHint")}
						trailing={
							<Toggle
								hideLabel
								checked={current.webAccess}
								disabled={busy}
								label={t("assistantSettings.webAccess")}
								onChange={(webAccess) => save("web", { webAccess })}
							/>
						}
					/>
					<GroupRow
						icon="wrench"
						title={t("assistantSettings.mcpEntry")}
						meta={<span>{t("assistantSettings.mcpEntryMeta")}</span>}
						trailing={
							<Link
								to="/settings/mcp"
								data-testid="mcp-entry"
								className={LINK_BUTTON}
							>
								{t("assistantSettings.mcpEntryLink")}
								<Icon name="chevronRight" size={13} aria-hidden />
							</Link>
						}
					/>
				</GroupList>
				{saveError("web")}
			</Group>
		</>
	);
}

/** 助手的电脑：创建时用的 provider 与 orb 类型（两者相关，一起提交）。 */
function ComputerGroup({ editor }: { editor: Editor }): ReactNode {
	const { t } = useTranslation();
	const { current, busy, save, saveError } = editor;
	const providers = useProviders();
	const computer = current.computer ?? {};
	const provider = providers.data?.providers.find(
		(p) => p.name === computer.provider,
	);
	return (
		<Group id="assistant-computer" title={t("assistantSettings.computerTitle")}>
			<GroupList>
				<GroupRow
					icon="box"
					title={t("assistantSettings.computerProvider")}
					trailing={
						<Select
							id="computer-provider"
							className="w-44"
							aria-label={t("assistantSettings.computerProvider")}
							value={computer.provider ?? ""}
							disabled={busy}
							options={[
								{ value: "", label: t("assistantSettings.computerDefault") },
								...(providers.data?.providers ?? []).map((p) => ({
									value: p.name,
									label: p.name,
								})),
							]}
							onChange={(v) =>
								// 换 provider 时类型回到默认（各 provider 的类型表不同）
								save("computer", { computer: v ? { provider: v } : {} })
							}
						/>
					}
				/>
				<GroupRow
					icon="cpu"
					title={t("assistantSettings.computerOrbType")}
					trailing={
						<Select
							id="computer-orb-type"
							className="w-44"
							aria-label={t("assistantSettings.computerOrbType")}
							value={computer.orbType ?? ""}
							disabled={busy}
							options={[
								{ value: "", label: t("assistantSettings.computerDefault") },
								...(provider?.orbTypes ?? []).map((ot) => ({
									value: ot.name,
									label: typeHasDocker(ot)
										? `${ot.name} · ${t("accel.docker")}`
										: ot.name,
								})),
							]}
							onChange={(v) =>
								save("computer", {
									computer: { ...computer, orbType: v || undefined },
								})
							}
						/>
					}
				/>
			</GroupList>
			<LoadError query={providers} />
			<GroupNote>{t("assistantSettings.computerHint")}</GroupNote>
			{saveError("computer")}
		</Group>
	);
}
