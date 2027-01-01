/**
 * 瓷片。图案全部自己画：20 格，线条 1.5，底下衬一块同色的淡影。
 * 状态也落在瓷片上：在跑时边光绕行，没成时换釉色，停下和被拦下时褪色，角上再补一个小记号。
 */
import { type CSSProperties, type ReactNode, useId } from "react";
import { useReducedMotion } from "../../lib/motion";
import { type Act, hueOf, type StepKind, type StepStatus } from "./info";

/** `s` 是淡影，`l` 是线 */
type Art = { s?: ReactNode; l: ReactNode };

/** 两个半球都写成实际坐标：翻转出来的那一半会把渐变也翻过去 */
const Brain = (): ReactNode => (
	<>
		<path d="M10 4.5A2.6 2.6 0 0 0 5.2 4.2 2.9 2.9 0 0 0 3 8.5 2.9 2.9 0 0 0 3.5 13.1 2.9 2.9 0 0 0 7.5 16.5 2.1 2.1 0 0 0 10 15z" />
		<path d="M10 4.5A2.6 2.6 0 0 1 14.8 4.2 2.9 2.9 0 0 1 17 8.5 2.9 2.9 0 0 1 16.5 13.1 2.9 2.9 0 0 1 12.5 16.5 2.1 2.1 0 0 1 10 15z" />
	</>
);
const FOLDS = "M3.2 8.6c1.9-.4 3.4.5 3.7 2.2M16.8 8.6c-1.9-.4-3.4.5-3.7 2.2";

