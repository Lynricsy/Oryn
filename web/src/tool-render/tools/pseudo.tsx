import { type ReactNode, useContext, useLayoutEffect, useRef } from "react";
import { useTranslation } from "react-i18next";
import { Icon, type IconName } from "../../components/ui/icons";
import { ClipContext } from "../Clip";
import { say } from "../steps/say";
import { detailsRecord, isRecord, num, str } from "../util";

// ---- Pseudo 视图 ----
// omp 原生 ShellVisualization 把执行轨迹渲染成 Python 风格的行，写进 details.orynPseudo；这里只负责显示。
// 运行中的帧由 Oryn Core 在 RPC 转发时补上（oryn-core `modes/rpc/oryn-shell-pseudo.ts`），最终结果由 orb
// 扩展（internal/orbdrt/assets/oryn-orb.ts）写入。旧会话、没有轨迹时只有原始命令。

export interface PseudoSegment {
	text: string;
	style: string;
	state: string | null;
	failMark: boolean;
}

export interface PseudoRow {
	depth: number;
	state: string | null;
	failMark: boolean;
	/** 这一行含正在执行的命令。 */
	active: boolean;
	segments: PseudoSegment[];
	meta: string | null;
	annotations: { name: string; value: string; truncated: boolean }[];
	effects: string[];
}

export interface Pseudo {
	rows: PseudoRow[];
	omittedRows: number;
	message: string | null;
	/** 有命令正在执行：除正在执行的行外都弱化。 */
	running: boolean;
}

/** 校验并归一 `details.orynPseudo`（线路上的普通 JSON，字段逐个收窄）；不可用时 null。 */
export function pseudoOf(
	details: Record<string, unknown> | null,
): Pseudo | null {
	const raw = details?.orynPseudo;
	if (!isRecord(raw) || raw.v !== 1 || !Array.isArray(raw.rows)) return null;
	const rows: PseudoRow[] = [];
	for (const r of raw.rows) {
		if (!isRecord(r) || !Array.isArray(r.segments)) continue;
		rows.push({
			depth: Math.max(0, Math.min(num(r.depth) ?? 0, 12)),
			state: str(r.state),
			failMark: r.failMark === true,
			active: r.active === true,
			segments: r.segments.flatMap((s) =>
				isRecord(s) && typeof s.text === "string"
					? [
							{
								text: s.text,
								style: str(s.style) ?? "",
								state: str(s.state),
								failMark: s.failMark === true,
							},
						]
					: [],
			),
			meta: str(r.meta),
			annotations: Array.isArray(r.annotations)
				? r.annotations.flatMap((a) =>
						isRecord(a) &&
						typeof a.name === "string" &&
						typeof a.value === "string"
							? [
									{
										name: a.name,
										value: a.value,
										truncated: a.truncated === true,
									},
								]
							: [],
					)
				: [],
			effects: Array.isArray(r.effects)
				? r.effects.filter((e): e is string => typeof e === "string")
				: [],
		});
	}
	if (rows.length === 0) return null;
	return {
		rows,
		omittedRows: num(raw.omittedRows) ?? 0,
		message: str(raw.message),
		running: raw.running === true,
	};
}

/**
 * 原生样式类（空格分隔，同 omp TUI 的 shell-viz-render）→ 卡片里的 hljs 令牌类，与代码块共用配色。
 * 优先级与 TUI 一致：comment > kw > var/secret > str/path > num > op > cmd/fn > chip/badge。
 */
function segmentClass(style: string): string {
	const parts = style.split(" ");
	if (parts.includes("comment")) return "hljs-comment";
	if (parts.includes("kw")) return "hljs-keyword";
	if (parts.includes("var") || parts.includes("secret")) return "hljs-variable";
	if (parts.includes("str") || parts.includes("path")) return "hljs-string";
	if (parts.includes("num")) return "hljs-number";
	if (parts.includes("op")) return "hljs-operator";
	if (parts.includes("cmd") || parts.includes("fn")) return "hljs-title";
	if (parts.includes("chip") || parts.includes("badge"))
		return "tv-pseudo-chip";
	return "";
}

/** 一步，连同喂给它的整段正文（heredoc）：正文平时只写有几行，铺开才显示。 */
export interface PseudoStep {
	row: PseudoRow;
	body: PseudoRow[];
}

