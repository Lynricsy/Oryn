/**
 * 角色的失败回退链（omp `retry.fallbackChains.<role>`）：有序列表，可添加、移除、上下移。
 * 候选来自中央模型目录；搜索框里也能手填 `provider/model`、`provider/*`（同名模型换服务商）或 `@role`。
 * 不在目录里的条目只给警告、照样保存（Core 运行时会跳过解析不到的条目）。
 */
import type { ReactNode } from "react";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import {
	findCatalogModel,
	type ModelCatalog,
	useModelCatalog,
} from "../../api/model-catalog-queries";
import { ModelPickerPopover } from "../model-picker/ModelPickerPopover";
import { Icon } from "../ui/icons";
import { Button, IconButton } from "../ui/primitives";
import { PatternPicker } from "./ModelPatternInput";

/** Core 的模型种类角色（`config/model-roles.ts` 的 `KIND_ROLE_IDS`）：它们的链经 `resolveRoleChain` 展开 `@role`。 */
const KIND_ROLES: Record<string, true> = {
	image: true,
	web: true,
	speech: true,
	dictation: true,
	judge: true,
};

export type FallbackIssue =
	| "unknownModel"
	| "unknownProvider"
	| "unknownRole"
	| "roleAlias";

/**
 * 一条回退项的问题（只用于警告，不拦保存）：
 * - `@role`：会话请求失败时 Core 按 `provider/id` 解析回退项（`parseRetryFallbackSelector`），`@role` 会被跳过；
 *   只有模型种类角色的链经 `resolveRoleChain` 展开它，此时只查角色是否存在；
 * - `provider/*`：目录里没有这个服务商；
 * - 其余：目录里没有这个模型（`:档位` 后缀不算进模型）。目录还没读到时不判。
 */
export function fallbackEntryIssue(
	entry: string,
	ctx: {
		catalog: ModelCatalog | undefined;
		roles: readonly string[];
		/** 回退链所属的角色 */
		owner: string;
	},
): FallbackIssue | undefined {
	if (entry.startsWith("@")) {
		if (!Object.hasOwn(KIND_ROLES, ctx.owner)) return "roleAlias";
		const role = entry.slice(1).replace(/:[^:]*$/, "");
		return ctx.roles.includes(role) ? undefined : "unknownRole";
	}
	if (!ctx.catalog) return undefined;
	if (entry.endsWith("/*")) {
		const provider = entry.slice(0, entry.indexOf("/"));
		return ctx.catalog.models.some((m) => m.provider === provider)
			? undefined
			: "unknownProvider";
	}
	return findCatalogModel(ctx.catalog, entry) ? undefined : "unknownModel";
}

/** 把第 `from` 项与相邻项交换（`dir` 为 -1 上移、1 下移）；越界返回 null。 */
function swap(list: readonly string[], item: string, dir: -1 | 1) {
	const from = list.indexOf(item);
	const to = from + dir;
	if (from < 0 || to < 0 || to >= list.length) return null;
	const next = [...list];
	next[from] = list[to] as string;
	next[to] = item;
	return next;
}

export function FallbackChainList({
	owner,
	value,
	onChange,
	label,
	roles,
	disabled,
}: {
	/** 回退链所属的角色 */
	owner: string;
	value: readonly string[];
	/**
	 * 改动以更新函数发出，调用方在最新列表上执行（写入排队时界面上的 `value` 可能已过期）；
	 * 返回 null 表示无改动，返回空列表表示删掉这个键。
	 */
	onChange(update: (prev: readonly string[]) => string[] | null): void;
	/** 「添加」按钮的无障碍名称 */
	label: string;
	/** 选择器对象区列出的 `@role`，也用来检查 `@role` 是否存在 */
	roles: readonly string[];
	disabled?: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const catalog = useModelCatalog();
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
				<ol
					data-testid="fallback-chain"
					className="flex flex-col divide-y divide-border rounded-sm border border-border"
				>
					{value.map((entry, i) => {
						const issue = fallbackEntryIssue(entry, {
							catalog: catalog.data,
							roles,
							owner,
						});
						const name = findCatalogModel(catalog.data, entry)?.name;
						return (
							<li
								key={entry}
								data-fallback={entry}
								className="flex min-w-0 items-start gap-2 py-1 pr-1 pl-2.5"
							>
								{/* 首行与按钮同高（h-7），序号、选择器与按钮居中对齐；警告另起一行 */}
								<span className="w-4 shrink-0 text-right font-mono text-faint text-xs/7 tabular-nums">
									{i + 1}
								</span>
								<div className="flex min-w-0 flex-1 flex-col">
									<span className="flex min-w-0 items-baseline gap-2">
										{/* 选择器优先完整显示，目录名先让出空间 */}
										<span
											className="max-w-full shrink-0 truncate font-mono text-xs/7"
											title={entry}
										>
											{entry}
										</span>
										{name && (
											<span className="min-w-0 truncate text-faint text-xs/7">
												{name}
											</span>
										)}
									</span>
									{issue && (
										<span
											role="status"
											className="-mt-1 mb-1 flex items-start gap-1 text-warn-ink text-xs"
										>
											<Icon
												name="alert"
												size={12}
												className="mt-0.5 shrink-0"
											/>
											{t(`agentPages.roles.fallbackIssue.${issue}`)}
										</span>
									)}
								</div>
								<span className="flex shrink-0 items-center">
									<IconButton
										icon="chevronUp"
										box="sm"
										size={14}
										label={t("agentPages.roles.fallbackMoveUp", {
											model: entry,
										})}
										disabled={disabled || i === 0}
										onClick={() => onChange((prev) => swap(prev, entry, -1))}
									/>
									<IconButton
										icon="chevronDown"
										box="sm"
										size={14}
										label={t("agentPages.roles.fallbackMoveDown", {
											model: entry,
										})}
										disabled={disabled || i === value.length - 1}
										onClick={() => onChange((prev) => swap(prev, entry, 1))}
									/>
									<IconButton
										icon="close"
										box="sm"
										size={14}
										label={t("agentPages.models.remove", { model: entry })}
										disabled={disabled}
										onClick={() =>
											onChange((prev) =>
												prev.includes(entry)
													? prev.filter((v) => v !== entry)
													: null,
											)
										}
									/>
								</span>
							</li>
						);
					})}
				</ol>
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
					{t("agentPages.roles.fallbackAdd")}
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
