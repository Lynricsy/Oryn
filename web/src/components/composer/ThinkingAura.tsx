/**
 * 输入托盘的思考档位光效：选中 max / persistent 的瞬间整块输入框放一次特效（纯装饰，读屏不可见、不接点击）。
 * 特效从级别按钮的位置发出（量出按钮中心写进 --ox / --oy），铺满整块托盘：
 * - max「点燃」：一团暖光从按钮处漫开、热浪从托盘底部升起，余烬沿整个宽度向上飘散，外沿泛起暖光；
 * - persistent「跃迁」：两道冲击波从按钮扩散到整块托盘，紫青极光在托盘里流动，一束光斜扫而过，
 *   星尘四处闪烁，一排光迹从按钮方向向左掠过（长时间持续工作的意象），外沿泛起专属色辉光。
 * 样式在 index.css 的 `.lv-aura*`；父元素须定位并带圆角（线程页的 `.glass-dock` 托盘），
 * 级别按钮带 `data-thinking-trigger`（ThinkingMenu）。
 */
import {
	type CSSProperties,
	memo,
	type ReactNode,
	useLayoutEffect,
	useRef,
} from "react";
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

/** 黄金分割步进：粒子沿宽度、高度散得均匀又不成行，且每次渲染位置固定（不在渲染里取随机数）。 */
const PHI = 0.618034;

/** max 的余烬：横向位置 %、尺寸 px、横向漂移 px、上升高度 px、时长 ms、延迟 ms。 */
const EMBERS = Array.from({ length: 18 }, (_, i) => ({
	x: ((i * PHI) % 1) * 94 + 3,
	s: 2 + (i % 3),
	dx: ((i % 5) - 2) * 10,
	rise: 55 + ((i * 37) % 70),
	dur: 900 + ((i * 53) % 500),
	delay: 80 + ((i * 47) % 420),
}));

/** persistent 的星尘：位置 %、尺寸 px、延迟 ms、是否用副色。 */
const STARS = Array.from({ length: 24 }, (_, i) => ({
	x: (((i + 0.5) * PHI) % 1) * 94 + 3,
	y: ((i * 0.414214 + 0.1) % 1) * 82 + 9,
	s: 2 + (i % 3),
	delay: 250 + ((i * 71) % 1400),
	alt: i % 3 === 0,
}));

/** persistent 的光迹：纵向位置 %、长度 px、时长 ms、延迟 ms、是否用副色。 */
const STREAKS = Array.from({ length: 10 }, (_, i) => ({
	y: 8 + ((i * PHI) % 1) * 84,
	w: 50 + ((i * 29) % 110),
	dur: 620 + ((i * 61) % 380),
	delay: 150 + ((i * 97) % 760),
	alt: i % 2 === 1,
}));

function vars(v: Record<string, string | number>): CSSProperties {
	return Object.fromEntries(
		Object.entries(v).map(([k, x]) => [`--${k}`, x]),
	) as CSSProperties;
}

export const ThinkingAura = memo(function ThinkingAura({
	threadId,
}: {
	threadId: string;
}): ReactNode {
	const burst = useThinkingBurst(threadId);
	const fillRef = useRef<HTMLSpanElement>(null);
	// 每次爆发（key 换新、元素重挂）后、绘制前量一次级别按钮的位置，特效从那里发出；找不到按钮时用样式里的默认位置
	// biome-ignore lint/correctness/useExhaustiveDependencies: burst.n 变化即重挂，需要重新测量
	useLayoutEffect(() => {
		const fill = fillRef.current;
		const trigger = fill
			?.closest(".lv-aura")
			?.parentElement?.querySelector("[data-thinking-trigger]");
		if (!fill || !trigger) return;
		const a = fill.getBoundingClientRect();
		const b = trigger.getBoundingClientRect();
		fill.style.setProperty("--ox", `${b.left + b.width / 2 - a.left}px`);
		fill.style.setProperty("--oy", `${b.top + b.height / 2 - a.top}px`);
	}, [burst.n]);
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
			<span ref={fillRef} className="lv-aura-fill">
				{burst.kind === "max" ? (
					<>
						<span className="lv-heat" />
						<span className="lv-bloom" />
						{EMBERS.map((e) => (
							<span
								key={e.x}
								className="lv-ember"
								style={vars({
									x: `${e.x}%`,
									s: `${e.s}px`,
									dx: `${e.dx}px`,
									rise: `${e.rise}px`,
									dur: `${e.dur}ms`,
									delay: `${e.delay}ms`,
								})}
							/>
						))}
					</>
				) : (
					<>
						<span className="lv-aurora" />
						<span className="lv-ripple" />
						<span className="lv-ripple lv-ripple-2" />
						<span className="lv-sheen" />
						{STREAKS.map((s) => (
							<span
								key={s.y}
								className={`lv-streak ${s.alt ? "lv-alt" : ""}`}
								style={vars({
									y: `${s.y}%`,
									w: `${s.w}px`,
									dur: `${s.dur}ms`,
									delay: `${s.delay}ms`,
								})}
							/>
						))}
						{STARS.map((s) => (
							<span
								key={s.x}
								className={`lv-star ${s.alt ? "lv-alt" : ""}`}
								style={vars({
									x: `${s.x}%`,
									y: `${s.y}%`,
									s: `${s.s}px`,
									delay: `${s.delay}ms`,
								})}
							/>
						))}
					</>
				)}
			</span>
		</span>
	);
});
