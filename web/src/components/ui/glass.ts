/** 页头两侧的圆形玻璃钮（侧栏开关、视图菜单），44px 触控尺寸。 */
export const ROUND_GLASS =
	"glass relative inline-grid h-11 w-11 shrink-0 place-items-center rounded-full text-fg transition-[scale] duration-150 active:scale-95";
/** `ROUND_GLASS` 的原生接管版：去掉玻璃、整件透明（原生在同一位置画），仍占位、仍可命中。 */
export const ROUND_GLASS_HIDDEN = `${ROUND_GLASS.replace(/^glass /, "")} opacity-0`;
