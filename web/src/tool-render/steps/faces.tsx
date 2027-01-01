/** 点开后放在原卡上面的画面：没过的测试、图片、线程、记忆。其余点开直接是原卡。 */

import { type ReactNode, useMemo } from "react";
import { ThreadCard } from "../../components/space/ThreadCard";
import { Clip } from "../Clip";
import { PictureStrip } from "../parts";
import { outcomeOf, type RosterRow } from "../registry";
import { detailsRecord, resultImagesOf, resultTextOf, str } from "../util";
import {
	baseOf,
	failLines,
	type StepKind,
	type StepProps,
	testsOf,
	verdictOf,
} from "./info";
import { say } from "./say";

/** 点画面任何一处都等于点卡头；键盘走卡头的按钮。 */
function Board({
	p,
	className,
	children,
}: {
	p: StepProps;
	className: string;
	children: ReactNode;
}): ReactNode {
	return (
		// biome-ignore lint/a11y/useKeyWithClickEvents: 键盘走卡头的按钮，这里只是更大的点击面
		// biome-ignore lint/a11y/noStaticElementInteractions: 同上
		<div
			className={`sp-face ${className}`}
			onClick={(e) => {
				if ((e.target as HTMLElement).closest("a, button, img")) return;
				p.onToggle();
			}}
		>
			{children}
		</div>
	);
}

/* ------------------------------------------------------------------ 测试 */

/** `文件 > 分组 > 用例`：留用例名和文件名，中间的分组点开再看。 */
function splitTest(title: string): { name: string; file: string | null } {
	const parts = title.split(" > ");
	const file = /\.\w+$/.test(parts[0] ?? "") ? baseOf(parts[0] ?? "") : null;
	return { name: parts[parts.length - 1] ?? title, file };
}

/** 没过的那一项：期望和实际；认不出时列名字。分数已经在行里，这里不重复。 */
export function TestFace({
	p,
	className = "",
}: {
	p: StepProps;
	className?: string;
}): ReactNode {
	const { result } = p.renderProps;
	const n = useMemo(() => testsOf(p.renderProps), [p.renderProps]);
	const v = useMemo(() => verdictOf(resultTextOf(result)), [result]);
	if (!n || n.failed === 0) return null;
	const names = v ? [] : n.names.map(splitTest);
	const why = v || names.length > 0 ? [] : failLines(result);
	// 合着时只占一行：第一项没过的，和它的期望、实际
	if (className) {
		const first = names[0];
		return (
			<Board p={p} className={`fx-test ${className}`}>
				<span>
					{v?.name ?? first?.name ?? why[0]}
					{v ? (
						<em>{say("verdict", { want: v.want, got: v.got })}</em>
					) : (
						first?.file && <em>{first.file}</em>
					)}
				</span>
			</Board>
		);
	}
	return (
		<Board p={p} className="fx-test">
			<Clip kind="in">
				{v && (
					<>
						<b>{v.name}</b>
						<dl>
							<dt>{say("wanted")}</dt>
							<dd>{v.want}</dd>
							<dt>{say("got")}</dt>
							<dd data-bad="">{v.got}</dd>
						</dl>
					</>
				)}
				{names.map((x) => (
					<span key={x.name}>
						{x.name}
						{x.file && <em>{x.file}</em>}
					</span>
				))}
				{why.map((l) => (
					<span key={l}>{l}</span>
				))}
			</Clip>
		</Board>
	);
}

/* ------------------------------------------------------------------ 图 */

function ImageFace({ p }: { p: StepProps }): ReactNode {
	const { name, args, result } = p.renderProps;
	const images = useMemo(() => resultImagesOf(result), [result]);
	const url = str(detailsRecord(result)?.url) ?? str(args.url);
	const browser = str(detailsRecord(result)?.browser);
	if (images.length === 0) return null;
	return (
		<Board p={p} className="fx-photo">
			{url && /^(?:browser|puppeteer)$/.test(name) && (
				<Address url={url} browser={browser} />
			)}
			<PictureStrip images={images} />
		</Board>
	);
}

const Address = ({ url, browser }: { url: string; browser: string | null }) => (
	<div className="fx-address">
		<i aria-hidden="true" />
		<i aria-hidden="true" />
		<i aria-hidden="true" />
		{/^https?:\/\//.test(url) ? (
			<a href={url} target="_blank" rel="noreferrer">
				{url.replace(/^https?:\/\//, "")}
			</a>
		) : (
			<span>{url}</span>
		)}
		{browser && <em>{browser}</em>}
	</div>
);

/* ------------------------------------------------------------------ 子 agent 与线程 */

type Mood = "done" | "running" | "failed" | "aborted";
export function moodOf(row: RosterRow | undefined, settled: boolean): Mood {
	if (row?.kind === "result") {
		const o = outcomeOf(row.res);
		return o === "done" || o === "mergeFailed" ? "done" : o;
	}
	const s = row ? str(row.p.status) : null;
	if (s === "completed") return "done";
	if (s === "failed" || s === "aborted") return s;
	return settled && !row ? "done" : "running";
}

function ThreadFaceBoard({ p }: { p: StepProps }): ReactNode {
	const { args, result } = p.renderProps;
	const d = detailsRecord(result);
	const id =
		str(d?.threadId) ??
		(Array.isArray(d?.threadIds) ? str(d.threadIds[0]) : null) ??
		str(args.threadId) ??
		str(args.thread);
	const said = str(args.message) ?? str(args.prompt);
	return (
		<Board p={p} className="fx-thread">
			{said && <blockquote>{said.split("\n")[0]}</blockquote>}
			{id && <ThreadCard threadId={id} />}
		</Board>
	);
}

/* ------------------------------------------------------------------ 其余 */

/** 点开时放在原卡上面的画面；没有的直接是原卡。 */
export function StepFace({
	p,
	kind,
}: {
	p: StepProps;
	kind: StepKind;
}): ReactNode {
	switch (kind) {
		case "test":
			return p.status === "err" ? <TestFace p={p} /> : null;
		case "image":
			return p.status === "ok" ? <ImageFace p={p} /> : null;
		case "thread":
			return p.status === "ok" ? <ThreadFaceBoard p={p} /> : null;
		default:
			// 标题写的是人话，真正调的是哪个方法在这里
			return p.mcp ? (
				<Board p={p} className="fx-origin">
					<code>{`${p.mcp.server} / ${p.mcp.tool}`}</code>
				</Board>
			) : null;
	}
}
