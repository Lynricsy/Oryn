/**
 * 「助手记忆」的设置（M17 R18）：助手记忆开关、主人的名字与别名（`OwnerSettingsCard`，放在「助手记忆」分组里），
 * 判断模型接口（`OwnerDecideCard`，单独一组）。
 * 开关即改即存（沿用已保存的名字）；名字与别名改完点「保存」。名字写入时一律归为「主人」，最多 16 个、每个不超过 64 字。
 * 判断模型（召回重排：Google Gemini Decisions 或 TypeSafe Jev，服务端按模型名认协议）的 key 只写不读：只显示是否已设置，留空保存 = 保留原 key，可单独清除；
 * 删除接口后召回改按 RRF 顺序给出并标注未经重排。
 */
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import {
	type OwnerMemoryDecideEndpoint,
	type OwnerMemorySettings,
	useDeleteOwnerMemoryDecideEndpoint,
	usePutOwnerMemoryDecideEndpoint,
	usePutOwnerMemorySettings,
} from "../../../../api/owner-memory-queries";
import { FieldConflicts } from "../../../../components/settings/FieldConflicts";
import { ConfirmButton } from "../../../../components/share/ConfirmButton";
import {
	Button,
	IconButton,
	TextInput,
	Toggle,
} from "../../../../components/ui/primitives";
import {
	FormField,
	Group,
	GroupList,
	GroupPanel,
	GroupRow,
} from "../../../../components/ui/workbench";
import { useFieldEdits } from "../../../../lib/field-edits";
import { isImeKeyEvent } from "../../../../lib/ime";
import { useUnsaved } from "../../../../lib/leave-page";
import { MemoryError } from "./errors";

/** 与服务端 `normalizeNames` 一致。 */
export const OWNER_NAMES_MAX = 16;
export const OWNER_NAME_MAX_CHARS = 64;
/** 判断模型接口的默认值（服务端 `DefaultDecideBaseURL`、`DefaultDecideModel`）。 */
export const DEFAULT_DECIDE_BASE_URL =
	"https://generativelanguage.googleapis.com";
export const DEFAULT_DECIDE_MODEL = "gemini-decision-1";
/**
 * 判断模型的预设：只填入地址与模型，不保存。Jev 写固定版本号：服务端的分档阈值按版本标定，别名 `jev-latest` 会随发版变。
 */
export const DECIDE_PRESETS = [
	{
		id: "gemini",
		label: "Google Gemini Decisions",
		baseUrl: DEFAULT_DECIDE_BASE_URL,
		model: DEFAULT_DECIDE_MODEL,
	},
	{
		id: "jev",
		label: "TypeSafe Jev",
		baseUrl: "https://api.typesafe.ai",
		model: "jev-1.14.0",
	},
] as const;

/** 「助手记忆」分组的内容：开关一行 + 名字与别名面板。 */
export function OwnerSettingsCard({
	settings,
}: {
	settings: OwnerMemorySettings;
}): ReactNode {
	const { t } = useTranslation();
	const put = usePutOwnerMemorySettings();
	return (
		<>
			<GroupList>
				<GroupRow
					icon="memory"
					title={t("memoryPage.owner.settings.enabled")}
					meta={t("memoryPage.owner.settings.enabledHint")}
					trailing={
						<Toggle
							hideLabel
							checked={settings.enabled}
							disabled={put.isPending}
							onChange={(enabled) => put.mutate({ enabled })}
							label={t("memoryPage.owner.settings.enabled")}
						/>
					}
				/>
			</GroupList>
			<MemoryError step="ownerSaveSettings" error={put.error} />
			<NamesForm settings={settings} />
		</>
	);
}

/** 名字或别名的问题；没有问题返回 null。 */
function nameProblem(
	name: string,
	names: readonly string[],
): "empty" | "tooLong" | "duplicate" | "tooMany" | null {
	if (!name) return "empty";
	if ([...name].length > OWNER_NAME_MAX_CHARS) return "tooLong";
	if (names.includes(name)) return "duplicate";
	if (names.length >= OWNER_NAMES_MAX) return "tooMany";
	return null;
}

