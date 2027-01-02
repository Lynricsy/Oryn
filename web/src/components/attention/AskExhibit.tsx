/** 卡中间摆出来的东西：要删的那几条、命令、前后对比、发给谁。要批的内容都在这里，不折叠。 */
import { type ReactNode, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { artifactThumbnailUrl } from "../../api/artifact-queries";
import { useProjects, useProviders } from "../../api/queries";
import type { Exhibit } from "../../lib/ask-view";
import { formatBytes, formatOrbSpec, formatRelative } from "../../lib/format";
import { useHighlighted } from "../../lib/highlight";
import { urlHost } from "../../lib/url-host";
import { workAlertOf, workStateSummary } from "../../lib/work-state";
import { ShowAllLines } from "../../tool-render/all-lines";
import { DiffBlock } from "../../tool-render/parts";
import { ThreadFace } from "../rail/thread-face";
import "../../tool-render/tool-render.css";
import { useIndex } from "../../state/stores";
import { editRenderer } from "../../tool-render/tools/edit";
import { languageFromPath } from "../../tool-render/util";
import { ShellCommand } from "../thread/ShellCommand";
import { WorkspaceDeletionNote } from "../thread/WorkspaceDeletionNote";
import { Avatar, Badge, BrandMark } from "../ui/data";
import { Icon } from "../ui/icons";

const BOX = "ask-box rounded-md bg-[var(--ask-box)]";
const LONG = "ask-long text-sm";

export function AskExhibit({ show }: { show: Exhibit }): ReactNode {
	const { t } = useTranslation();
	switch (show.is) {
		case "items":
			return (
				<ul
					className={`ask-fade m-0 flex list-none flex-col gap-2 px-3.5 py-3 ${BOX}`}
				>
					{show.items.map((text, i) => (
						<li
							// biome-ignore lint/suspicious/noArrayIndexKey: 样例可能重名，次序固定
							key={i}
							className="flex min-w-0 items-center gap-2.5 text-muted text-sm"
						>
							<span className="grid h-4 w-4 shrink-0 place-items-center rounded-xs bg-fg/12">
								<Icon name="check" size={10} aria-hidden />
							</span>
							<span className="min-w-0 truncate">{text}</span>
						</li>
					))}
				</ul>
			);
		case "when":
			return (
				<div className={`flex flex-col gap-3 p-3.5 ${BOX}`}>
					<div className="flex flex-wrap items-end gap-x-2.5 gap-y-1.5">
						{show.time && (
							<span className="font-semibold text-[2rem] text-fg leading-none tracking-tight">
								{show.time}
							</span>
						)}
						<span className="font-medium text-fg text-sm leading-snug">
							{show.rule}
						</span>
					</div>
					{show.prompt && (
						<p className="m-0 whitespace-pre-wrap break-words border-border border-t pt-3 text-muted text-sm leading-relaxed">
							{show.prompt}
						</p>
					)}
				</div>
			);
		case "money":
			return (
				<div className={`flex items-end gap-1 px-4 py-4 ${BOX}`}>
					<span className="pb-0.5 font-medium text-lg text-muted leading-none">
						{show.currency === "CNY" ? "¥" : show.currency}
					</span>
					<span className="font-semibold text-[2.25rem] text-fg leading-none tracking-tight">
						{show.value}
					</span>
				</div>
			);
		case "wipe":
			return <WorkspaceDeletionNote wipe={show.wipe} backup={false} />;
		case "command":
			return (
				<div data-ask-long="" className={`px-3.5 py-3 ${LONG} ${BOX}`}>
					<ShellCommand command={show.text} />
				</div>
			);
		case "code":
			return <Code text={show.text} lang={show.lang} />;
		case "edit": {
			const Input = editRenderer.Input;
			return (
				show.approval.edit &&
				Input && (
					<div
						className="tv-card"
						style={{ border: 0, background: "transparent" }}
					>
						<ShowAllLines value>
							<Input
								name={show.approval.tool}
								args={show.approval.edit}
								plainOps
							/>
						</ShowAllLines>
					</div>
				)
			);
		}
		case "diff": {
			const { diff } = show;
			if (diff.omitted)
				return (
					<p className="m-0 text-muted text-sm">
						{t("assistant.card.diff.omitted", {
							before: formatBytes(diff.beforeBytes),
							after: formatBytes(diff.afterBytes),
						})}
					</p>
				);
			return diff.unified ? (
				// `.tv-card` 只为提供配色变量与等宽字体，外框由 DiffBlock 自己画
				<div
					className="tv-card"
					style={{ border: 0, background: "transparent" }}
				>
					<ShowAllLines value>
						<DiffBlock
							diff={diff.unified.replaceAll(
								"*** (changed)",
								`*** ${t("assistant.card.diff.changed")}`,
							)}
							lang={languageFromPath(diff.path)}
						/>
					</ShowAllLines>
				</div>
			) : (
				<p className="m-0 text-muted text-sm">
					{t("assistant.card.diff.unchanged")}
				</p>
			);
		}
		case "paths":
			return (
				<ul className="m-0 flex list-none flex-col gap-0.5 p-0 font-mono text-fg text-xs">
					{show.paths.map((p) => (
						<li key={p} className="[overflow-wrap:anywhere]">
							{p}
						</li>
					))}
				</ul>
			);
		case "targets":
			return (
				<ul className="m-0 flex list-none flex-col divide-y divide-border overflow-hidden rounded-md border border-border p-0">
					{show.card.targets.map((x) => (
						<li
							key={`${x.kind}:${x.value}`}
							className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1 px-3.5 py-2.5 text-sm"
						>
							<span className="min-w-0 text-fg [overflow-wrap:anywhere]">
								{x.value}
							</span>
							{!x.internal && (
								<Badge tone="warn">{t("ui.gate.external")}</Badge>
							)}
							{x.new && <Badge tone="warn">{t("ui.gate.newAddress")}</Badge>}
							{x.source && (
								<span className="text-muted text-xs">
									{t(`ui.gate.source.${x.source}`)}
								</span>
							)}
						</li>
					))}
				</ul>
			);
		case "size":
			return <Size resize={show.resize} />;
		case "page":
			return (
				<div className={`flex items-center gap-4 p-3.5 ${BOX}`}>
					<Sheet id={show.id} version={show.version} />
					<Facts facts={show.facts} className="min-w-0 flex-1" stacked />
				</div>
			);
		case "thread":
			return <Gone id={show.id} name={show.name} />;
		case "link":
			return <Connect name={show.name} url={show.url} />;
		case "desk":
			return <Desk kind={show.kind} />;
		case "facts":
			return <Facts facts={show.facts} className={`px-3.5 py-3 ${BOX}`} />;
		case "text":
			return (
				<p
					data-ask-long=""
					className={`m-0 whitespace-pre-wrap break-words px-3.5 py-3 text-fg leading-relaxed ${LONG} ${BOX}`}
				>
					{show.text}
				</p>
			);
	}
}

function Facts({
	facts,
	className,
	stacked = false,
}: {
	facts: Extract<Exhibit, { is: "facts" }>["facts"];
	className: string;
	stacked?: boolean;
}): ReactNode {
	return (
		<dl
			className={`m-0 grid text-sm ${stacked ? "gap-y-0.5" : "grid-cols-[max-content_minmax(0,1fr)] gap-x-4 gap-y-1.5"} ${className}`}
		>
			{facts.map((f) => (
				<div key={f.label} className="contents">
					<dt className={`text-muted ${stacked ? "text-xs" : ""}`}>
						{f.label}
					</dt>
					<dd
						className={`m-0 min-w-0 whitespace-pre-wrap text-fg [overflow-wrap:anywhere] ${stacked ? "leading-snug [&:not(:last-child)]:mb-2" : ""}`}
					>
						{f.value}
					</dd>
				</div>
			))}
		</dl>
	);
}

/** 要删的那条线程：谁做的、在哪个项目、多久没动；有没推送的提交就标出来。 */
function Gone({ id, name }: { id: string; name: string }): ReactNode {
	const { t } = useTranslation();
	const thread = useIndex((s) => s.threads[id]);
	const project = useProjects().data?.projects.find(
		(p) => p.id === thread?.projectId,
	);
	const risk = thread && workAlertOf(thread) === "push";
	return (
		<div className={`flex min-w-0 items-center gap-3 px-3.5 py-3 ${BOX}`}>
			<ThreadFace thread={thread} size={32} />
			<div className="flex min-w-0 flex-1 flex-col gap-0.5">
				<span className="truncate font-medium text-fg text-sm">{name}</span>
				{thread && (
					<span className="truncate text-muted text-xs">
						{[project?.name, formatRelative(thread.updatedAt)]
							.filter(Boolean)
							.join(" · ")}
					</span>
				)}
			</div>
			{risk && <Badge tone="warn">{workStateSummary(t, thread, "push")}</Badge>}
		</div>
	);
}

/**
 * 要公开的那一版的缩略图；没有就是文件图标。
 * 接口没有这一版的图时会拿更早一版顶上，同样是 200；只有正好是这一版才带 `immutable`，批准前不能看错版本。
 */
function Sheet({ id, version }: { id: string; version: number }): ReactNode {
	const [src, setSrc] = useState<string | null>(null);
	useEffect(() => {
		const stop = new AbortController();
		let url: string | undefined;
		fetch(artifactThumbnailUrl(id, version), { signal: stop.signal })
			.then(async (res) => {
				if (!res.ok || !res.headers.get("cache-control")?.includes("immutable"))
					return;
				const blob = await res.blob();
				if (stop.signal.aborted) return;
				url = URL.createObjectURL(blob);
				setSrc(url);
			})
			// 取不到就留着文件图标
			.catch(() => {});
		return () => {
			stop.abort();
			if (url) URL.revokeObjectURL(url);
			setSrc(null);
		};
	}, [id, version]);
	return (
		<span
			aria-hidden
			data-ask-sheet=""
			className="relative grid h-[68px] w-[104px] shrink-0 place-items-center overflow-hidden rounded-sm bg-panel text-ghost shadow-sm ring-1 ring-border"
		>
			{src ? (
				<img
					src={src}
					alt=""
					draggable={false}
					className="absolute inset-0 h-full w-full object-cover object-top"
				/>
			) : (
				<Icon name="fileText" size={24} />
			)}
		</span>
	);
}

/** Oryn 连到哪个服务：两块牌子和中间一段线，下面是它的地址。 */
function Connect({ name, url }: { name: string; url: string }): ReactNode {
	const host = urlHost(url);
	const tile =
		"grid h-11 w-11 shrink-0 place-items-center rounded-md bg-panel shadow-sm ring-1 ring-border";
	return (
		<div className={`flex flex-col items-center gap-2.5 px-4 py-4 ${BOX}`}>
			<div aria-hidden className="flex items-center">
				<span className={tile}>
					<BrandMark size={22} />
				</span>
				<span className="ask-wire h-0 w-14" />
				<span className={tile}>
					<Avatar name={name || host} size={26} />
				</span>
			</div>
			<span className="max-w-full font-mono text-muted text-xs [overflow-wrap:anywhere]">
				{host}
			</span>
		</div>
	);
}

/** 电脑上停着的那一步：登录、填验证码、过人工验证，或别的。 */
function Desk({
	kind,
}: {
	kind: Extract<Exhibit, { is: "desk" }>["kind"];
}): ReactNode {
	const line = "h-5 rounded-xs bg-fg/5 ring-1 ring-border";
	return (
		<div
			aria-hidden
			className={`flex justify-center overflow-hidden px-4 pt-4 ${BOX}`}
		>
			<div className="w-[220px] overflow-hidden rounded-t-md bg-panel shadow-md ring-1 ring-border">
				<div className="flex h-6 items-center gap-1 border-border border-b px-2.5">
					{[0, 1, 2].map((i) => (
						<span key={i} className="h-1.5 w-1.5 rounded-full bg-fg/15" />
					))}
				</div>
				<div className="flex h-[74px] items-center justify-center">
					{kind === "sign_in" ? (
						<div className="flex w-28 flex-col gap-1.5">
							<span className={line} />
							<span className={`flex items-center gap-1 px-2 ${line}`}>
								{[0, 1, 2, 3, 4, 5].map((i) => (
									<span key={i} className="h-1 w-1 rounded-full bg-fg/45" />
								))}
								<span className="ask-caret ml-0.5 h-3 w-px bg-accent" />
							</span>
						</div>
					) : kind === "code" ? (
						<div className="flex gap-1.5">
							{[0, 1, 2, 3, 4, 5].map((i) => (
								<span
									key={i}
									className={`grid h-7 w-5 place-items-center rounded-xs ring-1 ${i === 0 ? "bg-panel ring-accent" : "bg-fg/5 ring-border"}`}
								>
									{i === 0 && <span className="ask-caret h-3 w-px bg-accent" />}
								</span>
							))}
						</div>
					) : kind === "check" ? (
						<div className="flex h-9 w-36 items-center gap-2 rounded-xs bg-fg/5 px-2.5 ring-1 ring-border">
							<span className="h-4 w-4 rounded-xs bg-panel ring-1 ring-accent" />
							<span className="h-1.5 w-16 rounded-full bg-fg/15" />
						</div>
					) : (
						<Icon name="monitor" size={28} className="text-faint" />
					)}
				</div>
			</div>
		</div>
	);
}

function Code({
	text,
	lang,
}: {
	text: string;
	lang: string | null;
}): ReactNode {
	const html = useHighlighted(lang ? text : "", lang);
	const className = `m-0 whitespace-pre-wrap px-3.5 py-3 font-mono text-fg text-xs leading-relaxed [overflow-wrap:anywhere] ask-long ${BOX}`;
	return html === null ? (
		<pre data-ask-long="" className={className}>
			{text}
		</pre>
	) : (
		<pre
			data-ask-long=""
			className={className}
			// biome-ignore lint/security/noDangerouslySetInnerHtml: 内容由 highlight.js 转义过
			dangerouslySetInnerHTML={{ __html: html }}
		/>
	);
}

/** 从多大换到多大；取不到规格时只写类型名。 */
function Size({
	resize,
}: {
	resize: Extract<Exhibit, { is: "size" }>["resize"];
}): ReactNode {
	const provider = useIndex(
		(s) =>
			Object.values(s.orbs).find((o) => o.resize?.id === resize.id)?.providerId,
	);
	const types = useProviders().data?.providers.find(
		(p) => p.id === provider,
	)?.orbTypes;
	const one = (name: string, now: boolean) => {
		const type = types?.find((x) => x.name === name);
		return (
			<span
				className={`flex min-w-0 flex-col gap-1 ${now ? "text-fg" : "text-muted"}`}
			>
				<span className="font-semibold text-lg leading-tight [overflow-wrap:anywhere]">
					{name}
				</span>
				{type && (
					<span className="text-sm leading-none tabular-nums">
						{formatOrbSpec(type.cpus, type.memoryMB)}
					</span>
				)}
			</span>
		);
	};
	return (
		<div className={`flex items-center gap-5 p-3.5 ${BOX}`}>
			{one(resize.fromType, false)}
			<Icon
				name="chevronRight"
				size={14}
				aria-hidden
				className="shrink-0 text-faint"
			/>
			{one(resize.toType, true)}
		</div>
	);
}