const ART = {
	page: {
		s: <path d="M5 3.5h6.2L15 7.3v9.2H5z" />,
		l: (
			<>
				<path d="M11 3.5H6.6A1.6 1.6 0 0 0 5 5.1v9.8a1.6 1.6 0 0 0 1.6 1.6h6.8a1.6 1.6 0 0 0 1.6-1.6V7.5z" />
				<path d="M11 3.5v2.6c0 .8.6 1.4 1.4 1.4H15M7.8 10.6h4.4M7.8 13.3h2.8" />
			</>
		),
	},
	look: {
		s: <circle cx="10" cy="10" r="2.6" />,
		l: (
			<>
				<path d="M2.8 10c1.7-3.2 4.2-4.9 7.2-4.9s5.5 1.7 7.2 4.9c-1.7 3.2-4.2 4.9-7.2 4.9S4.5 13.2 2.8 10z" />
				<circle cx="10" cy="10" r="2.3" />
			</>
		),
	},
	search: {
		s: <circle cx="9" cy="9" r="4.9" />,
		l: (
			<>
				<circle cx="9" cy="9" r="4.9" />
				<path d="m12.7 12.7 3.7 3.7M6.9 9A2.1 2.1 0 0 1 9 6.9" />
			</>
		),
	},
	edit: {
		s: <path d="m4 16 .8-3.4 8-8 2.6 2.6-8 8z" />,
		l: (
			<>
				<path d="m4 16 .8-3.4 7.6-7.6a1.5 1.5 0 0 1 2.1 0l.5.5a1.5 1.5 0 0 1 0 2.1l-7.6 7.6z" />
				<path d="m11.2 6.2 2.6 2.6M11.6 16H16" />
			</>
		),
	},
	term: {
		s: <rect x="3" y="4.2" width="14" height="11.6" rx="2.6" />,
		l: (
			<>
				<rect x="3" y="4.2" width="14" height="11.6" rx="2.6" />
				<path d="m6.3 8.2 2 1.9-2 1.9M10.7 12.3h3" />
			</>
		),
	},
	test: {
		s: (
			<path d="M6.3 12h7.4l1.7 3.1c.5 1-.1 1.9-1.1 1.9H5.7c-1 0-1.6-.9-1.1-1.9z" />
		),
		l: (
			<>
				<path d="M8.2 3v4.7l-3.6 7.4c-.5 1 .1 1.9 1.1 1.9h8.6c1 0 1.6-.9 1.1-1.9l-3.6-7.4V3M7 3h6M6.4 12h7.2" />
			</>
		),
	},
	install: {
		s: <path d="M3.6 7 10 10.2V17l-6.4-3.3z" />,
		l: (
			<>
				<path d="M10 3.2 16.4 6.5v7.2L10 17l-6.4-3.3V6.5zM3.8 6.7 10 9.9l6.2-3.2M10 9.9v6.8" />
				<path d="m6.9 4.9 6.2 3.2" />
			</>
		),
	},
	git: {
		s: (
			<>
				<circle cx="6.2" cy="5.2" r="2" />
				<circle cx="6.2" cy="14.8" r="2" />
				<circle cx="13.8" cy="7.6" r="2" />
			</>
		),
		l: (
			<>
				<circle cx="6.2" cy="5.2" r="1.9" />
				<circle cx="6.2" cy="14.8" r="1.9" />
				<circle cx="13.8" cy="7.6" r="1.9" />
				<path d="M6.2 7.1v5.8M13.8 9.5c0 2.3-2.2 2.7-4.3 2.9-1.5.1-2.7.3-3.3.8" />
			</>
		),
	},
	build: {
		s: <path d="M3.5 9.5h5.7v7H3.5zM10.8 9.5h5.7v7h-5.7z" />,
		l: (
			<>
				<rect x="3.4" y="10.6" width="6.2" height="5.8" rx="1.3" />
				<rect x="10.4" y="10.6" width="6.2" height="5.8" rx="1.3" />
				<rect x="6.9" y="3.8" width="6.2" height="5.8" rx="1.3" />
			</>
		),
	},
	script: {
		s: <circle cx="10" cy="10" r="2.4" />,
		l: (
			<>
				<path d="M7.6 3.8c-1.9 0-2.4.9-2.4 2.3v1.7c0 1.2-.7 1.9-1.9 2.2 1.2.3 1.9 1 1.9 2.2v1.7c0 1.4.5 2.3 2.4 2.3M12.4 3.8c1.9 0 2.4.9 2.4 2.3v1.7c0 1.2.7 1.9 1.9 2.2-1.2.3-1.9 1-1.9 2.2v1.7c0 1.4-.5 2.3-2.4 2.3" />
				<path d="M10 8.3v.01M10 11.7v.01" strokeWidth="2.1" />
			</>
		),
	},
	web: {
		s: <path d="M3.4 10h13.2a6.6 6.6 0 0 1-13.2 0z" />,
		l: (
			<>
				<circle cx="10" cy="10" r="6.7" />
				<path d="M3.5 10h13M10 3.3c2 1.9 2.9 4.1 2.9 6.7S12 14.8 10 16.7C8 14.8 7.1 12.6 7.1 10S8 5.2 10 3.3z" />
			</>
		),
	},
	browser: {
		s: <path d="M3 8h14v5.8a2.2 2.2 0 0 1-2.2 2.2H5.2A2.2 2.2 0 0 1 3 13.8z" />,
		l: (
			<>
				<rect x="3" y="4" width="14" height="12" rx="2.4" />
				<path d="M3 7.8h14M5.5 5.95v.01M7.7 5.95v.01" />
				<path d="m9.3 10 .9 4 1.1-1.5 1.8-.3z" />
			</>
		),
	},
	image: {
		s: <path d="m3.5 14 3.7-4 2.9 3 2.2-2.1 4.2 4v1.6h-13z" />,
		l: (
			<>
				<rect x="3.2" y="4" width="13.6" height="12" rx="2.4" />
				<path d="m3.5 13.8 3.1-3.3a1 1 0 0 1 1.4 0l2.3 2.4 1.3-1.3a1 1 0 0 1 1.4 0l3.6 3.5" />
				<circle cx="12.8" cy="7.5" r="1.1" />
			</>
		),
	},
	agent: {
		s: <path d="M4.3 16.3c.3-2.9 2.5-4.6 5.7-4.6s5.4 1.7 5.7 4.6z" />,
		l: (
			<>
				<circle cx="10" cy="7" r="3.1" />
				<path d="M4.2 16.4c.3-2.9 2.6-4.7 5.8-4.7s5.5 1.8 5.8 4.7" />
			</>
		),
	},
	thread: {
		s: <path d="M3.5 4.5h9v6.8H7l-3.5 2.5z" />,
		l: (
			<>
				<path d="M5 4h6.7c.9 0 1.6.7 1.6 1.6v4.1c0 .9-.7 1.6-1.6 1.6H7.4l-3.1 2.3c-.4.3-.9 0-.9-.4V5.6C3.4 4.7 4.1 4 5 4z" />
				<path d="M15.3 8.2c.8.1 1.4.8 1.4 1.6v6.4c0 .4-.4.6-.7.4l-2.2-1.6H10c-.6 0-1.1-.3-1.4-.8" />
			</>
		),
	},
	todo: {
		s: <rect x="3.5" y="3.5" width="5.4" height="5.4" rx="1.6" />,
		l: (
			<>
				<path d="m3.6 6 1.5 1.5 2.8-3M3.6 13.6l1.5 1.5 2.8-3M11 6.3h5.5M11 13.9h5.5" />
			</>
		),
	},
	memory: {
		s: <path d="M5.5 3.5h9v13L10 13.2l-4.5 3.3z" />,
		l: (
			<>
				<path d="M7 3.3h6c.9 0 1.5.7 1.5 1.5v11c0 .5-.5.8-.9.5L10 13.7l-3.6 2.6c-.4.3-.9 0-.9-.5v-11c0-.8.6-1.5 1.5-1.5z" />
				<path d="m8.3 8.1 1.3 1.3 2.4-2.6" />
			</>
		),
	},
	github: {
		s: (
			<>
				<circle cx="5.6" cy="5.3" r="2" />
				<circle cx="14.4" cy="14.7" r="2" />
			</>
		),
		l: (
			<>
				<circle cx="5.6" cy="5.3" r="1.9" />
				<circle cx="5.6" cy="14.7" r="1.9" />
				<circle cx="14.4" cy="14.7" r="1.9" />
				<path d="M5.6 7.2v5.6M14.4 12.8V8c0-1.5-.8-2.5-2.4-2.5H9.7m1.8-2L9.5 5.5l2 2" />
			</>
		),
	},
	ask: {
		s: <path d="M3.5 4.2h13v9H9.3L6 16.2v-3H3.5z" />,
		l: (
			<>
				<path d="M5.2 3.8h9.6c1 0 1.8.8 1.8 1.8v6c0 1-.8 1.8-1.8 1.8H9.3l-2.7 2.4c-.4.4-1 .1-1-.4v-2h-.4c-1 0-1.8-.8-1.8-1.8v-6c0-1 .8-1.8 1.8-1.8z" />
				<path d="M8.5 7.3c.1-.9.7-1.4 1.6-1.4s1.5.5 1.5 1.3c0 1-1.5 1.1-1.5 2.2M10.1 11.1v.01" />
			</>
		),
	},
	clock: {
		s: <circle cx="10" cy="10" r="6.6" />,
		l: (
			<>
				<circle cx="10" cy="10" r="6.6" />
				<path d="M10 6.2V10l2.5 1.5" />
			</>
		),
	},
	sandbox: {
		s: <path d="M3.5 9.5h13L15 16.3H5z" />,
		l: (
			<>
				<path d="M3.3 8.9h13.4l-1.3 6.2c-.2.8-.8 1.3-1.6 1.3H6.2c-.8 0-1.4-.5-1.6-1.3z" />
				<path
					d="M6.5 8.6c.2-3 1.5-4.8 3.5-4.8s3.3 1.8 3.5 4.8"
					strokeDasharray="1.6 2.2"
				/>
			</>
		),
	},
	art: {
		s: <path d="M4 4h12v5H4z" />,
		l: (
			<>
				<rect x="3.5" y="3.5" width="13" height="13" rx="2.6" />
				<path d="M3.7 8.4h12.6M8.5 8.6v7.7" />
			</>
		),
	},
	/** 大脑：两个半球、中缝，各一道从外沿折进来的褶 */
	think: {
		s: <Brain />,
		l: (
			<>
				<Brain />
				<path d={FOLDS} />
			</>
		),
	},
	video: {
		s: <rect x="2.9" y="5.2" width="9.6" height="9.6" rx="2.3" />,
		l: (
			<>
				<rect x="2.9" y="5.2" width="9.6" height="9.6" rx="2.3" />
				<path d="m12.7 9 3.3-2c.5-.3 1 0 1 .5v5c0 .5-.5.8-1 .5l-3.3-2" />
			</>
		),
	},
	key: {
		s: <circle cx="7" cy="12.8" r="3.4" />,
		l: (
			<>
				<circle cx="7" cy="12.8" r="3.4" />
				<path d="m9.5 10.4 6.3-6.3M13 6.9l2.2 2.2" />
			</>
		),
	},
	/** 调试：一只虫 */
	bug: {
		s: <rect x="6.6" y="7" width="6.8" height="9" rx="3.4" />,
		l: (
			<>
				<rect x="6.6" y="7" width="6.8" height="9" rx="3.4" />
				<path d="M7.6 7.2a2.5 2.5 0 0 1 4.8 0M6.6 10 4 8.6M6.5 12H3.6M6.9 14.1l-2.4 1.5M13.4 10 16 8.6M13.5 12h2.9M13.1 14.1l2.4 1.5M10 10.2v3.4" />
			</>
		),
	},
	/** 目标：一面旗 */
	flag: {
		s: <path d="M5.4 4.4h9.6l-2 3.2 2 3.2H5.4z" />,
		l: (
			<path d="M5.4 16.6V4.1c2.9-1.3 5.2 1.1 9 .1.5-.1.8.4.5.8l-1.5 2.5 1.5 2.6c.2.4 0 .7-.4.8-3.6.9-6.2-1.3-9.1-.1" />
		),
	},
	/** 存档点：一枚书签 */
	mark: {
		s: <path d="M6 3.6h8v12.6l-4-3-4 3z" />,
		l: (
			<path d="M7.6 3.5h4.8c.9 0 1.6.7 1.6 1.6v10.5c0 .5-.5.7-.9.4L10 13.6 6.9 16c-.4.3-.9.1-.9-.4V5.1c0-.9.7-1.6 1.6-1.6z" />
		),
	},
	sound: {
		s: <path d="M3.6 8h2.6L10 4.8v10.4L6.2 12H3.6z" />,
		l: (
			<path d="M4.4 7.8h1.8l3-2.5c.4-.3.9 0 .9.4v8.6c0 .5-.5.7-.9.4l-3-2.5H4.4c-.5 0-.8-.3-.8-.8V8.6c0-.5.3-.8.8-.8zM12.8 8a3 3 0 0 1 0 4M14.8 6a5.8 5.8 0 0 1 0 8" />
		),
	},
	chart: {
		s: <path d="M4 11h3v5H4zM8.5 7.5h3V16h-3zM13 4.5h3V16h-3z" />,
		l: (
			<path d="M4.1 11.4h2.8v4.8H4.1zM8.6 7.6h2.8v8.6H8.6zM13.1 3.9h2.8v12.3h-2.8z" />
		),
	},
	/** 交回、应用：盒子里一个勾 */
	done: {
		s: <rect x="3.7" y="3.7" width="12.6" height="12.6" rx="4" />,
		l: (
			<>
				<rect x="3.7" y="3.7" width="12.6" height="12.6" rx="4" />
				<path d="m7 10.3 2.1 2.1 4-4.5" />
			</>
		),
	},
	/** 放弃、退回：往回走的箭头 */
	back: {
		s: <path d="M6 7h5.5a3.7 3.7 0 0 1 0 7.4H6z" />,
		l: <path d="M7.2 4 4.2 7l3 3M4.4 7h7.2a3.9 3.9 0 0 1 0 7.8H7" />,
	},
	shield: {
		s: (
			<path d="M10 3.3 15.6 5.2v4.6c0 3.3-2.3 5.6-5.6 7-3.3-1.4-5.6-3.7-5.6-7V5.2z" />
		),
		l: (
			<>
				<path d="M10 3.3 15.6 5.2v4.6c0 3.3-2.3 5.6-5.6 7-3.3-1.4-5.6-3.7-5.6-7V5.2z" />
				<path d="M10 7v3.4M10 12.7v.01" />
			</>
		),
	},
	tool: {
		s: <circle cx="10" cy="10" r="3" />,
		l: (
			<>
				<circle cx="10" cy="10" r="2.4" />
				<path d="M10 3.2v2.3M10 14.5v2.3M3.2 10h2.3M14.5 10h2.3M5.2 5.2l1.6 1.6M13.2 13.2l1.6 1.6M14.8 5.2l-1.6 1.6M6.8 13.2l-1.6 1.6" />
			</>
		),
	},
} satisfies Record<string, Art>;
export type GlyphName = keyof typeof ART;
export const GLYPHS = Object.keys(ART) as GlyphName[];

