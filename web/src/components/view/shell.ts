/**
 * 视图外壳的共享类名：声明式视图、HTML 视图与生成中的占位用同一块瓷面（见 index.css 的 `.view-shell`）、标题与说明。
 * 声明式视图自己分出页头 / 正文 / 卡底三段并各自留白，用 `VIEW_SURFACE`；其余直接用带内边距的 `VIEW_SHELL`。
 */

/** 瓷面本身：微浮的面板、一圈极淡的描边，按自身宽度做容器查询。 */
export const VIEW_SURFACE =
	"view-shell @container flex w-full min-w-0 flex-col";
/** 带内边距的外壳（HTML 视图、生成中的占位）。 */
export const VIEW_SHELL = `${VIEW_SURFACE} gap-3 p-4.5`;
export const VIEW_HEAD = "flex min-w-0 flex-col gap-px";
export const VIEW_TITLE =
	"m-0 text-balance font-semibold text-[0.875rem] text-fg leading-5 tracking-[-0.005em]";
export const VIEW_DESC = "m-0 text-muted text-xs leading-[1.125rem]";
