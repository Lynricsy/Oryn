/** 页头两侧的圆形玻璃钮（侧栏开关、视图菜单），44px 触控尺寸。 */
export const ROUND_GLASS =
	"glass relative inline-grid h-11 w-11 shrink-0 place-items-center rounded-full text-fg transition-[scale] duration-150 active:scale-95";
/** 页头右侧并排两枚图标钮的玻璃胶囊（Bot 主线、Bot 房间），与圆钮同高；玻璃由调用方加 `glass`。 */
export const GLASS_PILL = "flex h-11 shrink-0 items-center rounded-full px-1";
/** `GLASS_PILL` 里的图标钮：52 宽、40 高，两枚之间留出呼吸感（同 iOS 系统工具栏的玻璃胶囊）。 */
export const GLASS_PILL_BTN =
	"relative inline-grid h-10 w-[52px] place-items-center rounded-full text-fg transition-colors duration-150 hover:bg-hover";
/** `ROUND_GLASS` 的原生接管版：去掉玻璃、整件透明（原生在同一位置画），仍占位、仍可命中。 */
export const ROUND_GLASS_HIDDEN = `${ROUND_GLASS.replace(/^glass /, "")} opacity-0`;