/** 正文块从「js · heredoc «E»」那一行起，到缩进退回上一步为止。 */
export function stepsOf(rows: readonly PseudoRow[]): PseudoStep[] {
	const out: PseudoStep[] = [];
	for (let i = 0; i < rows.length; i++) {
		const row = rows[i];
		if (!row) continue;
		const last = out.at(-1);
		const only = row.segments.length === 1 ? row.segments[0] : undefined;
		if (
			last &&
			only?.style === "emb" &&
			only.text.includes("heredoc «") &&
			row.depth > last.row.depth
		) {
			for (; i < rows.length; i++) {
				const r = rows[i];
				if (!r || r.depth < row.depth) break;
				last.body.push(r);
			}
			i--;
		} else out.push({ row, body: [] });
	}
	return out;
}

const failedAt = (row: PseudoRow): boolean =>
	row.failMark || row.segments.some((s) => s.failMark);

/** 窗口停在哪一步：在跑的跟着正在执行的，跑完的停在第一处没成的；都成了是 -1，从头露。 */
export function focusOf(pseudo: Pseudo, steps: readonly PseudoStep[]): number {
	if (pseudo.running) {
		const at = steps.findLastIndex((s) => s.row.active);
		if (at >= 0) return at;
	}
	return steps.findIndex((s) => failedAt(s.row));
}

export const failuresOf = (steps: readonly PseudoStep[]): number =>
	steps.filter((s) => failedAt(s.row)).length;

/** 正在执行的那一步；轨迹还没来、或整条命令只有一步（标题已经说了）时没有。 */
export function runningStep(details: unknown): PseudoRow | null {
	const pseudo = pseudoOf(detailsRecord({ content: [], details }));
	if (!pseudo?.running) return null;
	const steps = stepsOf(pseudo.rows);
	if (steps.length < 2) return null;
	return steps.findLast((s) => s.row.active)?.row ?? null;
}

/** Core 给的标记里，这两种换成图标：有的字体没有 ✎；× 会被看成没成。 */
const EFFECT: Record<string, { icon: IconName; word: "writes" | "deletes" }> = {
	"✎": { icon: "edit", word: "writes" },
	"×": { icon: "trash", word: "deletes" },
};

function Effects({ row }: { row: PseudoRow }): ReactNode {
	const { t } = useTranslation();
	if (row.effects.length === 0) return null;
	return (
		<span className="tv-pseudo-effects">
			{row.effects.map((e) => {
				const mark = EFFECT[e];
				if (!mark) return e;
				const label = t(`toolRender.shellView.${mark.word}`);
				return (
					<span
						key={e}
						role="img"
						aria-label={label}
						title={label}
						className="inline-flex align-[-0.125em]"
					>
						<Icon name={mark.icon} size={12} />
					</span>
				);
			})}{" "}
		</span>
	);
}

/** 一步的文字：语法颜色、没成的 ×、跳过的灰字。 */
export function StepText({ row }: { row: PseudoRow }): ReactNode {
	return (
		<>
			<Effects row={row} />
			{row.segments.map((seg, j) => (
				<span
					key={j}
					className={[
						segmentClass(seg.style),
						seg.state === "skipped" ? "tv-pseudo-skipped" : "",
					]
						.filter(Boolean)
						.join(" ")}
				>
					{/* 行首已经有一个 ×：只有没成的不是开头那段时，再指明是哪一段 */}
					{seg.failMark && j > 0 && <span className="tv-pseudo-fail">× </span>}
					{seg.text}
				</span>
			))}
		</>
	);
}