export function Glyph({ name }: { name: GlyphName }): ReactNode {
	const art: Art = ART[name];
	return (
		<svg
			viewBox="0 0 20 20"
			className="tl-glyph"
			fill="none"
			stroke="currentColor"
			strokeWidth="1.5"
			strokeLinecap="round"
			strokeLinejoin="round"
			aria-hidden="true"
		>
			{art.s && (
				<g fill="currentColor" stroke="none" className="tl-shade">
					{art.s}
				</g>
			)}
			{art.l}
		</svg>
	);
}

/**
 * 思考：唯一用渐变的瓷片。线和填色各一条渐变，颜色在 rail.css 里按深浅色给。
 * `live` 时渐变绕着图案慢慢转；开了减少动态效果就停着。
 */
function BrainGlyph({ live }: { live: boolean }): ReactNode {
	const id = useId();
	const still = useReducedMotion();
	const axis = { x1: 3.5, y1: 4, x2: 16.5, y2: 16 };
	const stops = (name: string) =>
		[0, 0.33, 0.67, 1].map((offset, i) => (
			<stop
				key={offset}
				offset={offset}
				style={{ stopColor: `var(--${name}${i + 1})` }}
			/>
		));
	const turn = live && !still && (
		<animateTransform
			attributeName="gradientTransform"
			type="rotate"
			from="0 10 10"
			to="360 10 10"
			dur="7s"
			repeatCount="indefinite"
		/>
	);
	return (
		<svg
			viewBox="0 0 20 20"
			className="tl-glyph"
			fill="none"
			stroke={`url(#${id}l)`}
			strokeWidth="1.5"
			strokeLinecap="round"
			strokeLinejoin="round"
			aria-hidden="true"
		>
			<defs>
				<linearGradient id={`${id}l`} gradientUnits="userSpaceOnUse" {...axis}>
					{stops("t")}
					{turn}
				</linearGradient>
				<linearGradient id={`${id}f`} gradientUnits="userSpaceOnUse" {...axis}>
					{stops("f")}
				</linearGradient>
			</defs>
			{!live && (
				<g fill={`url(#${id}f)`} stroke="none">
					<Brain />
				</g>
			)}
			<Brain />
			<path d={FOLDS} />
		</svg>
	);
}

