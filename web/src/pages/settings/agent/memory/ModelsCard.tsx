/**
 * 「模型」分组（T1、U2、T3、R16）：五种用途各选一个模型与思考档位，「默认」必选，其余对象区有「跟随默认」（连同档位）。
 * 每个用途是一个模型字段（`ModelField`），点开统一选择器；候选是控制面给的 `options`（中央模型目录里的对话模型，
 * 上游协议由控制面判定，写在行尾；思考档位是 Core 报告的）；不能用于 Hindsight 的置灰并写明原因；已不在目录里的旧值
 * 是一条不可选的对象行。思考档位在检视栏里选：改已选中模型的档位 = 就地改草稿；点别的模型的档位 = 连同档位换过去；
 * 直接选模型行 = 换模型、不单独指定档位。中转经 Core 网关，档位由 Core 换成上游自己的思考参数，换模型不用重启 Hindsight。
 * 已部署的 `.env` 还是旧版（按模型协议写）时，给出要改进 `.env` 的片段、「需要重启 Hindsight」与「我已重启」。
 */
import { type ReactNode, useMemo } from "react";
import { useTranslation } from "react-i18next";
import {
	MEMORY_PURPOSES,
	type MemoryModels,
	type MemoryPurpose,
	useConfirmMemoryModelsDeployed,
	useMemoryModels,
	usePutMemoryModels,
} from "../../../../api/memory-queries";
import { ModelField } from "../../../../components/model-picker/ModelField";
import {
	entryKey,
	ModelPicker,
	modelKey,
	type PickerEntry,
} from "../../../../components/model-picker/ModelPicker";
import { GroupNote } from "../../../../components/settings/agent-config-ui";
import { FieldConflicts } from "../../../../components/settings/FieldConflicts";
import { CopyButton } from "../../../../components/ui/CopyButton";
import { Badge, Callout } from "../../../../components/ui/data";
import { Icon } from "../../../../components/ui/icons";
import { Button } from "../../../../components/ui/primitives";
import { Skeleton } from "../../../../components/ui/QueryState";
import {
	FormField,
	Group,
	GroupPanel,
} from "../../../../components/ui/workbench";
import { useFieldEdits } from "../../../../lib/field-edits";
import { useUnsaved } from "../../../../lib/leave-page";
import type { PickerModel } from "../../../../lib/model-picker";
import { MemoryError } from "./errors";

/** 一个用途的草稿：model 是 `optionKey`，空串 = 跟随默认（「默认」用途里表示尚未选择）；thinking 空 = 不单独指定。 */
interface DraftItem {
	model: string;
	thinking?: string;
}
type Draft = Record<MemoryPurpose, DraftItem>;
/** 选择器对象区：「跟随默认」与已不在目录里的旧值。 */
const FOLLOW = "follow";
const MISSING = "missing";

function optionKey(providerKey: string, modelId: string): string {
	return JSON.stringify([providerKey, modelId]);
}

function draftOf(models: MemoryModels): Draft {
	const d = {} as Draft;
	for (const p of MEMORY_PURPOSES) {
		const c = models.items.find((i) => i.purpose === p);
		d[p] =
			c && !c.followsDefault && c.providerKey && c.modelId
				? {
						model: optionKey(c.providerKey, c.modelId),
						thinking: c.thinkingLevel,
					}
				: { model: "" };
	}
	return d;
}

export function ModelsCard(): ReactNode {
	const { t } = useTranslation();
	const q = useMemoryModels();
	return (
		<Group id="memory-models" title={t("memoryPage.models.title")}>
			<MemoryError step="loadModels" query={q} />
			{q.isPending ? (
				<Skeleton variant="block" height={280} />
			) : q.isLoadingError ? null : (
				<ModelsForm models={q.data} />
			)}
		</Group>
	);
}