function NamesForm({ settings }: { settings: OwnerMemorySettings }): ReactNode {
	const { t } = useTranslation();
	const put = usePutOwnerMemorySettings();
	const form = useFieldEdits({ names: settings.ownerNames });
	const { names } = form.value;
	const setNames = (next: string[]) => form.set("names", next);
	const [draft, setDraft] = useState("");
	const candidate = draft.trim();
	const problem = draft === "" ? null : nameProblem(candidate, names);
	const { dirty } = form;
	useUnsaved(dirty || candidate !== "");
	const add = () => {
		if (nameProblem(candidate, names)) return;
		setNames([...names, candidate]);
		setDraft("");
	};
	return (
		<GroupPanel>
			<FormField
				label={t("memoryPage.owner.settings.names")}
				aside={t("memoryPage.owner.settings.namesHint", {
					max: OWNER_NAMES_MAX,
					chars: OWNER_NAME_MAX_CHARS,
				})}
			>
				{(p) => (
					<div className="flex min-w-0 flex-wrap gap-2">
						<TextInput
							{...p}
							data-draft-kept=""
							value={draft}
							onChange={(e) => setDraft(e.target.value.replace(/[\r\n]/g, ""))}
							onKeyDown={(e) => {
								if (e.key === "Enter" && !isImeKeyEvent(e.nativeEvent)) {
									e.preventDefault();
									add();
								}
							}}
							placeholder={t("memoryPage.owner.settings.namePlaceholder")}
							autoComplete="off"
							spellCheck={false}
							className="min-w-0 flex-1 basis-48"
						/>
						<Button
							icon="plus"
							disabled={candidate === "" || problem !== null}
							onClick={add}
						>
							{t("memoryPage.owner.settings.addName")}
						</Button>
					</div>
				)}
			</FormField>
			{problem && problem !== "empty" && (
				<p className="text-err text-xs" role="alert">
					{t(`memoryPage.owner.settings.nameProblem.${problem}`, {
						max: OWNER_NAMES_MAX,
						chars: OWNER_NAME_MAX_CHARS,
					})}
				</p>
			)}
			{form.conflicts.length > 0 && (
				<FieldConflicts
					form={form}
					label={() => t("memoryPage.owner.settings.names")}
					show={(_, v) => v.join("\n")}
				/>
			)}
			<div className="flex flex-wrap items-center gap-2">
				{names.length === 0 ? (
					<p className="text-[12.5px] text-muted">
						{t("memoryPage.owner.settings.noNames")}
					</p>
				) : (
					<ul
						className="flex min-w-0 flex-1 flex-wrap gap-1.5"
						aria-label={t("memoryPage.owner.settings.names")}
					>
						{names.map((n) => (
							<li
								key={n}
								className="inline-flex h-7 max-w-full items-center gap-0.5 rounded-[9px] bg-inset pr-0.5 pl-2 text-sm"
							>
								<span className="min-w-0 truncate">{n}</span>
								<IconButton
									icon="close"
									box="xs"
									size={12}
									label={t("memoryPage.owner.settings.removeName", {
										name: n,
									})}
									onClick={() => setNames(names.filter((x) => x !== n))}
								/>
							</li>
						))}
					</ul>
				)}
				<Button
					variant="primary"
					className="ml-auto"
					busy={put.isPending}
					disabled={!dirty || form.conflicts.length > 0}
					onClick={() =>
						put.mutate(
							{ enabled: settings.enabled, ownerNames: names },
							{
								onSuccess: (saved) =>
									form.settle(form.edits, { names: saved.ownerNames }),
							},
						)
					}
				>
					{t("memoryPage.owner.settings.saveNames")}
				</Button>
			</div>
			<MemoryError step="ownerSaveSettings" error={put.error} />
		</GroupPanel>
	);
}

const endpointOf = (decide: OwnerMemoryDecideEndpoint | undefined) => ({
	baseUrl: decide?.baseUrl ?? DEFAULT_DECIDE_BASE_URL,
	model: decide?.model ?? DEFAULT_DECIDE_MODEL,
});

