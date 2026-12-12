/**
 * 设置 → Agent 里的模型选择（子 agent 的 `model`、`task.agentModelOverrides`，模型角色的 `modelRoles`，
 * 子 agent 的 advisor / prewalk）：都打开统一选择器（`ModelPicker free="pattern"`），目录里的对话模型可直接选，
 * 搜索框里也能写任何 omp 的模型模式（`provider/id`、通配、`:level` 后缀、逗号分隔的候选，经「使用 …」行提交）；
 * 给了 `roles` 时对象区列出 `@<role>`（引用角色模型）。`PatternPicker` 也供角色的失败回退链（`FallbackChainList`）使用。
 * 思考级别：检视栏按高亮项的模型能力列出级别，点一档 = 提交「该项的模式:级别」（如 `openai/gpt-5:high`）；
 * 值末尾的 `:level` 不算进选中项（`provider/id:high` 仍选中目录里的模型行），直接选模型行 = 去掉级别后缀。
 * - `ModelPatternInput`：单个值，外观同 `Select` 的触发按钮，选中即提交（未改动不提交），旁边的清除按钮提交空串；
 * - `ModelPatternList`：多个值（子 agent：从第一个可用的启动，失败时依次换用其后的），每项一枚可移除的标签，「添加」打开选择器，选中即追加一项。
 */
import { type ReactNode, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { chatModels, useModelCatalog } from "../../api/model-catalog-queries";
import { splitThinkingSuffix } from "../../lib/model-roles";
import { ModelField } from "../model-picker/ModelField";
import {
	customKey,
	entryKey,
	ModelPicker,
	modelKey,
	type PickerEntry,
	type PickerThinking,
	type PickTarget,
	targetKey,
} from "../model-picker/ModelPicker";
import { ModelPickerPopover } from "../model-picker/ModelPickerPopover";
import { Icon } from "../ui/icons";
import { Button, IconButton } from "../ui/primitives";

/** 模式选择器：`@role` 对象行 + 目录模型 + 任意模式的自由输入；选中项回调它的模式文本。 */
export function PatternPicker({
	value,
	roles,
	onPick,
}: {
	value: string;
	roles?: readonly string[];
	onPick(pattern: string): void;
}): ReactNode {
	const entries: PickerEntry[] = (roles ?? []).map((r) => ({
		key: `@${r}`,
		name: `@${r}`,
		face: <Icon name="user" size={14} />,
	}));
	const catalog = useModelCatalog();
	const bySelector = useMemo(
		() =>
			new Map(
				chatModels(catalog.data).map((m) => [`${m.provider}/${m.id}`, m]),
			),
		[catalog.data],
	);
	// 目录 id 可能字面以档位名结尾（如 `r/auto-router:low`）：整串在目录里就不切后缀
	const { base, level } = bySelector.has(value)
		? { base: value, level: undefined }
		: splitThinkingSuffix(value);
	// 选中行：`@role` → 对象行，目录里的 `provider/id` → 模型行，其余 → 自由输入
	const hit = bySelector.get(base);
	const selected = !base
		? undefined
		: base.startsWith("@")
			? entryKey(base)
			: hit
				? modelKey(hit)
				: customKey(base);
	const patternOf = (target: PickTarget): string =>
		target.kind === "entry"
			? target.entry.key
			: target.kind === "model"
				? target.model.selector
				: target.value;
	const thinking: PickerThinking = {
		// 选中项 = 当前值的级别；手填的模式 = 它自带的后缀；其余项未单独指定
		value: (target) =>
			targetKey(target) === selected
				? level
				: target.kind === "custom"
					? splitThinkingSuffix(target.value).level
					: undefined,
		// 只有手填的模式替换已有后缀；目录行与对象行的选择器是完整 id，直接追加
		onChange: (target, next) =>
			onPick(
				`${target.kind === "custom" ? splitThinkingSuffix(target.value).base : patternOf(target)}:${next}`,
			),
	};
	return (
		<ModelPicker
			free="pattern"
			entries={entries}
			selected={selected}
			thinking={thinking}
			onPick={(target) => onPick(patternOf(target))}
		/>
	);
}

export function ModelPatternInput({
	value,
	onCommit,
	label,
	placeholder,
	roles,
	disabled,
}: {
	/** 当前值（未设置为空串） */
	value: string;
	/** 提交去空白后的值；空串表示清除 */
	onCommit(next: string): void;
	/** 无障碍名称（触发按钮的 aria-label） */
	label: string;
	placeholder?: string;
	roles?: readonly string[];
	disabled?: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const current = value.trim();
	return (
		<div className="flex min-w-0 flex-1 items-center gap-1.5">
			<ModelField
				aria-label={label}
				title={label}
				value={current}
				placeholder={placeholder}
				disabled={disabled}
			>
				{(close) => (
					<PatternPicker
						value={current}
						roles={roles}
						onPick={(picked) => {
							close();
							const next = picked.trim();
							if (next !== current) onCommit(next);
						}}
					/>
				)}
			</ModelField>
			{current && (
				<IconButton
					icon="close"
					label={t("agentPages.models.clear", { label })}
					disabled={disabled}
					onClick={() => onCommit("")}
				/>
			)}
		</div>
	);
}

export function ModelPatternList({
	value,
	onChange,
	label,
	roles,
	disabled,
}: {
	value: readonly string[];
	/**
	 * 增删以更新函数发出，调用方在最新列表上执行（写入排队时界面上的 `value` 可能已过期）；
	 * 更新函数返回 null 表示无改动。
	 */
	onChange(update: (prev: readonly string[]) => string[] | null): void;
	/** 「添加」按钮的无障碍名称 */
	label: string;
	roles?: readonly string[];
	disabled?: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const [open, setOpen] = useState(false);
	const add = (picked: string) => {
		setOpen(false);
		const next = picked.trim();
		if (next)
			onChange((prev) => (prev.includes(next) ? null : [...prev, next]));
	};
	return (
		<div className="flex flex-col gap-1.5">
			{value.length > 0 && (
				<ul className="flex flex-wrap gap-1">
					{value.map((m) => (
						<li
							key={m}
							className="inline-flex h-6 max-w-full items-center gap-0.5 rounded-xs border border-border bg-raised pr-0.5 pl-2 font-mono text-xs"
						>
							<span className="min-w-0 truncate" title={m}>
								{m}
							</span>
							<IconButton
								icon="close"
								box="xs"
								size={11}
								label={t("agentPages.models.remove", { model: m })}
								disabled={disabled}
								onClick={() =>
									onChange((prev) =>
										prev.includes(m) ? prev.filter((v) => v !== m) : null,
									)
								}
							/>
						</li>
					))}
				</ul>
			)}
			<div className="relative inline-flex self-start">
				<Button
					icon="plus"
					aria-label={label}
					aria-haspopup="dialog"
					aria-expanded={open}
					disabled={disabled}
					onClick={() => setOpen((v) => !v)}
				>
					{t("agentPages.models.add")}
				</Button>
				{open && (
					<ModelPickerPopover title={label} onClose={() => setOpen(false)}>
						<PatternPicker value="" roles={roles} onPick={add} />
					</ModelPickerPopover>
				)}
			</div>
		</div>
	);
}