function Row({
	row,
	idle,
	focus,
	children,
}: {
	row: PseudoRow;
	idle?: boolean;
	focus?: boolean;
	children?: ReactNode;
}): ReactNode {
	const indent = `calc(${row.depth} * var(--step-in, 2ch) + 2ch)`;
	return (
		<div
			className={[
				"tv-pseudo-row",
				row.state === "skipped" ? "tv-pseudo-row--skipped" : "",
				row.active ? "tv-pseudo-row--active" : "",
				idle ? "tv-pseudo-row--idle" : "",
			]
				.filter(Boolean)
				.join(" ")}
			data-focus={focus ? "" : undefined}
			style={{ paddingInlineStart: indent }}
		>
			<span className="tv-pseudo-lead" aria-hidden="true">
				{failedAt(row) ? "×" : row.active ? "›" : ""}
			</span>
			<span
				className="tv-pseudo-line"
				style={{ minWidth: `calc(var(--step-w, 0px) - ${indent})` }}
			>
				<StepText row={row} />
				{children}
				{row.annotations.length > 0 && (
					<span className="tv-pseudo-ann">
						{"‹ "}
						{row.annotations.map((a, k) => (
							<span key={k}>
								{k > 0 && " · "}
								<span className="hljs-variable">{a.name}</span>
								{" = "}
								<span className="hljs-string">
									{JSON.stringify(a.value)}
									{a.truncated && "…"}
								</span>
							</span>
						))}
						{" ›"}
					</span>
				)}
			</span>
			{row.meta ? (
				<span
					className={`tv-pseudo-meta${row.state === "fail" ? " tv-pseudo-meta--fail" : ""}`}
				>
					{row.meta}
				</span>
			) : (
				<span className="tv-pseudo-fade" aria-hidden="true" />
			)}
		</div>
	);
}

/** 用时在露出来的这一段里对齐成一列，离最长的那条一个固定间距。 */
export function alignTimes(
	body: HTMLElement,
	top: number,
	bottom: number,
): void {
	const at = body.getBoundingClientRect().top;
	body.style.removeProperty("--step-w");
	let wide = 0;
	for (const meta of body.querySelectorAll(".tv-pseudo-meta")) {
		const line = meta.previousElementSibling as HTMLElement;
		const r = line.getBoundingClientRect();
		if (r.height === 0 || r.top - at < top - 1 || r.bottom - at > bottom + 1)
			continue;
		wide = Math.max(wide, line.offsetLeft + line.offsetWidth);
	}
	if (wide > 0) body.style.setProperty("--step-w", `${wide}px`);
}

/** 喂给这一步的正文。收着时也在页面里：浏览器自己的查找搜得到，搜到就铺开。 */
function Body({ rows }: { rows: readonly PseudoRow[] }): ReactNode {
	const { all, spread } = useContext(ClipContext);
	const ref = useRef<HTMLDivElement>(null);
	// 画出来之前就收好：不然点开的头一帧整段正文露一下，把下面顶开。React 不认 until-found，只能自己写上去
	useLayoutEffect(() => {
		const el = ref.current;
		if (!el) return;
		if (all) {
			el.removeAttribute("hidden");
			return;
		}
		el.setAttribute("hidden", "until-found");
		el.addEventListener("beforematch", spread);
		return () => el.removeEventListener("beforematch", spread);
	}, [all, spread]);
	return (
		<div ref={ref} className="tv-pseudo-body">
			{rows.map((r, i) => (
				<Row key={i} row={r} />
			))}
		</div>
	);
}

export function PseudoView({
	pseudo,
	steps,
	focus,
	onRaw,
}: {
	pseudo: Pseudo;
	steps: readonly PseudoStep[];
	focus: number;
	/** 轨迹太长、没传全：剩下的看原始命令 */
	onRaw: () => void;
}): ReactNode {
	const { all, spread } = useContext(ClipContext);
	return (
		<div className="tv-pseudo tv-scroll-x" data-testid="bash-pseudo">
			<div className="tv-pseudo-in">
				{pseudo.message && <div className="tv-out-title">{pseudo.message}</div>}
				{steps.map(({ row, body }, i) => {
					// 正文的最后一行之后被截掉时，只知道至少有这么多
					const cut = i === steps.length - 1 && pseudo.omittedRows > 0;
					return (
						<div key={i}>
							<Row
								row={row}
								idle={pseudo.running && !row.active}
								focus={i === focus}
							>
								{body.length > 0 && !all && (
									<button
										type="button"
										className="tv-pseudo-more"
										onClick={spread}
									>
										{say("rows", {
											count: body.length - 1 + (cut ? pseudo.omittedRows : 0),
										})}
									</button>
								)}
							</Row>
							{body.length > 0 && <Body rows={body} />}
						</div>
					);
				})}
				{pseudo.omittedRows > 0 && (
					<button type="button" className="tv-pseudo-more" onClick={onRaw}>
						{say("restRaw")}
					</button>
				)}
			</div>
		</div>
	);
}
