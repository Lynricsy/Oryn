/**
 * 思考级别圆圈（哈维球）：外圈 1.5px 描边，内部从 12 点方向顺时针填扇形，
 * off → xhigh 依次 0%、20%、40%、60%、80%、100%；max 画成火苗，persistent 画成绕核心运行的彗星（长时自主模式）。
 * 14px 下扇形每级相差 72°，相邻两级的轮廓差别比「水位」明显（水位低档面积太小，60%/80% 只差 2px 高）。
 * 选中 max / persistent 的瞬间另有一次爆发特效（`useLevelBurst` + `LevelBurstFx`），persistent 的更盛大；样式在 index.css 的 `.lv-*`。
 */
import { type CSSProperties, type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import { Icon } from "./icons";
import { Menu, type MenuItem } from "./primitives";

/** 能画成圆圈的级别（omp `ThinkingLevel` 去掉 inherit、max、persistent），按填充比例从小到大。 */
export const DIAL_LEVELS = [
	"off",
	"minimal",
	"low",
	"medium",
	"high",
	"xhigh",
] as const;

/** 选中时放特效的级别：max 与 persistent（后者更盛大）。 */
export type HotLevel = "max" | "persistent";

/** 有文案（`model.levels.*`）的级别键。 */
export type LevelKey = (typeof DIAL_LEVELS)[number] | HotLevel | "auto";

function isHot(level: string | undefined): level is HotLevel {
	return level === "max" || level === "persistent";
}

/** 从 12 点顺时针、占 `f`（0–1）的扇形路径；圆心 (c, c)、半径 r。 */
function wedge(c: number, r: number, f: number): string {
	const a = f * 2 * Math.PI;
	const x = c + r * Math.sin(a);
	const y = c - r * Math.cos(a);
	const large = f > 0.5 ? 1 : 0;
	return `M${c} ${c}V${c - r}A${r} ${r} 0 ${large} 1 ${x.toFixed(3)} ${y.toFixed(3)}Z`;
}

/** 圆周上从 12 点顺时针 `f`（0–1）处的点。 */
function onCircle(c: number, r: number, f: number): [number, number] {
	const a = f * 2 * Math.PI;
	return [c + r * Math.sin(a), c - r * Math.cos(a)];
}

/** 圆周上 `from` → `to`（0–1，顺时针、不超过半圈）的弧线路径。 */
function arc(c: number, r: number, from: number, to: number): string {
	const [x0, y0] = onCircle(c, r, from);
	const [x1, y1] = onCircle(c, r, to);
	return `M${x0.toFixed(3)} ${y0.toFixed(3)}A${r} ${r} 0 0 1 ${x1.toFixed(3)} ${y1.toFixed(3)}`;
}

/**
 * persistent 的图形：淡外轨上一颗拖着尾迹的彗星，中间是实心核心。
 * `live` 时彗星绕轨道转、核心缓慢呼吸（只给输入坞里的当前级别用，列表与角标里静止）。
 */
function PersistentGlyph({
	size,
	live,
}: {
	size: number;
	live: boolean;
}): ReactNode {
	const c = size / 2;
	const r = c - 0.75;
	const [hx, hy] = onCircle(c, r, 0.42);
	return (
		<svg
			width={size}
			height={size}
			viewBox={`0 0 ${size} ${size}`}
			aria-hidden
			focusable="false"
		>
			<circle
				cx={c}
				cy={c}
				r={r}
				fill="none"
				stroke="currentColor"
				strokeWidth={1.5}
				opacity={0.28}
			/>
			<g className={live ? "lv-orbit" : undefined}>
				<path
					d={arc(c, r, 0, 0.2)}
					fill="none"
					stroke="currentColor"
					strokeWidth={1.5}
					strokeLinecap="round"
					opacity={0.4}
				/>
				<path
					d={arc(c, r, 0.18, 0.42)}
					fill="none"
					stroke="currentColor"
					strokeWidth={1.5}
					strokeLinecap="round"
				/>
				<circle cx={hx} cy={hy} r={size * 0.12} fill="var(--persist-2)" />
			</g>
			<circle
				cx={c}
				cy={c}
				r={size * 0.15}
				fill="currentColor"
				className={live ? "lv-core" : undefined}
			/>
		</svg>
	);
}

/**
 * 思考级别圆圈；级别未知时不渲染。圆圈颜色跟随 currentColor，`className` 只作用于圆圈；
 * max 的火苗固定暖色（text-warn），persistent 的彗星固定专属色（text-persist）。
 * `live`：常驻动效（火苗摇曳、彗星绕行），只在输入坞的当前级别上开。
 */
export function ThinkingDial({
	level,
	size = 14,
	className = "",
	live = false,
}: {
	level?: string;
	size?: number;
	className?: string;
	live?: boolean;
}): ReactNode {
	const { t } = useTranslation();
	if (isHot(level)) {
		const label = t("model.levelLabel", { level: t(`model.levels.${level}`) });
		return (
			<span
				role="img"
				aria-label={label}
				title={label}
				data-level={level}
				className={`inline-flex shrink-0 ${level === "max" ? "text-warn" : "text-persist"}`}
			>
				{level === "max" ? (
					<span className={live ? "lv-flame" : "inline-flex"}>
						<Icon name="fire" size={size} weight="fill" />
					</span>
				) : (
					<PersistentGlyph size={size} live={live} />
				)}
			</span>
		);
	}
	const known = DIAL_LEVELS.find((l) => l === level);
	if (!known) return null;
	const f = DIAL_LEVELS.indexOf(known) / (DIAL_LEVELS.length - 1);
	const label = t("model.levelLabel", { level: t(`model.levels.${known}`) });
	const c = size / 2;
	const ring = c - 0.75;
	// 扇形与外圈之间留约 1px 缝，填满时仍看得出是「圈里装满」而不是实心点
	const r = ring - 0.75 - 1;
	return (
		<span
			role="img"
			aria-label={label}
			title={label}
			data-level={level}
			data-fill={f}
			className={`inline-flex shrink-0 ${className}`}
		>
			<svg
				width={size}
				height={size}
				viewBox={`0 0 ${size} ${size}`}
				aria-hidden
				focusable="false"
			>
				<circle
					cx={c}
					cy={c}
					r={ring}
					fill="none"
					stroke="currentColor"
					strokeWidth={1.5}
					opacity={0.55}
				/>
				{f >= 1 && <circle cx={c} cy={c} r={r} fill="currentColor" />}
				{f > 0 && f < 1 && <path d={wedge(c, r, f)} fill="currentColor" />}
			</svg>
		</span>
	);
}

/** 未指定级别（跟随 role / 默认）的图形：虚线空圈，与「关闭」的实线空圈区分开。 */
function DefaultDial({ size }: { size: number }): ReactNode {
	const c = size / 2;
	return (
		<svg
			width={size}
			height={size}
			viewBox={`0 0 ${size} ${size}`}
			aria-hidden
			focusable="false"
			className="shrink-0"
		>
			<circle
				cx={c}
				cy={c}
				r={c - 0.75}
				fill="none"
				stroke="currentColor"
				strokeWidth={1.5}
				strokeDasharray="2 2"
				opacity={0.55}
			/>
		</svg>
	);
}

/** 级别图形：auto 是闪光、空串是虚线空圈，其余同输入坞里的圆圈。 */
export function LevelGlyph({ level, size }: { level: string; size: number }) {
	if (level === "auto") return <Icon name="sparkle" size={size} />;
	if (level === "") return <DefaultDial size={size} />;
	return <ThinkingDial level={level} size={size} />;
}

/**
 * 叠在胶囊右下角的思考级别角标（只读，不接点击）：底色圆垫住图形，压在胶囊描边上也看得清。父元素须 `relative`。
 */
export function CornerLevel({
	level,
	size = 10,
}: {
	level: string;
	size?: number;
}): ReactNode {
	const { t } = useTranslation();
	const label = t("model.levelLabel", {
		level: t(`model.levels.${level as LevelKey}`),
	});
	return (
		<span
			role="img"
			aria-label={label}
			data-level={level}
			style={{ width: size + 4, height: size + 4 }}
			className="pointer-events-none absolute -right-1 -bottom-1 grid place-items-center rounded-full bg-panel text-muted leading-none"
		>
			<LevelGlyph level={level} size={size} />
		</span>
	);
}

/** 一次「选中 max / persistent」的爆发：`n` 每次选中加一（重放动画用作 key），0 表示还没有过。 */
export interface LevelBurst {
	n: number;
	kind?: HotLevel;
}

/**
 * 跟踪级别变化，在它**变成** max / persistent 的那一刻记一次爆发。
 * `loaded` 为 false（会话状态还没到）时只记下当前值：打开线程、切线程看到已是 max 的会话不放特效，只有选中的那一下才放。
 * 用「渲染期比较上一次的值」的写法（不走 effect），同一次提交里就能拿到新的爆发。
 */
export function useLevelBurst(
	level: string | undefined,
	loaded: boolean,
): LevelBurst {
	const [seen, setSeen] = useState({ level, loaded });
	const [burst, setBurst] = useState<LevelBurst>({ n: 0 });
	if (seen.level !== level || seen.loaded !== loaded) {
		setSeen({ level, loaded });
		if (seen.loaded && loaded && isHot(level))
			setBurst({ n: burst.n + 1, kind: level });
	}
	return burst;
}

/** 火苗的余烬：向上 ±50° 内飞散（角度°、距离 px、尺寸 px、时长 ms、延迟 ms）。 */
const EMBERS: readonly (readonly [number, number, number, number, number])[] = [
	[-48, 13, 2.5, 640, 40],
	[-26, 17, 3, 720, 0],
	[-8, 20, 2.5, 780, 90],
	[6, 15, 3.5, 700, 20],
	[22, 19, 2.5, 760, 60],
	[44, 14, 3, 660, 0],
];

/** persistent 的星火：一圈 12 颗，两种颜色交替，远近错开。 */
const SPARKS: readonly (readonly [number, number, number, number])[] =
	Array.from(
		{ length: 12 },
		(_, i) =>
			[
				i * 30 + (i % 2 ? 8 : 0),
				i % 2 ? 15 : 21,
				i % 3 ? 2.5 : 3.5,
				(i % 4) * 30,
			] as const,
	);

function sparkStyle(
	angle: number,
	distance: number,
	size: number,
	delay: number,
	duration?: number,
): CSSProperties {
	return {
		"--a": `${angle}deg`,
		"--r": `${distance}px`,
		"--s": `${size}px`,
		"--delay": `${delay}ms`,
		...(duration ? { "--dur": `${duration}ms` } : {}),
	} as CSSProperties;
}

/**
 * 选中 max / persistent 时在级别按钮上放一次的爆发（纯装饰，读屏不可见，不接点击）：
 * max 是火苗点燃、余烬向上飞散；persistent 是两道冲击波、一圈双色星火和一团光晕。父元素须 `relative`。
 */
export function LevelBurstFx({ kind }: { kind: HotLevel }): ReactNode {
	return (
		<span
			aria-hidden
			data-testid="level-burst"
			data-kind={kind}
			className={`lv-burst ${kind === "max" ? "text-warn" : "text-persist"}`}
		>
			{kind === "max" ? (
				<>
					<span className="lv-halo" />
					<span className="lv-wave" />
					{EMBERS.map(([a, r, s, d, delay]) => (
						<span
							key={a}
							className="lv-spark"
							style={sparkStyle(a, r, s, delay, d)}
						/>
					))}
				</>
			) : (
				<>
					<span className="lv-halo lv-halo-wide" />
					<span className="lv-wave" />
					<span
						className="lv-wave lv-wave-2"
						style={{ "--delay": "140ms" } as CSSProperties}
					/>
					{SPARKS.map(([a, r, s, delay], i) => (
						<span
							key={a}
							className={`lv-spark ${i % 2 ? "lv-spark-alt" : ""}`}
							style={sparkStyle(a, r, s, delay)}
						/>
					))}
				</>
			)}
		</span>
	);
}

/**
 * 思考级别菜单：触发器就是圆圈本身，点开列出可选级别，每项左侧画该级别的圆圈。
 * `options` 由调用方按模型能力给出（线程里是 omp 的 `availableThinkingLevels`），空串表示「跟随默认」；
 * 能力未知、只能给出「跟随默认」时，用 `defaultHint` 在该项右侧说明原因。
 * `shown` 是触发器上画的级别（auto 时传实际生效的级别）；缺省时画 `value`。
 * `live` 让触发器上的火苗 / 彗星常驻动起来；`burst` 是调用方记下的「刚选中 max / persistent」，每次变化在触发器上放一次爆发。
 */
export function ThinkingMenu({
	value,
	shown,
	options,
	defaultLabel,
	onSelect,
	size = 14,
	className = "",
	side = "top",
	align = "right",
	badge = false,
	defaultHint,
	live = false,
	burst,
}: {
	value: string;
	shown?: string;
	options: readonly string[];
	/** 空串选项的文案 */
	defaultLabel?: string;
	onSelect: (level: string) => void;
	size?: number;
	className?: string;
	side?: "top" | "bottom";
	align?: "left" | "right";
	/** 角标形态（窄屏首页模型图标右下角）：圆形小触发器，点击区向外扩到约 28px */
	badge?: boolean;
	/** 「跟随默认」项右侧的说明 */
	defaultHint?: string;
	live?: boolean;
	burst?: LevelBurst;
}): ReactNode {
	const { t } = useTranslation();
	// 级别来自 omp（`ThinkingLevel` 加上 auto），文案键按同名取
	const label = (l: string): string =>
		l === "" ? (defaultLabel ?? "") : t(`model.levels.${l as LevelKey}`);
	const items: MenuItem[] = options.map((l) => ({
		key: l || "default",
		label: label(l),
		leading: <LevelGlyph level={l} size={14} />,
		checked: l === value,
		hint: l === "" ? defaultHint : undefined,
		onSelect: () => onSelect(l),
	}));
	const drawn = shown ?? value;
	const level = label(value);
	const fx = burst && burst.n > 0 ? burst.kind : undefined;
	return (
		<Menu
			side={side}
			align={align}
			items={items}
			// 根元素默认是块级 div，行高会把角标撑成竖向椭圆；inline-flex 让它只有按钮那么大
			className="inline-flex"
			trigger={(p) => (
				<button
					type="button"
					aria-label={t("model.thinkingButton", { level })}
					// 托盘光效（ThinkingAura）以它的中心为特效原点
					data-thinking-trigger=""
					title={t("model.levelLabel", { level })}
					// 触发器固定为正方形 + rounded-full：任何浏览器、任何行高下都是正圆
					style={badge ? { width: size + 4, height: size + 4 } : undefined}
					className={
						badge
							? `relative grid shrink-0 place-items-center rounded-full bg-panel leading-none transition-colors duration-150 after:absolute after:-inset-2 after:content-[''] hover:text-fg ${className}`
							: `relative grid h-7 w-7 shrink-0 place-items-center rounded-full leading-none transition-colors duration-150 hover:bg-hover hover:text-fg ${className}`
					}
					{...p}
				>
					{/* 圆圈自身的读屏名由按钮给出，这里只画；爆发时换 key 重放弹跳 */}
					<span
						key={`dial-${burst?.n ?? 0}`}
						aria-hidden
						className={`flex ${fx ? `lv-pop-${fx}` : ""}`}
					>
						{isHot(drawn) || DIAL_LEVELS.some((l) => l === drawn) ? (
							<ThinkingDial level={drawn} size={size} live={live} />
						) : (
							<LevelGlyph level={drawn === "auto" ? "auto" : ""} size={size} />
						)}
					</span>
					{fx && <LevelBurstFx key={`fx-${burst?.n}`} kind={fx} />}
				</button>
			)}
		/>
	);
}
