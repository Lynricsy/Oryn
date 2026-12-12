/**
 * 输入托盘的思考档位光效：选中 max / persistent 的瞬间在整块托盘上放一次光（纯装饰，读屏不可见、不接点击）。
 * max 是一层暖色光从托盘底边亮起再褪去；persistent 是一颗彗星沿托盘描边绕行一整圈，同时托盘内外泛起专属色辉光。
 * 样式在 index.css 的 `.lv-aura*`；父元素须定位并带圆角（线程页的 `.glass-dock` 托盘）。
 */
import { memo, type ReactNode } from "react";
import { useShallow } from "zustand/react/shallow";
import { useThread } from "../../state/stores";
import { type LevelBurst, useLevelBurst } from "../ui/ThinkingDial";

/**
 * 线程里「刚选中 max / persistent」的爆发：盯配置的级别（不是 auto 每轮挑出来的级别），且要求它已实际生效——
 * 模型不支持 persistent、omp 把它落到别的档位时不放。输入坞的级别按钮与托盘光效共用这一份判断。
 */
export function useThinkingBurst(threadId: string): LevelBurst {
	const s = useThread(
		threadId,
		useShallow((s) => {
			const st = s.state;
			// 兼容 omp 19.2.0 上游字段（configuredThinkingLevel）与旧 Core 字段（thinkingConfigured），同 ModelChip
			const configured =
				st?.thinkingConfigured ??
				st?.configuredThinkingLevel ??
				st?.thinkingLevel;
			return {
				loaded: st !== undefined,
				level: configured === st?.thinkingLevel ? configured : undefined,
			};
		}),
	);
	return useLevelBurst(s.level, s.loaded);
}

export const ThinkingAura = memo(function ThinkingAura({
	threadId,
}: {
	threadId: string;
}): ReactNode {
	const burst = useThinkingBurst(threadId);
	if (!burst.kind) return null;
	return (
		<span
			key={burst.n}
			aria-hidden
			data-testid="thinking-aura"
			data-kind={burst.kind}
			className={`lv-aura lv-aura-${burst.kind}`}
		>
			<span className="lv-aura-glow" />
			{burst.kind === "persistent" && <span className="lv-aura-ring" />}
		</span>
	);
});