/** 颜色只认类别：看、改、跑、查外面、派出去、记事 */
export type Hue =
	| "read"
	| "edit"
	| "run"
	| "web"
	| "agent"
	| "note"
	/** 只给思考：别的都不用 */
	| "think"
	| "plain";

const BY_KIND: Record<StepKind, [GlyphName, Hue]> = {
	cmd: ["term", "plain"],
	script: ["script", "run"],
	search: ["search", "read"],
	edit: ["edit", "edit"],
	test: ["test", "run"],
	wait: ["clock", "plain"],
	image: ["image", "web"],
	web: ["web", "web"],
	agent: ["agent", "agent"],
	thread: ["thread", "agent"],
	todo: ["todo", "note"],
	memory: ["memory", "note"],
	github: ["github", "run"],
	mcp: ["tool", "plain"],
	misc: ["tool", "plain"],
};
const BY_ACT: Record<Act, [GlyphName, Hue]> = {
	look: ["look", "read"],
	edit: ["edit", "edit"],
	test: ["test", "run"],
	install: ["install", "web"],
	git: ["git", "run"],
	build: ["build", "edit"],
};
const BY_NAME: [RegExp, GlyphName, Hue][] = [
	[/^read$/, "page", "read"],
	[/^(?:browser|puppeteer)$/, "browser", "web"],
	[/^ask$/, "ask", "agent"],
	[/^propose$/, "todo", "note"],
	[/^debug$/, "bug", "run"],
	[/^ida$/, "script", "run"],
	[/^security_scan$/, "shield", "run"],
	[/^(?:goal|report_\w+)$/, "flag", "note"],
	[/^checkpoint$/, "mark", "note"],
	[/^(?:rewind|reject)$/, "back", "note"],
	[/^(?:yield|resolve)$/, "done", "run"],
	[/^tts$/, "sound", "web"],
	[/^get_stats$/, "chart", "note"],
	[
		/^(?:list_threads|update_thread|set_thread_model|delete_thread)$/,
		"thread",
		"agent",
	],
	[/^sandbox_/, "sandbox", "run"],
	[/artifact|^design_/, "art", "edit"],
	[/schedule/, "clock", "note"],
	[/record|video/, "video", "web"],
	[/login|secret/, "key", "plain"],
	[/^(?:bash|terminal)$/, "term", "plain"],
];