function ModelsForm({ models }: { models: MemoryModels }): ReactNode {
	const { t } = useTranslation();
	const put = usePutMemoryModels();
	const confirm = useConfirmMemoryModelsDeployed();
	const saved = useMemo(() => draftOf(models), [models]);
	const form = useFieldEdits(saved);
	const draft = form.value;
	// 控制面的候选 → 选择器的模型行。候选来自目录的对话模型，provider/id 本应唯一；万一重复只留第一条，
	// 免得选择器里出现两行同键的模型
	const byKey = useMemo(() => {
		const m = new Map<string, PickerModel>();
		for (const o of models.options) {
			const key = optionKey(o.providerKey, o.modelId);
			if (m.has(key)) continue;
			m.set(key, {
				provider: o.providerKey,
				id: o.modelId,
				name: o.name,
				selector: `${o.providerKey}/${o.modelId}`,
				unavailable: o.family
					? undefined
					: (o.reason ?? t("memoryPage.models.unknownReason")),
				note: o.family ? t(`memoryPage.family.${o.family}`) : undefined,
				thinking: o.thinking,
			});
		}
		return m;
	}, [models.options, t]);
	const pickerModels = useMemo(() => [...byKey.values()], [byKey]);
	const { dirty } = form;
	useUnsaved(dirty);
	const unavailable = models.options.filter((o) => !o.family).length;
	const restart = models.items.filter((i) => i.needsRestart);
	const defaultName = byKey.get(draft.default.model)?.name;
	const followName = defaultName
		? t("memoryPage.models.followNamed", { name: defaultName })
		: t("memoryPage.models.follow");

	// 只交改过的用途
	const save = () =>
		put.mutate(
			MEMORY_PURPOSES.filter((purpose) => form.edits[purpose]).map(
				(purpose) => {
					const { model, thinking } = draft[purpose];
					if (!model) return { purpose };
					const [providerKey, modelId] = JSON.parse(model) as [string, string];
					return { purpose, providerKey, modelId, thinkingLevel: thinking };
				},
			),
			{ onSuccess: (next) => form.settle(form.edits, draftOf(next)) },
		);

	return (
		<>
			<GroupPanel>
				<div
					data-draft-kept=""
					className="grid grid-cols-1 gap-3 sm:grid-cols-2"
				>
					{MEMORY_PURPOSES.map((purpose) => {
						const choice = models.items.find((i) => i.purpose === purpose);
						const { model: value, thinking } = draft[purpose];
						const model = value ? byKey.get(value) : undefined;
						const follows = value === "" && purpose !== "default";
						// 草稿里的旧值已不在候选里（模型从目录消失）
						const missingId =
							value !== "" && !model ? choice?.modelId : undefined;
						const missing = missingId
							? t("memoryPage.models.missing", { name: missingId })
							: undefined;
						const entries: PickerEntry[] = [
							...(purpose === "default"
								? []
								: [
										{
											key: FOLLOW,
											name: followName,
											face: <Icon name="link" size={14} />,
										},
									]),
							...(missingId
								? [
										{
											key: MISSING,
											name: missingId,
											face: <Icon name="alert" size={14} />,
											problem: missing,
										},
									]
								: []),
						];
						const selected = follows
							? entryKey(FOLLOW)
							: model
								? modelKey(model)
								: missing
									? entryKey(MISSING)
									: undefined;
						return (
							<div key={purpose} data-purpose={purpose}>
								<FormField
									label={
										<span className="inline-flex flex-wrap items-center gap-1.5">
											{t(`memoryPage.purpose.${purpose}`)}
											{choice?.family && (
												<Badge>{t(`memoryPage.family.${choice.family}`)}</Badge>
											)}
											{choice?.needsRestart && (
												<Badge tone="warn" icon="alert">
													{t("memoryPage.models.needsRestartBadge")}
												</Badge>
											)}
										</span>
									}
									aside={t(`memoryPage.purposeHint.${purpose}`)}
								>
									{(p) => (
										<ModelField
											{...p}
											title={t(`memoryPage.purpose.${purpose}`)}
											value={
												model
													? `${model.selector}${thinking ? `:${thinking}` : ""}`
													: ""
											}
											models={pickerModels}
											display={follows ? followName : missing}
											placeholder={t("memoryPage.models.pick")}
										>
											{(close) => (
												<ModelPicker
													entries={entries}
													models={pickerModels}
													selected={selected}
													thinking={{
														value: (target) =>
															target.kind === "model" &&
															modelKey(target.model) === selected
																? thinking
																: undefined,
														// 已选中模型：就地改档位；别的模型：连同档位换过去并收起
														onChange: (target, level) => {
															if (target.kind !== "model") return;
															form.set(purpose, {
																model: optionKey(
																	target.model.provider,
																	target.model.id,
																),
																thinking: level,
															});
															if (modelKey(target.model) !== selected) close();
														},
													}}
													onPick={(target) => {
														const next =
															target.kind === "model"
																? optionKey(
																		target.model.provider,
																		target.model.id,
																	)
																: target.kind === "entry" &&
																		target.entry.key === FOLLOW
																	? ""
																	: undefined;
														if (next === undefined) return;
														form.set(purpose, { model: next });
														close();
													}}
												/>
											)}
										</ModelField>
									)}
								</FormField>
							</div>
						);
					})}
				</div>
				{form.conflicts.length > 0 && (
					<FieldConflicts
						form={form}
						label={(k) => t(`memoryPage.purpose.${k}`)}
						show={(_, v) =>
							v.model
								? `${byKey.get(v.model)?.name ?? v.model}${v.thinking ? ` · ${v.thinking}` : ""}`
								: followName
						}
					/>
				)}
				<div className="flex flex-wrap items-center justify-end gap-2">
					{dirty && (
						<Button variant="ghost" onClick={form.reset}>
							{t("common.cancel")}
						</Button>
					)}
					<Button
						variant="primary"
						busy={put.isPending}
						disabled={
							!dirty || draft.default.model === "" || form.conflicts.length > 0
						}
						onClick={save}
					>
						{t("common.save")}
					</Button>
				</div>
			</GroupPanel>
			<MemoryError step="saveModels" error={put.error} />
			{restart.length > 0 && (
				<Callout
					tone="warn"
					role="status"
					title={t("memoryPage.models.needsRestart")}
				>
					<div className="flex flex-col gap-2">
						<p>
							{t("memoryPage.models.needsRestartHint", {
								purposes: restart
									.map((i) => t(`memoryPage.purpose.${i.purpose}`))
									.join(t("memoryPage.listSep")),
							})}
						</p>
						{models.envSnippet && (
							<div className="flex flex-col gap-1 text-fg">
								<div className="flex justify-end">
									<CopyButton
										text={models.envSnippet}
										label={t("common.copy")}
									/>
								</div>
								<pre
									data-testid="memory-env-snippet"
									className="overflow-auto whitespace-pre rounded-[11px] bg-inset px-3 py-2 font-mono text-xs"
								>
									{models.envSnippet}
								</pre>
							</div>
						)}
						<div>
							<Button
								size="sm"
								variant="primary"
								busy={confirm.isPending}
								onClick={() => confirm.mutate()}
							>
								{t("memoryPage.models.restarted")}
							</Button>
						</div>
						<MemoryError step="confirmDeployed" error={confirm.error} />
					</div>
				</Callout>
			)}
			<GroupNote>
				{t("memoryPage.models.hint")}
				{unavailable > 0 &&
					` ${t("memoryPage.models.unavailable", { n: unavailable })}`}
			</GroupNote>
		</>
	);
}
