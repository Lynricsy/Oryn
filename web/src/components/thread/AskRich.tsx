/**
 * 提问表单的内容渲染：等着作答的卡片（`AskFormView`）与答完后对话里的提问记录（`tool-render/tools/ask`）共用。
 * 文字里的引用（文件、线程、artifact、PR、`$$IMG1$$`……）与助手正文同一套显示：独占一段是卡片或整图，句中是药丸，见
 * `lib/ask-refs`。引用怎么解析由 `AskScope` 给出；没有它时（测试、独立渲染）只有网页链接可点。
 */
import {
	createContext,
	Fragment,
	type ReactNode,
	useCallback,
	useContext,
	useEffect,
	useMemo,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import type { Entry, Orb } from "../../api/client";
import { assistantFileContentUrl } from "../../api/library-queries";
import {
	type AskFormBlock,
	type RichNode,
	resolveFormImageSource,
	richNodesToPlainText,
	sanitizeSvgMarkup,
} from "../../lib/ask-form";
import {
	type AskToken,
	askTokens,
	type OptionMediaToken,
	soleRef,
} from "../../lib/ask-refs";
import { FILE_ID_RE } from "../../lib/attachments";
import { classifyTarget, mediaOf } from "../../lib/embed-target";
import { type FileSource, orbFileSource } from "../../lib/file-source";
import { createImageUrl, revokeImageUrl } from "../../lib/image-blob";
import { rasterMime } from "../../lib/image-src";
import { keyed } from "../../lib/keys";
import { SVG_THEME_VARS } from "../../lib/svg-theme";
import { indexStore, peekThreadStore, useThread } from "../../state/stores";
import { uiStore } from "../../state/ui";
import { isRecord } from "../../tool-render/util";
import { useMarkdownEmbeds } from "../embeds";
import { Markdown, type MarkdownEmbeds } from "../markdown/Markdown";
import { parseLocation } from "../markdown/refs";
import { Icon } from "../ui/icons";
import {
	AskPicture,
	PictureScopeContext,
	PictureSizeContext,
} from "./AskPicture";

interface AskRefs {
	threadId: string;
	/** 题干与说明用：图片能点开 */
	embeds: MarkdownEmbeds;
	/** 选项与表单的图用：由 `AskImage` 自己接点开 */
	plain: MarkdownEmbeds;
	/** 答完后的记录：图片取提问当时的存档，不去读 orb 上现在的文件 */
	record: boolean;
	/** 文件只认文件库（协调对话的提问）：本地图片也不去 orb 取 */
	libraryOnly: boolean;
}

const AskRefsContext = createContext<AskRefs | null>(null);

/** 当前作用域的引用能力；没有 `AskScope` 时为 undefined。 */
function useAskEmbeds(): MarkdownEmbeds | undefined {
	return useContext(AskRefsContext)?.embeds;
}

/** 发起这次提问的助手消息：它带着提问时存下的图片。 */
function askEntryId(
	entries: readonly Entry[],
	toolCallId: string | undefined,
): string | undefined {
	if (toolCallId === undefined) return undefined;
	return entries.findLast((e) => {
		const message = isRecord(e.payload) ? e.payload.message : undefined;
		return (
			isRecord(message) &&
			Array.isArray(message.content) &&
			message.content.some((b) => isRecord(b) && b.id === toolCallId)
		);
	})?.entryId;
}

/** 给里面的题目提供引用能力。`toolCallId` 表示这是答完后的记录。 */
export function AskScope({
	threadId,
	text,
	toolCallId,
	libraryOnly = false,
	readOnly = false,
	openArtifact,
	children,
}: {
	threadId: string;
	/** 提问全文：有 `$$IMG1$$` 时才去找主人发过的附件 */
	text: string;
	toolCallId?: string;
	/** Space 协调者的提问：文件只认本对话附件与共享文件，网页图片不自动加载 */
	libraryOnly?: boolean;
	readOnly?: boolean;
	openArtifact?(id: string): void;
	children: ReactNode;
}): ReactNode {
	const entries = useThread(threadId, (s) => s.entries);
	const threadCwd = useThread(threadId, (s) => s.thread?.cwd);
	const entryId = useMemo(
		() => askEntryId(entries, toolCallId),
		[entries, toolCallId],
	);
	// 提问卡不是对话里的一条回复，没有快照：范围同协调者的回复，只读本对话的附件与共享文件
	const libraryUrl = useCallback(
		(target: string) => {
			const id = FILE_ID_RE.exec(target)?.[1];
			const own =
				target.startsWith(`~/library/threads/${threadId}/`) ||
				target.startsWith("~/library/shared/");
			return id && own
				? assistantFileContentUrl(id, mediaOf(target) !== null)
				: undefined;
		},
		[threadId],
	);
	const base = useMarkdownEmbeds({
		entries,
		entryId,
		snapshotOnly: false,
		libraryOnly,
		libraryUrl: libraryOnly && !readOnly ? libraryUrl : undefined,
		compact: true,
		text,
		threadId,
		threadCwd,
		readOnly,
		openArtifact,
	});
	const record = toolCallId !== undefined;
	const refs = useMemo<AskRefs>(() => {
		const plain: MarkdownEmbeds = libraryOnly
			? {
					...base,
					image: (p) =>
						classifyTarget(p.target).kind === "http" ? (
							<WebLink href={p.target}>{p.alt || p.target}</WebLink>
						) : (
							base.image(p)
						),
				}
			: base;
		return {
			threadId,
			record,
			libraryOnly,
			plain,
			embeds: {
				...plain,
				image: (p) => {
					if (p.live || !isPicture(p.target, libraryOnly))
						return plain.image(p);
					// 写在一句话里的也另起一行放大：压成一行字那么高就看不清了
					const shown = plain.image({ ...p, solo: true });
					return (
						<AskPicture source={p.target} name={p.alt}>
							{shown ?? (
								<img
									src={p.target}
									alt={p.alt}
									title={p.title}
									loading="lazy"
									referrerPolicy="no-referrer"
									className="ask-pic-img"
								/>
							)}
						</AskPicture>
					);
				},
				atom: (p) =>
					p.solo && !p.live && p.name.startsWith("IMG") ? (
						<AskPicture source={p.name} name="">
							{plain.atom(p)}
						</AskPicture>
					) : (
						plain.atom(p)
					),
			},
		};
	}, [threadId, record, base, libraryOnly]);
	return (
		<AskRefsContext value={refs}>
			<PictureScopeContext value={threadId}>{children}</PictureScopeContext>
		</AskRefsContext>
	);
}

/** 会画成图片的地址：工作区或文件库里的图，以及能直接显示的网页图片。 */
function isPicture(target: string, libraryOnly: boolean): boolean {
	const t = classifyTarget(target);
	if (t.kind === "http")
		return !libraryOnly && (t.media?.kind ?? "image") === "image";
	return t.kind === "local" && t.media?.kind === "image";
}

/** 等着作答的卡片打开 artifact：就在这条对话的页面上时开右面板，别处（首页、收件箱）开整页。 */
export function artifactOpener(
	threadId: string,
): ((id: string) => void) | undefined {
	return window.location.pathname.endsWith(`/t/${threadId}`)
		? (id) => uiStore.getState().openArtifact(threadId, id)
		: undefined;
}

function WebLink({
	href,
	children,
}: {
	href: string;
	children: ReactNode;
}): ReactNode {
	return (
		<a
			href={href}
			target="_blank"
			rel="noopener noreferrer"
			className="text-accent-ink underline decoration-accent/40 underline-offset-2 transition-colors duration-150 [overflow-wrap:anywhere] hover:decoration-accent"
		>
			{children}
		</a>
	);
}

function Token({
	token,
	solo = false,
	option = false,
}: {
	token: AskToken;
	solo?: boolean;
	/** 在选项的文字里：图片另排在下面（`OptionMedia`），这里只留说明 */
	option?: boolean;
}): ReactNode {
	const embeds = useAskEmbeds();
	switch (token.kind) {
		case "text":
			return token.text;
		case "code": {
			const loc = embeds && parseLocation(token.text);
			if (loc)
				return embeds.location({
					path: loc.path,
					line: loc.line,
					text: token.text,
					code: true,
					live: false,
				});
			return <code className="md-inline-code">{token.text}</code>;
		}
		case "atom":
			return embeds
				? embeds.atom({ name: token.name, solo, live: false })
				: `$$${token.name}$$`;
		case "strong":
			return (
				<strong className="font-semibold text-fg">
					<RichContent nodes={token.children} option={option} />
				</strong>
			);
		case "em":
			return (
				<em>
					<RichContent nodes={token.children} option={option} />
				</em>
			);
		case "link": {
			const text = richNodesToPlainText(token.children);
			const children = text ? (
				<RichContent nodes={token.children} option={option} />
			) : (
				token.href
			);
			const ref = embeds?.link({
				target: token.href,
				href: token.href,
				text,
				children,
				solo,
				live: false,
			});
			if (ref !== undefined) return ref;
			return /^(?:https?|mailto):/i.test(token.href) ? (
				<WebLink href={token.href}>{children}</WebLink>
			) : (
				children
			);
		}
		case "br":
			return <br />;
		case "image":
			return option ? (
				token.alt || token.src
			) : (
				<AskImage src={token.src} alt={token.alt} />
			);
	}
}

/** 纯文字的题干：按 Markdown 排，引用同上。`heading` 时当一张卡的标题，字号由外面的 `--ask-title` 定。 */
export function AskProse({
	text,
	heading = false,
}: {
	text: string;
	heading?: boolean;
}): ReactNode {
	return (
		<div
			className={`min-w-0 ${heading ? "[&_.md]:font-semibold [&_.md]:text-[length:var(--ask-title)]! [&_.md]:leading-snug! [&_.md>*+*]:font-normal [&_.md>*+*]:text-muted [&_.md>*+*]:text-sm" : "[&_.md]:text-sm! [&_.md]:leading-relaxed!"}`}
		>
			<Markdown text={text} embeds={useAskEmbeds()} />
		</div>
	);
}

/** 选项的文字已经拆成标题与说明时用；`nodes` 是解析好的富文本时用 `RichContent`。 */
export function RichText({
	text,
	option,
}: {
	text: string;
	option?: boolean;
}): ReactNode {
	return askTokens(text).map((token, i) => (
		// biome-ignore lint/suspicious/noArrayIndexKey: 同一段文字拆出的记号次序固定
		<Token key={i} token={token} option={option} />
	));
}

export function RichContent({
	nodes,
	option,
}: {
	nodes: readonly RichNode[];
	option?: boolean;
}): ReactNode {
	return nodes.map((node, i) => (
		// biome-ignore lint/suspicious/noArrayIndexKey: 节点次序固定
		<Fragment key={i}>
			{node.kind === "text" ? (
				<RichText text={node.text} option={option} />
			) : (
				<Token token={node} option={option} />
			)}
		</Fragment>
	));
}

/** 选项文字下面的图片。放在 `<label>` 与作答按钮外面：点图是放大，点文字才是选。 */
export function OptionMedia({
	media,
	className = "",
}: {
	media: readonly OptionMediaToken[];
	className?: string;
}): ReactNode {
	const plain = useContext(AskRefsContext)?.plain;
	if (media.length === 0) return null;
	return (
		<div
			data-ask-option-media=""
			className={`flex flex-wrap items-start gap-2 ${className}`}
		>
			{keyed(media, "m").map(({ key, item: token }) => {
				if (token.kind === "image")
					return (
						<AskImage
							key={key}
							src={token.src}
							alt={token.alt}
							option={
								media.length > 1 && token.alt && token.alt !== token.option
									? `${token.option} · ${token.alt}`
									: token.option
							}
						/>
					);
				if (plain && token.kind === "atom" && token.name.startsWith("IMG"))
					return (
						<AskPicture key={key} source={token.name} name={token.option}>
							{plain.atom({
								name: token.name,
								solo: true,
								live: false,
								eager: true,
							})}
						</AskPicture>
					);
				return <Token key={key} token={token} solo />;
			})}
		</div>
	);
}

/** 独立成段的内容：只有一个引用时显示成卡片或整图。 */
function BlockContent({ nodes }: { nodes: readonly RichNode[] }): ReactNode {
	const sole = soleRef(nodes);
	return sole ? <Token token={sole} solo /> : <RichContent nodes={nodes} />;
}

export function AskDetails({
	open,
	summary,
	children,
}: {
	open?: boolean;
	summary: readonly RichNode[];
	children: ReactNode;
}): ReactNode {
	return (
		<details
			open={open}
			className="rounded-lg border border-border/80 bg-inset/50 px-3 py-2 text-[13px]"
		>
			<summary className="cursor-pointer select-none font-medium text-fg">
				<RichContent nodes={summary} />
			</summary>
			<div className="mt-2 flex flex-col gap-2">{children}</div>
		</details>
	);
}

/** 题目之外的说明块；折叠块与题目里还有控件，由各自的使用者排。 */
export function StaticBlock({
	block,
}: {
	block: Exclude<AskFormBlock, { kind: "field" | "details" }>;
}): ReactNode {
	switch (block.kind) {
		case "heading":
			return (
				<h4 className="font-semibold text-sm text-fg leading-snug">
					<RichContent nodes={block.nodes} />
				</h4>
			);
		case "paragraph":
			return (
				// 段落里可能有卡片与图片，用 div
				<div className="text-[13px] text-muted leading-relaxed">
					<BlockContent nodes={block.nodes} />
				</div>
			);
		case "list": {
			const ListTag = block.ordered ? "ol" : "ul";
			return (
				<ListTag
					className={`${block.ordered ? "list-decimal" : "list-disc"} flex flex-col gap-1 pl-5 text-[13px] text-muted leading-relaxed`}
				>
					{block.items.map((item, idx) => (
						// biome-ignore lint/suspicious/noArrayIndexKey: 列表项无稳定 id
						<li key={idx}>
							<BlockContent nodes={item} />
						</li>
					))}
				</ListTag>
			);
		}
		case "pre":
			return (
				<pre className="m-0 max-h-52 overflow-auto rounded-lg border border-border/70 bg-inset px-3 py-2 font-mono text-2xs text-fg leading-relaxed">
					{block.text}
				</pre>
			);
		case "blockquote":
			return (
				<blockquote className="m-0 rounded-r-lg border-accent/50 border-l-2 bg-inset/60 py-1.5 pr-3 pl-3 text-[13px] text-muted leading-relaxed">
					<RichContent nodes={block.nodes} />
				</blockquote>
			);
		case "hr":
			return <hr className="my-1 border-0 border-border border-t" />;
		case "table":
			return (
				<div className="overflow-x-auto rounded-lg border border-border/90 bg-panel/60">
					<table className="w-full border-collapse text-xs">
						<tbody>
							{keyed(block.rows, "r").map(({ key: rk, item: row }, ri) => (
								<tr
									key={rk}
									className={`${ri < block.headerRows ? "bg-raised/85 font-medium text-fg" : "text-muted"} ${ri > 0 ? "border-border/80 border-t" : ""}`}
								>
									{keyed(row, "c").map(({ key: ck, item: cell }) => (
										<td
											key={ck}
											className="px-3 py-1.5 text-left align-top tabular-nums"
										>
											<RichContent nodes={cell} />
										</td>
									))}
								</tr>
							))}
						</tbody>
					</table>
				</div>
			);
		case "image":
			return (
				<AskImage
					src={block.src}
					alt={block.alt}
					width={block.width}
					height={block.height}
				/>
			);
		case "svg":
			return (
				<figure className="m-0">
					<AskPicture source={block.markup} name={block.alt}>
						<AskFormSvg markup={block.markup} alt={block.alt} />
					</AskPicture>
					{block.alt && (
						<figcaption className="mt-2 text-center text-faint text-xs">
							{block.alt}
						</figcaption>
					)}
				</figure>
			);
	}
}

/** 表单与选项里的图片、视频与音频。工作区里的栅格图与 SVG 在等着作答时直接读 orb；其余与助手正文同一套。 */
function AskImage({
	option,
	...props
}: {
	src: string;
	alt: string;
	width?: string;
	height?: string;
	/** 选项里的图片：放大看时的标题，说明已经写在选项文字里 */
	option?: string;
}): ReactNode {
	const refs = useContext(AskRefsContext);
	const target = classifyTarget(props.src);
	const orbImage =
		target.kind === "local" &&
		(target.media === null || target.media.kind === "image");
	const embedded =
		refs && !(orbImage && !refs.record && !refs.libraryOnly)
			? refs.plain.image({
					target: props.src,
					alt: props.alt,
					solo: true,
					live: false,
					// 翻着比要每个选项的图都在，滚到才载入就会缺
					eager: option !== undefined,
				})
			: undefined;
	if (refs && embedded !== undefined && !isPicture(props.src, refs.libraryOnly))
		return embedded;
	const picture = (
		<AskPicture source={props.src} name={option ?? props.alt}>
			{embedded ?? <OrbImage threadId={refs?.threadId ?? ""} {...props} />}
		</AskPicture>
	);
	// 选项里的说明已经写在选项文字里；助手正文那套图也不另写说明
	if (!props.alt || option !== undefined || embedded !== undefined)
		return picture;
	return (
		<figure className="m-0">
			{picture}
			<figcaption className="mt-1.5 text-center text-faint text-xs">
				{props.alt}
			</figcaption>
		</figure>
	);
}

/**
 * 同一 orb / 线程同时在途的 fs/roots 请求合并为一个（一份表单里的多张相对路径图片同时加载）；
 * 结算后即移除，不跨表单缓存，工作目录变了也不会读到旧值。
 */
const inflightWorkdir = new Map<string, Promise<string | undefined>>();

function orbWorkdir(
	source: FileSource,
	key: string,
): Promise<string | undefined> {
	let pending = inflightWorkdir.get(key);
	if (!pending) {
		pending = source
			.roots()
			.then(([workspace]) => workspace?.path)
			.finally(() => inflightWorkdir.delete(key));
		inflightWorkdir.set(key, pending);
	}
	return pending;
}

function getThreadOrbInfo(
	threadId: string,
): { orbId: string; offline: boolean; cwd?: string } | null {
	const s = peekThreadStore(threadId)?.getState();
	const orbId = s?.thread?.orbId ?? s?.orb?.id;
	if (!orbId) return null;
	const fromIndex: Orb | undefined = indexStore.getState().orbs[orbId];
	const fromThread = s?.orb?.id === orbId ? s.orb : undefined;
	const orb =
		fromIndex && fromThread
			? fromIndex.stateChangedAt >= fromThread.stateChangedAt
				? fromIndex
				: fromThread
			: (fromIndex ?? fromThread);
	if (!orb || orb.state === "deleted") return null;
	return {
		orbId,
		offline: orb.state === "stopped",
		cwd: s?.thread?.cwd,
	};
}

/** 安全渲染清洗后的内联 SVG，并桥接 omp 主题变量。 */
function AskFormSvg({
	markup,
	alt,
}: {
	markup: string;
	alt: string;
}): ReactNode {
	const hostRef = useRef<HTMLDivElement>(null);
	const report = useContext(PictureSizeContext);
	useEffect(() => {
		const host = hostRef.current;
		if (!host) return;
		host.innerHTML = markup;
		const { width = 0, height = 0 } =
			host.querySelector("svg")?.viewBox?.baseVal ?? {};
		report?.({ width, height });
	}, [markup, report]);
	return (
		<div
			className="overflow-hidden rounded-lg border border-border/80 bg-inset/65 p-3"
			style={SVG_THEME_VARS}
		>
			<div
				ref={hostRef}
				role="img"
				aria-label={alt || undefined}
				className="flex max-h-72 items-center justify-center overflow-auto text-fg [&_svg]:block [&_svg]:h-auto [&_svg]:max-h-64 [&_svg]:max-w-full"
			/>
		</div>
	);
}

/** 渲染表单中的图片：支持外链、安全栅格 data URI、data SVG 与 orb 工作区本地图片；放大由外面的 `AskPicture` 接。 */
function OrbImage({
	threadId,
	src,
	alt,
	width,
	height,
}: {
	threadId: string;
	src: string;
	alt: string;
	width?: string;
	height?: string;
}): ReactNode {
	const { t } = useTranslation();
	const report = useContext(PictureSizeContext);
	const cwd = useThread(threadId, (s) => s.thread?.cwd);
	const resolved = useMemo(() => resolveFormImageSource(src, cwd), [src, cwd]);
	const [blobUrl, setBlobUrl] = useState<string | null>(null);
	const [orbSvg, setOrbSvg] = useState<string | null>(null);
	const [loading, setLoading] = useState(resolved.kind === "orb");
	const [failed, setFailed] = useState(resolved.kind === "invalid");

	useEffect(() => {
		if (failed) report?.(null);
	}, [failed, report]);

	useEffect(() => {
		if (resolved.kind !== "orb") {
			setBlobUrl(null);
			setOrbSvg(null);
			setLoading(false);
			setFailed(resolved.kind === "invalid");
			return;
		}
		const info = getThreadOrbInfo(threadId);
		if (!info) {
			setLoading(false);
			setFailed(true);
			return;
		}
		let alive = true;
		let createdUrl: string | null = null;
		setLoading(true);
		setFailed(false);
		setOrbSvg(null);
		const source = orbFileSource(info.orbId, threadId, {
			offline: info.offline,
		});
		// 线程没有自己的 cwd 时（普通 orb 线程），omp 的工作目录就是 orb 的缺省工作目录：
		// 相对路径以 fs/roots 给出的 workdir 为基准，orbd 只接受绝对路径或 `~/…`
		const first = resolved.paths[0] ?? "";
		const relative = !first.startsWith("/") && !first.startsWith("~/");
		void (
			relative
				? orbWorkdir(
						source,
						`${info.orbId}\n${threadId}\n${info.offline}`,
					).then((workdir) => {
						const base = workdir
							? resolveFormImageSource(src, workdir)
							: resolved;
						return base.kind === "orb" ? base.paths : resolved.paths;
					})
				: Promise.resolve(resolved.paths)
		)
			.then(async (paths) => {
				for (const p of paths.slice(0, -1)) {
					if (!alive) return null;
					const blob = await source.readBlob(p).catch(() => null);
					if (blob) return { path: p, blob };
				}
				const path = paths.at(-1) ?? "";
				return alive ? { path, blob: await source.readBlob(path) } : null;
			})
			.then(async (hit) => {
				if (!alive || !hit) return;
				const { blob } = hit;
				const lowerPath = hit.path.toLowerCase();
				if (
					lowerPath.endsWith(".svg") ||
					blob.type.toLowerCase().includes("image/svg")
				) {
					const clean = sanitizeSvgMarkup(await blob.text());
					if (!alive) return;
					if (clean) {
						setOrbSvg(clean);
						setBlobUrl(null);
					} else {
						setFailed(true);
					}
					setLoading(false);
					return;
				}
				const safeMime =
					blob.type && rasterMime(blob.type) ? blob.type : undefined;
				const typed = safeMime ? new Blob([blob], { type: safeMime }) : blob;
				createdUrl = createImageUrl(typed);
				setBlobUrl(createdUrl);
				setLoading(false);
			})
			.catch(() => {
				if (!alive) return;
				setFailed(true);
				setLoading(false);
			});
		return () => {
			alive = false;
			if (createdUrl) revokeImageUrl(createdUrl);
		};
	}, [resolved, src, threadId]);

	if (resolved.kind === "svg") {
		return <AskFormSvg markup={resolved.markup} alt={alt} />;
	}
	if (orbSvg) {
		return <AskFormSvg markup={orbSvg} alt={alt} />;
	}

	const imgUrl =
		resolved.kind === "external" || resolved.kind === "data"
			? resolved.url
			: blobUrl;

	if (loading)
		return (
			<div data-pending="" className="text-faint text-xs">
				<Icon name="image" size={18} className="mr-2 opacity-60" />
				{alt || src}
			</div>
		);

	if (failed || !imgUrl) {
		return (
			<div className="flex items-center gap-2 rounded-lg border border-border/80 bg-inset/65 px-3 py-2.5 text-muted text-xs">
				<Icon name="image" size={15} className="shrink-0 text-faint" />
				<div className="min-w-0 flex-1">
					<div className="truncate font-medium text-fg">
						{alt || t("ui.imageLoadFailed")}
					</div>
					<div className="truncate font-mono text-2xs text-faint">{src}</div>
				</div>
			</div>
		);
	}

	return (
		<img
			src={imgUrl}
			alt={alt}
			referrerPolicy={resolved.kind === "external" ? "no-referrer" : undefined}
			// 表单写了尺寸的照它的
			style={
				width || height ? { width, height, aspectRatio: "auto" } : undefined
			}
			onError={() => setFailed(true)}
			className="ask-pic-img"
		/>
	);
}