export function artOf(
	name: string,
	kind: StepKind,
	act: Act | null,
): [GlyphName, Hue] {
	if (act && (kind === "cmd" || kind === "test")) return BY_ACT[act];
	if (kind === "image" || kind === "misc")
		for (const [re, glyph, hue] of BY_NAME)
			if (re.test(name)) return [glyph, hue];
	return BY_KIND[kind];
}

/** 瓷片上的状态；`bg` 已经返回、还在后台跑，`was` 没成但后来同样的事做成了 */
export type TileState = StepStatus | "bg" | "was";

const MARK: Partial<Record<TileState, ReactNode>> = {
	err: <path d="m3.6 3.6 4.8 4.8M8.4 3.6 3.6 8.4" />,
	part: (
		<>
			<circle cx="6" cy="6" r="2.9" strokeWidth="1.3" />
			<path d="M6 3.1a2.9 2.9 0 0 1 0 5.8z" fill="currentColor" stroke="none" />
		</>
	),
	deny: (
		<>
			<rect x="3" y="5.4" width="6" height="4" rx="1" fill="currentColor" />
			<path d="M4.3 5.2v-.9a1.7 1.7 0 0 1 3.4 0v.9" />
		</>
	),
	int: (
		<rect
			x="3.7"
			y="3.7"
			width="4.6"
			height="4.6"
			rx=".9"
			fill="currentColor"
		/>
	),
	was: <path d="m3.2 6.3 2 1.9 3.7-4.2" />,
	ask: (
		<path d="M4.5 4.6c0-.9.6-1.5 1.5-1.5s1.5.6 1.5 1.4c0 1-1.5 1-1.5 2.1M6 8.9v.01" />
	),
};

