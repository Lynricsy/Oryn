/** 内容搜索的结果：按文件分组，每条命中一行（行号 + 片段）；焦点留在查询框，选项用 aria-activedescendant 表示。 */
import { memo, type ReactNode } from "react";
import { matchPreview } from "../../lib/match-preview";
import type { ContentSearchResult } from "../../lib/search-api";
import { FileTypeIcon } from "../ui/FileTypeIcon";

export const SearchResults = memo(function SearchResults({
	result,
	hitLength,
	active,
	listId,
	disabled,
	onOpen,
	onActive,
}: {
	result: ContentSearchResult;
	/** 高亮的长度：普通文本即查询词长度，正则给 0 */
	hitLength: number;
	/** 高亮的是全部命中里的第几条 */
	active: number;
	listId: string;
	disabled: boolean;
	onOpen: (path: string, line: number) => void;
	onActive: (i: number) => void;
}): ReactNode {
	let index = -1;
	return result.files.map((f) => {
		const slash = f.path.lastIndexOf("/");
		const name = f.path.slice(slash + 1);
		return (
			// biome-ignore lint/a11y/useSemanticElements: listbox 里的选项分组（WAI-ARIA group），不是表单的 fieldset
			<div key={f.path} role="group" aria-label={f.path} className="pb-2">
				<div
					title={f.path}
					className="sticky top-0 z-[1] flex h-7 items-center gap-2 bg-panel px-2 text-xs"
				>
					<FileTypeIcon name={name} size={14} />
					<span className="max-w-[70%] shrink-0 truncate font-semibold text-fg">
						{name}
					</span>
					<span className="min-w-0 flex-1 truncate text-muted">
						{slash > 0 ? f.path.slice(0, slash) : ""}
					</span>
					<span className="shrink-0 text-faint tabular-nums">
						{f.matches.length}
					</span>
				</div>
				{f.matches.map((m) => {
					index++;
					const i = index;
					const selected = i === active;
					const p = matchPreview(m.text, m.col, hitLength);
					return (
						<button
							key={m.line}
							id={`${listId}-${i}`}
							type="button"
							role="option"
							tabIndex={-1}
							aria-selected={selected}
							disabled={disabled}
							onMouseDown={(e) => e.preventDefault()}
							onPointerMove={() => {
								if (!selected) onActive(i);
							}}
							onClick={() => onOpen(f.path, m.line)}
							className={`flex h-8 w-full items-center gap-2.5 rounded-md px-2 text-left pointer-coarse:h-10 font-mono text-xs ${selected ? "bg-hover" : ""}`}
						>
							<span className="min-w-8 shrink-0 text-right text-faint tabular-nums">
								{m.line}
							</span>
							<span className="min-w-0 truncate whitespace-pre text-muted">
								{p.before}
								{p.hit && (
									<mark className="rounded-[3px] bg-accent-soft text-fg">
										{p.hit}
									</mark>
								)}
								{p.after}
							</span>
						</button>
					);
				})}
			</div>
		);
	});
});
