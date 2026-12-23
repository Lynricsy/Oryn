/** 内容搜索的条件：查询词、区分大小写、正则、来源（当前工作区 / 某个提交）、仓库或提交、目录。 */
import type { KeyboardEvent, ReactNode } from "react";
import { useTranslation } from "react-i18next";
import type { ThreadRoots } from "../../lib/thread-files";
import type { SearchForm } from "../../state/content-search";
import { Icon } from "../ui/icons";
import { Select, TextInput } from "../ui/primitives";

function Chip({
	on,
	onClick,
	label,
	children,
}: {
	on: boolean;
	onClick: () => void;
	/** 图形按钮的名称 */
	label?: string;
	children: ReactNode;
}): ReactNode {
	return (
		<button
			type="button"
			aria-pressed={on}
			aria-label={label}
			title={label}
			onClick={onClick}
			className={`inline-flex h-[34px] shrink-0 items-center rounded-lg border px-2.5 text-xs transition-colors duration-150 ${on ? "border-accent/40 bg-accent-soft text-accent-ink" : "border-border text-muted hover:bg-hover hover:text-fg"}`}
		>
			{children}
		</button>
	);
}

const PLAIN = {
	// 搜索条件不是要保存的内容
	"data-leave-free": "",
	type: "text",
	autoComplete: "off",
	autoCapitalize: "off",
	autoCorrect: "off",
	spellCheck: false,
} as const;

export function SearchFields({
	form,
	onEdit,
	onKeyDown,
	listId,
	activeId,
	canCommit,
	baseRef,
	linked,
	commitNote,
}: {
	form: SearchForm;
	onEdit: (p: Partial<SearchForm>) => void;
	/** 查询框的按键：上下移动、Enter */
	onKeyDown: (e: KeyboardEvent<HTMLInputElement>) => void;
	listId: string;
	activeId?: string;
	/** 线程属于项目，才有镜像可搜 */
	canCommit: boolean;
	baseRef: string;
	linked: NonNullable<ThreadRoots["linked"]>;
	/** 搜提交时的说明：点开看到的是哪个版本 */
	commitNote: string;
}): ReactNode {
	const { t } = useTranslation();
	const fromCommit = form.source === "commit";
	const field = "min-w-0 flex-1 basis-32";
	return (
		<>
			<div className="flex shrink-0 items-center gap-2 pt-1">
				<TextInput
					{...PLAIN}
					role="combobox"
					aria-expanded="true"
					aria-controls={listId}
					aria-activedescendant={activeId}
					aria-label={t("contentSearch.query")}
					placeholder={t("contentSearch.query")}
					enterKeyHint="search"
					maxLength={4096}
					value={form.q}
					onChange={(e) => onEdit({ q: e.target.value })}
					onKeyDown={onKeyDown}
					onFocus={(e) => e.target.select()}
				/>
				<Chip
					on={form.matchCase}
					label={t("contentSearch.matchCase")}
					onClick={() => onEdit({ matchCase: !form.matchCase })}
				>
					Aa
				</Chip>
				<Chip
					on={form.regex}
					label={t("contentSearch.regex")}
					onClick={() => onEdit({ regex: !form.regex })}
				>
					.*
				</Chip>
			</div>
			<div className="flex shrink-0 flex-wrap items-center gap-2">
				<Chip on={!fromCommit} onClick={() => onEdit({ source: "workspace" })}>
					{t("contentSearch.workspace")}
				</Chip>
				{canCommit && (
					<Chip on={fromCommit} onClick={() => onEdit({ source: "commit" })}>
						{t("contentSearch.commit")}
					</Chip>
				)}
				{fromCommit ? (
					<span className={field}>
						<TextInput
							{...PLAIN}
							aria-label={t("contentSearch.commitRef")}
							placeholder={baseRef || t("contentSearch.commitRef")}
							value={form.commit}
							onChange={(e) => onEdit({ commit: e.target.value })}
						/>
					</span>
				) : (
					(linked.length > 0 || form.mount !== "") && (
						<Select
							className={field}
							aria-label={t("contentSearch.repo")}
							placeholder={form.mount}
							value={form.mount}
							options={[
								{ value: "", label: t("quickOpen.main") },
								...linked.map((l) => ({
									value: l.mountName,
									label: l.mountName,
								})),
							]}
							onChange={(mount) => onEdit({ mount })}
						/>
					)
				)}
				<span className={field}>
					<TextInput
						{...PLAIN}
						aria-label={t("contentSearch.path")}
						placeholder={t("contentSearch.pathPlaceholder")}
						value={form.path}
						onChange={(e) => onEdit({ path: e.target.value })}
					/>
				</span>
			</div>
			{form.regex && (
				<p className="shrink-0 text-muted text-xs">
					{t(
						fromCommit
							? "contentSearch.regexCommit"
							: "contentSearch.regexWorkspace",
					)}
				</p>
			)}
			{fromCommit && (
				<p className="flex shrink-0 items-start gap-1.5 text-warn text-xs">
					<Icon name="info" size={13} className="mt-0.5 shrink-0" />
					<span className="min-w-0 break-words">{commitNote}</span>
				</p>
			)}
		</>
	);
}