export function Tile({
	glyph,
	hue,
	state,
	turn,
	part,
	letter,
}: {
	glyph: GlyphName;
	hue: Hue;
	state: TileState;
	/** 等待：一小时转一圈，走过的那一角 */
	turn?: number;
	/** 待办：做完的比例 */
	part?: number;
	/** 接入的服务没有图标时用名字的首字母 */
	letter?: string;
}): ReactNode {
	const mark = MARK[state];
	return (
		<span
			className="tl-tile"
			data-hue={hue}
			data-state={state}
			data-brain={glyph === "think" && !letter ? "" : undefined}
			data-letter={letter ? "" : undefined}
			style={letter ? ({ "--h": hueOf(letter) } as CSSProperties) : undefined}
			aria-hidden="true"
		>
			{letter ? (
				<b>{letter.charAt(0).toUpperCase()}</b>
			) : turn !== undefined ? (
				<Face turn={turn} />
			) : part !== undefined ? (
				<Ring part={part} />
			) : glyph === "think" ? (
				<BrainGlyph live={state === "run"} />
			) : (
				<Glyph name={glyph} />
			)}
			{(state === "run" || state === "bg") && <i className="tl-run" />}
			{mark && (
				// biome-ignore lint/a11y/noSvgWithoutTitle: 整块瓷片都是 aria-hidden，状态另有读屏文字
				<svg
					viewBox="0 0 12 12"
					className="tl-mark"
					fill="none"
					stroke="currentColor"
					strokeWidth="1.7"
					strokeLinecap="round"
					strokeLinejoin="round"
				>
					{mark}
				</svg>
			)}
		</span>
	);
}

/** 表盘：扫过的一角就是等了多久。 */
const Face = ({ turn }: { turn: number }) => {
	const a = Math.min(0.999, Math.max(0.03, turn)) * Math.PI * 2;
	const x = 10 + 6.6 * Math.sin(a);
	const y = 10 - 6.6 * Math.cos(a);
	return (
		<svg
			viewBox="0 0 20 20"
			className="tl-glyph"
			fill="none"
			stroke="currentColor"
			strokeWidth="1.5"
			strokeLinecap="round"
			aria-hidden="true"
		>
			<path
				d={`M10 10V3.4A6.6 6.6 0 ${a > Math.PI ? 1 : 0} 1 ${x.toFixed(2)} ${y.toFixed(2)}z`}
				fill="currentColor"
				stroke="none"
				className="tl-shade"
			/>
			<circle cx="10" cy="10" r="6.6" />
			<path
				d={`M10 10V6.1M10 10l${(3.9 * Math.sin(a)).toFixed(2)} ${(-3.9 * Math.cos(a)).toFixed(2)}`}
			/>
		</svg>
	);
};

const Ring = ({ part }: { part: number }) => (
	<svg
		viewBox="0 0 20 20"
		className="tl-glyph"
		fill="none"
		stroke="currentColor"
		strokeWidth="2.2"
		strokeLinecap="round"
		aria-hidden="true"
	>
		<circle cx="10" cy="10" r="6.2" className="tl-track" />
		<circle
			cx="10"
			cy="10"
			r="6.2"
			pathLength="100"
			strokeDasharray={`${Math.max(0.1, part * 100)} 100`}
			transform="rotate(-90 10 10)"
		/>
		{part >= 1 && <path d="m7.4 10.2 1.8 1.7 3.3-3.6" strokeWidth="1.6" />}
	</svg>
);
