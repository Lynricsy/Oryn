/**
 * 思考。和工具同一级，单独占一行、挂在同一根连线上；点开在下面看全文。
 * 紧挨着的几段、以及一叠文件之间想过的几段，并成一行，点开按先后都在。
 * 正在想时下面露着最新的两三行，想完收成一行。
 */
import {
	type ReactNode,
	useCallback,
	useContext,
	useEffect,
	useLayoutEffect,
	useRef,
	useState,
} from "react";
import { Markdown } from "../../components/markdown/Markdown";
import { useSmoothText } from "../../components/transcript/smooth-text";
import { useToolsExpand } from "../../components/transcript/tools-expand";
import { formatTokens } from "../../lib/format";
import { useExpand } from "../../lib/use-expand";
import { OnSheet } from "../step-context";
import { Chev } from "./Chev";
import { spell } from "./info";
import { Clock, walk } from "./Step";
import { say } from "./say";
import { Tile } from "./tile";

export interface ThoughtPart {
	text: string;
	/** 供应商没有公开内容：只知道想过、用掉多少 token */
	hidden?: boolean;
	tokens?: number;
	ms?: number | undefined;
	streaming?: boolean;
	/** 正在想：从什么时候开始的 */
	since?: number | undefined;
}

/** 开头一句：小标题、或第一句话。 */
function opening(text: string): string {
	const line =
		text
			.trim()
			.split("\n")
			.find((l) => l.trim()) ?? "";
	const flat = line
		.replace(/^(?:#{1,6}|[-*]|\d+\.)\s+/, "")
		.replace(/\*\*|__|`/g, "")
		.trim();
	return /^.{8,}?(?:[。！？]|[.!?](?=\s))/u.exec(flat)?.[0] ?? flat;
}

/** 正在想：跟住最新的几行，上边渐隐。 */
function Live({ text }: { text: string }): ReactNode {
	const shown = useSmoothText(text, true);
	const ref = useRef<HTMLDivElement>(null);
	// biome-ignore lint/correctness/useExhaustiveDependencies: 文字变长就贴住最新一行
	useLayoutEffect(() => {
		const el = ref.current;
		if (!el) return;
		el.scrollTop = el.scrollHeight;
		el.toggleAttribute("data-clipped", el.scrollHeight > el.clientHeight + 1);
	}, [shown]);
	return (
		<div ref={ref} className="th-live">
			<Markdown text={shown} streaming />
		</div>
	);
}

/** 全文：很长的先限高，在里面滚；要一口气看完就展开。 */
function Full({ parts }: { parts: readonly ThoughtPart[] }): ReactNode {
	const ref = useRef<HTMLDivElement>(null);
	const [long, setLong] = useState(false);
	const [whole, setWhole] = useState(false);
	useEffect(() => {
		const el = ref.current;
		if (el) setLong(el.scrollHeight > el.clientHeight + 4);
	}, []);
	return (
		<>
			<div ref={ref} className="th-full" data-whole={whole ? "" : undefined}>
				{parts.map((p, i) => (
					<section key={i} className="th-part">
						{parts.length > 1 && p.ms !== undefined && (
							<small>{spell(Math.max(1_000, p.ms))}</small>
						)}
						{p.text ? (
							<Markdown text={p.text} streaming={p.streaming === true} />
						) : (
							<p>{say("thinkHidden")}</p>
						)}
					</section>
				))}
			</div>
			{long && (
				<button
					type="button"
					className="th-more"
					onClick={() => setWhole(!whole)}
				>
					{say(whole ? "showLess" : "showAll")}
				</button>
			)}
		</>
	);
}

export function Thought({
	id,
	parts,
}: {
	id: string;
	parts: readonly ThoughtPart[];
}): ReactNode {
	const onSheet = useContext(OnSheet);
	const [userOpen, setUserOpen] = useState<boolean | null>(null);
	const expand = useToolsExpand();
	const [epoch, setEpoch] = useState(expand.epoch);
	if (expand.epoch !== epoch) {
		setEpoch(expand.epoch);
		setUserOpen(null);
	}
	const last = parts.at(-1);
	const live = last?.streaming === true && last.text !== "";
	const empty = parts.every((p) => p.text === "");
	const tokens = parts.reduce((sum, p) => sum + (p.tokens ?? 0), 0);
	const open = !empty && (onSheet || (userOpen ?? expand.expanded));
	const card = useRef<HTMLDivElement>(null);
	const body = useExpand<HTMLDivElement>(open || live, card, 6);
	// 收起时里面还是刚才那副样子：看全文的收全文，正在想的收那几行
	const [full, setFull] = useState(open);
	if (open && !full) setFull(true);
	if (!open && live && full) setFull(false);
	const toggle = useCallback(() => setUserOpen(!open), [open]);
	const ms = parts.reduce<number | undefined>(
		(sum, p) => (p.ms === undefined ? sum : (sum ?? 0) + p.ms),
		undefined,
	);
	return (
		<div className="nt-item" data-thought="">
			<div data-block="proc">
				<div
					ref={card}
					className="tv-card"
					data-kind="think"
					data-open={body.shown ? "" : undefined}
					data-closing={body.closing ? "" : undefined}
				>
					<button
						type="button"
						className="sp-head"
						data-fold-key={`think:${id}`}
						data-kind="think"
						data-state={live ? "run" : "ok"}
						aria-expanded={empty ? undefined : open}
						disabled={empty}
						onClick={toggle}
						onKeyDown={walk}
					>
						<Tile glyph="think" hue="think" state={live ? "run" : "ok"} />
						<span className="sp-main">
							<span className="sp-title">
								{live
									? say("thinking")
									: parts.length > 1
										? say("thoughts", { count: parts.length })
										: say("think")}
							</span>
							<span className="sp-obj">
								{!open && !live && (
									<span>
										{empty
											? say("thinkHidden")
											: opening(parts.find((p) => p.text)?.text ?? "")}
									</span>
								)}
							</span>
						</span>
						<span className="sp-read">
							{live && last.since !== undefined && (
								<span className="sp-num">
									<Clock since={last.since} />
								</span>
							)}
							{!live && empty && tokens > 0 && (
								<span className="sp-num">{formatTokens(tokens)} token</span>
							)}
							{!live && ms !== undefined && (
								<span className="sp-num">{spell(Math.max(1_000, ms))}</span>
							)}
						</span>
						{!empty && <Chev />}
					</button>
					{body.shown && (
						<div
							ref={body.ref}
							className="tv-body"
							data-ask-scope="thinking"
							data-live={full ? undefined : ""}
						>
							{full ? <Full parts={parts} /> : <Live text={last?.text ?? ""} />}
						</div>
					)}
				</div>
			</div>
		</div>
	);
}