/** 判断模型（召回重排）：一组，标题旁标「可选」。 */
export function OwnerDecideCard({
	decide,
}: {
	decide: OwnerMemoryDecideEndpoint | undefined;
}): ReactNode {
	const { t } = useTranslation();
	const put = usePutOwnerMemoryDecideEndpoint();
	const del = useDeleteOwnerMemoryDecideEndpoint();
	const form = useFieldEdits(endpointOf(decide));
	const { baseUrl, model } = form.value;
	const [apiKey, setApiKey] = useState("");
	const busy = put.isPending || del.isPending;
	// 没配置过时预填的默认值不算改动
	useUnsaved(
		baseUrl.trim() !== (decide?.baseUrl ?? DEFAULT_DECIDE_BASE_URL) ||
			model.trim() !== (decide?.model ?? DEFAULT_DECIDE_MODEL) ||
			apiKey !== "",
	);
	const dirty =
		decide === undefined ||
		baseUrl.trim() !== decide.baseUrl ||
		model.trim() !== decide.model ||
		apiKey !== "";
	const canSave =
		dirty &&
		baseUrl.trim() !== "" &&
		model.trim() !== "" &&
		form.conflicts.length === 0;
	const save = () =>
		put.mutate(
			{
				baseUrl: baseUrl.trim(),
				model: model.trim(),
				// 留空 = 保留原 key（省略字段）；空串会清除 key，只由「清除 key」发出
				...(apiKey ? { apiKey } : {}),
			},
			{
				onSuccess: (saved) => {
					form.settle(form.edits, endpointOf(saved.decide));
					// 保存途中又填的 key 留着
					setApiKey((now) => (now === apiKey ? "" : now));
				},
			},
		);
	return (
		<Group
			title={t("memoryPage.owner.decide.title")}
			meta={t("memoryPage.owner.decide.optional")}
		>
			<GroupPanel>
				<form
					className="flex flex-col gap-3"
					data-testid="owner-decide-form"
					data-draft-kept=""
					onSubmit={(e) => {
						e.preventDefault();
						if (canSave && !busy) save();
					}}
				>
					<p className="text-[12.5px] text-muted leading-normal">
						{decide
							? t("memoryPage.owner.decide.configuredHint")
							: t("memoryPage.owner.decide.unsetHint")}
					</p>
					<div className="flex flex-wrap items-center gap-2">
						<span className="text-[12.5px] text-muted">
							{t("memoryPage.owner.decide.presets")}
						</span>
						{DECIDE_PRESETS.map((p) => (
							<Button
								key={p.id}
								size="sm"
								variant="ghost"
								pending={busy}
								onClick={() => {
									form.set("baseUrl", p.baseUrl);
									form.set("model", p.model);
								}}
							>
								{p.label}
							</Button>
						))}
					</div>
					<FormField label={t("memoryPage.owner.decide.baseUrl")}>
						{(p) => (
							<TextInput
								{...p}
								value={baseUrl}
								onChange={(e) => form.set("baseUrl", e.target.value)}
								inputMode="url"
								autoComplete="off"
								spellCheck={false}
								className="font-mono"
							/>
						)}
					</FormField>
					<FormField label={t("memoryPage.owner.decide.model")}>
						{(p) => (
							<TextInput
								{...p}
								value={model}
								onChange={(e) => form.set("model", e.target.value)}
								autoComplete="off"
								spellCheck={false}
								className="font-mono"
							/>
						)}
					</FormField>
					<FormField
						label={t("memoryPage.owner.decide.apiKey")}
						aside={
							decide?.hasKey
								? t("memoryPage.owner.decide.keySet")
								: t("memoryPage.owner.decide.keyUnset")
						}
					>
						{(p) => (
							<TextInput
								{...p}
								type="password"
								value={apiKey}
								onChange={(e) => setApiKey(e.target.value)}
								autoComplete="new-password"
								placeholder={
									decide?.hasKey
										? t("memoryPage.owner.decide.keyKeep")
										: t("memoryPage.owner.decide.keyEmpty")
								}
							/>
						)}
					</FormField>
					{form.conflicts.length > 0 && (
						<FieldConflicts
							form={form}
							label={(k) => t(`memoryPage.owner.decide.${k}`)}
						/>
					)}
					<div className="flex flex-wrap items-center justify-end gap-2">
						{decide?.hasKey && (
							<ConfirmButton
								label={t("memoryPage.owner.decide.clearKey")}
								confirmLabel={t("memoryPage.owner.decide.clearKeyConfirm")}
								disabled={busy}
								onConfirm={() =>
									put.mutate({
										baseUrl: decide.baseUrl,
										model: decide.model,
										apiKey: "",
									})
								}
							/>
						)}
						{decide && (
							<ConfirmButton
								label={t("memoryPage.owner.decide.delete")}
								confirmLabel={t("memoryPage.owner.decide.deleteConfirm")}
								disabled={busy}
								onConfirm={() => del.mutate()}
							/>
						)}
						<Button
							type="submit"
							variant="primary"
							pending={busy}
							disabled={!canSave}
						>
							{t("common.save")}
						</Button>
					</div>
					<MemoryError step="ownerSaveDecide" error={put.error} />
					<MemoryError step="ownerDeleteDecide" error={del.error} />
				</form>
			</GroupPanel>
		</Group>
	);
}
