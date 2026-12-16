/** 视图外壳的共享类名：声明式视图、HTML 视图与生成中的占位用同一个外壳、标题与说明。 */

/** 外壳：保留一圈细描边，块内不再描边（见 index.css 的 `.view-wash`）。 */
export const VIEW_SHELL =
	"@container flex w-full min-w-0 flex-col gap-3 rounded-lg border border-border p-4";
export const VIEW_HEAD = "flex flex-col gap-0.5";
export const VIEW_TITLE =
	"m-0 text-balance font-medium text-fg text-sm leading-5";
export const VIEW_DESC = "m-0 text-muted text-xs leading-5";
