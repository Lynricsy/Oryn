/**
 * 重新设计的 `ask` / `form` 交互问卷视图。
 *
 * 特性：
 * - 完整支持 omp `ask` 工具的 HTML 富文本、表格、代码块、引用、折叠块、图片（外链 / data URI / 工作区本地路径）与主题自适应内联 SVG；
 * - 卡片化单选/多选控件（自动拆解主标题与副说明、融入式「其他」自由输入）、精致下拉框与全类型输入校验；
 * - 独立可滚动内容区 + 固定底栏（进度读数、快捷键提交、清晰主次按钮）。
 */
import {
	createContext,
	Fragment,
	type ReactNode,
	useCallback,
	useContext,
	useEffect,
	useId,
	useLayoutEffect,
	useMemo,
	useRef,
	useState,
} from "react";
import { flushSync } from "react-dom";
import { useTranslation } from "react-i18next";
import type { Orb } from "../../api/client";
import {
	type AskChoiceField,
	type AskFieldValue,
	type AskFormBlock,
	type AskFormDoc,
	type AskFormField,
	type AskFormValues,
	type AskTextField,
	type AskValidationError,
	askFormTitle,
	buildAskFormData,
	createInitialFormValues,
	fieldPrompts,
	isFieldAnswered,
	parseAskHtml,
	type RichNode,
	resolveAskFormDoc,
	resolveFormImageSource,
	richNodesToPlainText,
	sanitizeSvgMarkup,
	splitOptionLabel,
	validateAskForm,
} from "../../lib/ask-form";
import {
	askFormMessage,
	hasPlainPassword,
	insertSecretRef,
	isSecretRef,
} from "../../lib/ask-secret";
import { normalizePaste } from "../../lib/composer-tokens";
import { useMounted } from "../../lib/dialog-draft";
import { type FileSource, orbFileSource } from "../../lib/file-source";
import { createImageUrl, revokeImageUrl } from "../../lib/image-blob";
import { rasterMime } from "../../lib/image-src";
import { isImeKeyEvent } from "../../lib/ime";
import { keyed } from "../../lib/keys";
import {
	type DetectedSecretSpan,
	detectPastedSecrets,
} from "../../lib/secret-detect";
import { SVG_THEME_VARS } from "../../lib/svg-theme";
import { useCoarsePointer } from "../../lib/viewport";
import type {
	ExtensionUiRequestOf,
	ExtensionUiResponse,
} from "../../omp/types";
import { type AskField, useAskDraft } from "../../state/ask-drafts";
import { useAskKeyCard } from "../../state/ask-keys";
import { declineAsk } from "../../state/ask-send";
import { indexStore, peekThreadStore, useThread } from "../../state/stores";
import { useSecretPrompt, withSecretRefs } from "../composer/useSecretPrompt";
import { CardScroll } from "../ui/CardScroll";
import { ImageViewer } from "../ui/ImageViewer";
import { Icon } from "../ui/icons";
import {
	Button,
	IconButton,
	Kbd,
	Select,
	TextArea,
	TextInput,
} from "../ui/primitives";
import { AskTypedNote, ButtonKey } from "./AskBody";
import { AskSecretPanel } from "./AskSecretPanel";

type Answer = (response: ExtensionUiResponse, message?: string) => void;

/** 打开「插入密钥」：选好的引用写进这一题输入框的选区。没有提供时（表单不是 agent 的提问）不给按钮。 */
const InsertSecretContext = createContext<
	((name: string, input: TextControl, opener: HTMLElement) => void) | null
>(null);
type TextControl = HTMLInputElement | HTMLTextAreaElement;

/** 数字键眼下选的是哪一题（字段名）：只有它的选项标出数字。 */
const DigitFieldContext = createContext<string | null>(null);

/** 输入框旁的「插入密钥」；`inputId` 是那个输入框。 */
function InsertSecretButton({
	name,
	inputId,
	className,
}: {
	name: string;
	inputId: string;
	className?: string;
}): ReactNode {
	const { t } = useTranslation();
	const open = useContext(InsertSecretContext);
	if (!open) return null;
	return (
		<IconButton
			icon="key"
			box="sm"
			size={14}
			label={t("ui.insertSecret")}
			className={className}
			// 焦点留在输入框里，才知道光标在哪
			onMouseDown={(e) => e.preventDefault()}
			onClick={(e) => {
				e.stopPropagation();
				const input = document.getElementById(inputId);
				if (
					input instanceof HTMLInputElement ||
					input instanceof HTMLTextAreaElement
				)
					open(name, input, e.currentTarget);
			}}
		/>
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

function RichContent({ nodes }: { nodes: readonly RichNode[] }): ReactNode {
	return (
		<>
			{nodes.map((node, i) => {
				const key = `${node.kind}-${i}`;
				switch (node.kind) {
					case "text":
						return <Fragment key={key}>{node.text}</Fragment>;
					case "code":
						return (
							<code key={key} className="md-inline-code">
								{node.text}
							</code>
						);
					case "strong":
						return (
							<strong key={key} className="font-semibold text-fg">
								<RichContent nodes={node.children} />
							</strong>
						);
					case "em":
						return (
							<em key={key}>
								<RichContent nodes={node.children} />
							</em>
						);
					case "link":
						return (
							<a
								key={key}
								href={node.href}
								target="_blank"
								rel="noopener noreferrer"
								className="text-accent-ink underline decoration-accent/40 underline-offset-2 transition-colors duration-150 hover:decoration-accent"
							>
								<RichContent nodes={node.children} />
							</a>
						);
					case "br":
						return <br key={key} />;
					case "image":
						return (
							<span
								key={key}
								className="inline-flex items-center gap-1 rounded bg-inset px-1.5 py-0.5 text-muted text-xs"
							>
								<Icon name="image" size={12} />
								{node.alt || node.src}
							</span>
						);
					default:
						return null;
				}
			})}
		</>
	);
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
	useEffect(() => {
		if (hostRef.current) hostRef.current.innerHTML = markup;
	}, [markup]);
	return (
		<figure
			className="overflow-hidden rounded-lg border border-border/80 bg-inset/65 p-3"
			style={SVG_THEME_VARS}
		>
			<div
				ref={hostRef}
				role="img"
				aria-label={alt || undefined}
				className="flex max-h-72 items-center justify-center overflow-auto text-fg [&_svg]:block [&_svg]:h-auto [&_svg]:max-h-64 [&_svg]:max-w-full"
			/>
			{alt && (
				<figcaption className="mt-2 text-center text-faint text-xs">
					{alt}
				</figcaption>
			)}
		</figure>
	);
}

/** 渲染表单中的图片：支持外链、安全栅格 data URI、data SVG 与 orb 工作区本地图片；支持灯箱放大。 */
function AskFormImage({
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
	const cwd = useThread(threadId, (s) => s.thread?.cwd);
	const resolved = useMemo(() => resolveFormImageSource(src, cwd), [src, cwd]);
	const [blobUrl, setBlobUrl] = useState<string | null>(null);
	const [orbSvg, setOrbSvg] = useState<string | null>(null);
	const [loading, setLoading] = useState(resolved.kind === "orb");
	const [failed, setFailed] = useState(resolved.kind === "invalid");
	const [zoomOpen, setZoomOpen] = useState(false);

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

	if (loading) {
		return (
			<div className="flex h-28 items-center justify-center rounded-lg border border-border/80 bg-inset/65 text-faint text-xs">
				<Icon name="image" size={18} className="mr-2 opacity-60" />
				{alt || src}
			</div>
		);
	}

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
		<figure className="overflow-hidden rounded-lg border border-border/80 bg-inset/65 p-2">
			<button
				type="button"
				onClick={() => setZoomOpen(true)}
				title={t("ui.imageZoomHint")}
				className="group relative mx-auto flex max-w-full cursor-zoom-in items-center justify-center rounded-md focus-visible:outline-2 focus-visible:outline-[var(--ring)] focus-visible:outline-offset-2"
			>
				<img
					src={imgUrl}
					alt={alt}
					referrerPolicy={
						resolved.kind === "external" ? "no-referrer" : undefined
					}
					style={{ width, height }}
					onError={() => setFailed(true)}
					className="block max-h-60 max-w-full rounded-md object-contain"
				/>
				<span
					aria-hidden="true"
					className="pointer-events-none absolute right-1.5 bottom-1.5 inline-flex items-center gap-1 rounded-md bg-panel/90 px-1.5 py-0.5 text-2xs text-muted opacity-0 shadow-xs backdrop-blur-xs transition-opacity duration-150 group-hover:opacity-100"
				>
					<Icon name="zoomIn" size={11} />
				</span>
			</button>
			{alt && (
				<figcaption className="mt-1.5 text-center text-faint text-xs">
					{alt}
				</figcaption>
			)}
			{zoomOpen && (
				<ImageViewer
					src={imgUrl}
					alt={alt || src}
					caption={alt || undefined}
					referrerPolicy={
						resolved.kind === "external" ? "no-referrer" : undefined
					}
					onClose={() => setZoomOpen(false)}
				/>
			)}
		</figure>
	);
}

/** 元素所在的、现在合着的折叠块。 */
function closedFolds(el: Element): HTMLDetailsElement[] {
	const folds: HTMLDetailsElement[] = [];
	for (
		let d = el.closest("details");
		d;
		d = d.parentElement?.closest("details") ?? null
	)
		if (!d.open) folds.push(d);
	return folds;
}

/** 单选圆环 / 多选方框指示器（与工具流问卷视觉一致，命中强调色）。 */
function ChoiceIndicator({
	multi,
	checked,
}: {
	multi: boolean;
	checked: boolean;
}): ReactNode {
	return (
		<span
			aria-hidden="true"
			className={`mt-0.5 grid h-4 w-4 shrink-0 place-items-center border transition-colors duration-150 ${
				multi ? "rounded-[5px]" : "rounded-full"
			} ${
				checked
					? "border-accent bg-accent text-accent-fg"
					: "border-border-strong bg-panel group-hover:border-muted"
			}`}
		>
			{checked &&
				(multi ? (
					<Icon name="check" size={10} weight="bold" />
				) : (
					<span className="h-1.5 w-1.5 rounded-full bg-accent-fg" />
				))}
		</span>
	);
}

function FieldErrorLine({ error }: { error?: AskValidationError }): ReactNode {
	const { t } = useTranslation();
	if (!error) return null;
	return (
		<p role="alert" className="mt-1 flex items-center gap-1.5 text-err text-xs">
			<Icon name="alert" size={13} weight="fill" className="shrink-0" />
			<span>
				{error.params
					? t(`ui.validation.${error.key}`, error.params)
					: t(`ui.validation.${error.key}`)}
			</span>
		</p>
	);
}

function QuestionHeader({
	index,
	showIndex,
	label,
	required,
	multi,
	hint,
}: {
	index: number;
	showIndex: boolean;
	label: readonly RichNode[];
	required: boolean;
	multi?: boolean;
	hint?: string;
}): ReactNode {
	const { t } = useTranslation();
	if (label.length === 0 && !required && !multi && !hint) return null;
	return (
		<div className="mb-2 flex items-start gap-2">
			{showIndex && (
				<span className="mt-0.5 grid h-5 min-w-5 shrink-0 place-items-center rounded-md bg-inset px-1 font-medium font-mono text-2xs text-muted tabular-nums">
					{index}
				</span>
			)}
			<div className="min-w-0 flex-1 text-sm text-fg leading-snug">
				{label.length > 0 && (
					<span className="font-medium">
						<RichContent nodes={label} />
					</span>
				)}
				{required && (
					<span
						className="ml-1.5 inline-block text-err text-xs"
						title={t("ui.required")}
					>
						*
					</span>
				)}
				{multi && (
					<span className="ml-2 inline-block rounded bg-inset px-1.5 py-0.5 align-middle font-normal text-2xs text-faint">
						{t("ui.multiChoice")}
					</span>
				)}
				{hint && (
					<span className="ml-2 font-mono text-2xs text-faint">{hint}</span>
				)}
			</div>
		</div>
	);
}

function ChoiceFieldView({
	field,
	index,
	showIndex,
	sectionTitleUsed,
	value,
	error,
	onChange,
}: {
	field: AskChoiceField;
	index: number;
	showIndex: boolean;
	sectionTitleUsed: boolean;
	value: AskFieldValue;
	error?: AskValidationError;
	onChange: (next: AskFieldValue) => void;
}): ReactNode {
	const { t } = useTranslation();
	const digits = useContext(DigitFieldContext) === field.name;
	const groupId = useId();
	const otherInputRef = useRef<HTMLInputElement>(null);
	const otherId = useId();

	// `<select>` 单选：使用项目统一的 Select 控件；分组（optgroup）展平，组名作选项的 hint
	if (field.select && !field.multi) {
		const current = value.selected[0] ?? "";
		return (
			<div data-field-name={field.name} className="flex flex-col">
				{!sectionTitleUsed && (
					<QuestionHeader
						index={index}
						showIndex={showIndex}
						label={field.label}
						required={field.required}
					/>
				)}
				<Select
					id={groupId}
					value={current}
					placeholder={t("ui.selectPlaceholder")}
					aria-invalid={!!error}
					className={
						error ? "w-full rounded-[11px] ring-1 ring-err" : undefined
					}
					onChange={(v) => onChange({ ...value, selected: v ? [v] : [] })}
					options={field.options.map((opt) => ({
						value: opt.value,
						label: opt.plainLabel,
						hint: opt.group,
						disabled: opt.disabled,
					}))}
				/>
				<FieldErrorLine error={error} />
			</div>
		);
	}

	const otherChecked = field.multi
		? value.text.trim() !== ""
		: value.otherActive === true;

	return (
		<fieldset
			data-field-name={field.name}
			// 用键盘换到这一题时焦点落在这里，数字键随即可用
			tabIndex={-1}
			aria-invalid={error ? true : undefined}
			className="m-0 flex flex-col border-0 p-0 outline-none"
		>
			{!sectionTitleUsed && field.label.length > 0 && (
				<legend className="w-full p-0">
					<QuestionHeader
						index={index}
						showIndex={showIndex}
						label={field.label}
						required={field.required}
						multi={field.multi && !field.standalone}
					/>
				</legend>
			)}
			<div className="flex flex-col gap-1.5">
				{field.options.map((opt, i) => {
					const checked =
						!(!field.multi && value.otherActive) &&
						value.selected.includes(opt.value);
					const hasFormatting = opt.label.some((n) => n.kind !== "text");
					const split = hasFormatting ? null : splitOptionLabel(opt.plainLabel);
					return (
						<label
							key={opt.value}
							className={`group relative flex cursor-pointer items-start gap-2.5 rounded-lg border px-3 py-2 text-left transition-[background-color,border-color,box-shadow] duration-150 focus-within:ring-2 focus-within:ring-accent/25 ${
								opt.disabled ? "cursor-not-allowed opacity-50" : ""
							} ${
								checked
									? "border-accent bg-accent-soft/80 shadow-[inset_0_0_0_1px_color-mix(in_oklab,var(--brand)_20%,transparent)]"
									: error
										? "border-err/40 bg-panel/75 hover:border-err/70 hover:bg-hover/65"
										: "border-border/90 bg-panel/75 hover:border-border-strong hover:bg-hover/65"
							}`}
						>
							<input
								type={field.multi ? "checkbox" : "radio"}
								name={field.name}
								value={opt.value}
								checked={checked}
								disabled={opt.disabled}
								onChange={() => onChange(toggleValue(field, value, opt.value))}
								className="sr-only"
							/>
							<ChoiceIndicator multi={field.multi} checked={checked} />
							<span className="min-w-0 flex-1">
								<span className="flex flex-wrap items-baseline gap-x-2 gap-y-0.5">
									<span
										className={`text-sm leading-snug ${checked ? "font-medium text-fg" : "text-fg"}`}
									>
										{split ? split.title : <RichContent nodes={opt.label} />}
									</span>
									{opt.checked && !field.standalone && (
										<span className="rounded bg-accent-soft px-1.5 py-0.5 font-medium text-2xs text-accent-ink">
											{t("ui.recommended")}
										</span>
									)}
								</span>
								{split?.description && (
									<span className="mt-0.5 block text-muted text-xs leading-relaxed">
										{split.description}
									</span>
								)}
							</span>
							{digits && i < 9 && !opt.disabled && (
								<span
									aria-hidden
									data-ask-digit={i + 1}
									className="shrink-0 pointer-coarse:hidden"
								>
									<Kbd>{i + 1}</Kbd>
								</span>
							)}
						</label>
					);
				})}
				{field.other && (
					// biome-ignore lint/a11y/useKeyWithClickEvents: 内部包含真实 input 与单选/复选语义，点击整行聚焦输入框
					// biome-ignore lint/a11y/noStaticElementInteractions: 同上
					<div
						onClick={() => {
							if (!field.multi && !value.otherActive) {
								onChange({ ...value, otherActive: true });
							}
							otherInputRef.current?.focus();
						}}
						className={`group flex cursor-text items-center gap-2.5 rounded-lg border px-3 py-2 transition-[background-color,border-color,box-shadow] duration-150 focus-within:ring-2 focus-within:ring-accent/25 ${
							otherChecked
								? "border-accent bg-accent-soft/80 shadow-[inset_0_0_0_1px_color-mix(in_oklab,var(--brand)_20%,transparent)]"
								: "border-border/80 border-dashed bg-panel/55 hover:border-border-strong hover:bg-hover/55"
						}`}
					>
						<ChoiceIndicator multi={field.multi} checked={otherChecked} />
						<input
							ref={otherInputRef}
							id={otherId}
							type="text"
							aria-label={`${richNodesToPlainText(field.label) || field.name} - ${t("ui.otherAnswer")}`}
							placeholder={t("ui.otherAnswer")}
							value={value.text}
							onFocus={() => {
								if (!field.multi && !value.otherActive) {
									onChange({ ...value, otherActive: true });
								}
							}}
							onChange={(e) => {
								const nextText = e.target.value;
								onChange({
									...value,
									text: nextText,
									otherActive: !field.multi
										? nextText !== "" || value.otherActive
										: undefined,
								});
							}}
							className="min-w-0 flex-1 bg-transparent text-sm/normal text-fg outline-none placeholder:text-faint"
						/>
						{value.text && (
							<button
								type="button"
								aria-label={t("common.clear")}
								onClick={(e) => {
									e.stopPropagation();
									onChange({
										...value,
										text: "",
										otherActive: false,
									});
								}}
								className="inline-flex h-5 w-5 shrink-0 items-center justify-center rounded text-faint hover:bg-hover hover:text-fg"
							>
								<Icon name="close" size={11} />
							</button>
						)}
						<InsertSecretButton
							name={field.name}
							inputId={otherId}
							className="-my-1 -mr-1.5 shrink-0"
						/>
					</div>
				)}
			</div>
			<FieldErrorLine error={error} />
		</fieldset>
	);
}

function TextFieldView({
	field,
	index,
	showIndex,
	sectionTitleUsed,
	value,
	error,
	onChange,
}: {
	field: AskTextField;
	index: number;
	showIndex: boolean;
	sectionTitleUsed: boolean;
	value: AskFieldValue;
	error?: AskValidationError;
	onChange: (next: AskFieldValue) => void;
}): ReactNode {
	const inputId = useId();
	const canInsert =
		useContext(InsertSecretContext) !== null &&
		(field.multiline || ["", "text", "password"].includes(field.type));
	const rangeHint =
		field.type === "number" &&
		(field.min !== undefined || field.max !== undefined)
			? field.min !== undefined && field.max !== undefined
				? `${field.min}..${field.max}`
				: field.min !== undefined
					? `≥ ${field.min}`
					: `≤ ${field.max}`
			: undefined;

	return (
		<div data-field-name={field.name} className="flex flex-col">
			{!sectionTitleUsed && (
				<label htmlFor={inputId} className="block">
					<QuestionHeader
						index={index}
						showIndex={showIndex}
						label={field.label}
						required={field.required}
						hint={rangeHint}
					/>
				</label>
			)}
			<div className="relative">
				{field.multiline ? (
					<TextArea
						id={inputId}
						name={field.name}
						mono={false}
						rows={field.rows}
						value={value.text}
						placeholder={field.placeholder}
						minLength={field.minLength}
						maxLength={field.maxLength}
						aria-invalid={error ? true : undefined}
						className={`rounded-lg bg-panel/80 px-3 py-2 text-sm leading-relaxed ${canInsert ? "pr-10" : ""} ${error ? "border-err!" : ""}`}
						onChange={(e) => onChange({ ...value, text: e.target.value })}
					/>
				) : (
					<TextInput
						id={inputId}
						name={field.name}
						// 密码框里插入的是引用，不是密码：照常显示，看得出填了哪个
						type={isSecretRef(value.text) ? "text" : field.type || "text"}
						value={value.text}
						placeholder={field.placeholder}
						min={field.min}
						max={field.max}
						step={field.step}
						minLength={field.minLength}
						maxLength={field.maxLength}
						pattern={field.pattern}
						aria-invalid={error ? true : undefined}
						className={`rounded-lg bg-panel/80 px-3 py-2 text-sm/normal ${canInsert ? "pr-10" : ""} ${field.type === "number" ? "tabular-nums" : ""} ${error ? "border-err!" : ""}`}
						onChange={(e) => onChange({ ...value, text: e.target.value })}
					/>
				)}
				{canInsert && (
					<InsertSecretButton
						name={field.name}
						inputId={inputId}
						className={`absolute right-1 ${field.multiline ? "top-1" : "top-1/2 -translate-y-1/2"}`}
					/>
				)}
			</div>
			<FieldErrorLine error={error} />
		</div>
	);
}

function FormBlockView({
	threadId,
	block,
	fieldIndexMap,
	showIndex,
	sectionTitleFieldName,
	values,
	errors,
	onFieldChange,
}: {
	threadId: string;
	block: AskFormBlock;
	fieldIndexMap: Map<string, number>;
	showIndex: boolean;
	sectionTitleFieldName: string | null;
	values: AskFormValues;
	errors: Record<string, AskValidationError>;
	onFieldChange: (name: string, next: AskFieldValue) => void;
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
				<p className="text-[13px] text-muted leading-relaxed">
					<RichContent nodes={block.nodes} />
				</p>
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
							<RichContent nodes={item} />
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
				<AskFormImage
					threadId={threadId}
					src={block.src}
					alt={block.alt}
					width={block.width}
					height={block.height}
				/>
			);
		case "svg":
			return <AskFormSvg markup={block.markup} alt={block.alt} />;
		case "details":
			return (
				<details
					open={block.open}
					className="rounded-lg border border-border/80 bg-inset/50 px-3 py-2 text-[13px]"
				>
					<summary className="cursor-pointer select-none font-medium text-fg">
						<RichContent nodes={block.summary} />
					</summary>
					<div className="mt-2 flex flex-col gap-2">
						{block.blocks.map((inner, idx) => (
							<FormBlockView
								// biome-ignore lint/suspicious/noArrayIndexKey: 块无 id
								key={idx}
								threadId={threadId}
								block={inner}
								fieldIndexMap={fieldIndexMap}
								showIndex={showIndex}
								sectionTitleFieldName={null}
								values={values}
								errors={errors}
								onFieldChange={onFieldChange}
							/>
						))}
					</div>
				</details>
			);
		case "field": {
			const f = block.field;
			const val = values[f.name] ?? { text: "", selected: [] };
			const idx = fieldIndexMap.get(f.name) ?? 1;
			const sectionTitleUsed = sectionTitleFieldName === f.name;
			if (f.kind === "text") {
				return (
					<TextFieldView
						field={f}
						index={idx}
						showIndex={showIndex}
						sectionTitleUsed={sectionTitleUsed}
						value={val}
						error={errors[f.name]}
						onChange={(next) => onFieldChange(f.name, next)}
					/>
				);
			}
			return (
				<ChoiceFieldView
					field={f}
					index={idx}
					showIndex={showIndex}
					sectionTitleUsed={sectionTitleUsed}
					value={val}
					error={errors[f.name]}
					onChange={(next) => onFieldChange(f.name, next)}
				/>
			);
		}
	}
}

/** 点（或用数字键选）一个选项之后的值。 */
function toggleValue(
	field: AskChoiceField,
	value: AskFieldValue,
	option: string,
): AskFieldValue {
	if (!field.multi) return { ...value, selected: [option], otherActive: false };
	return {
		...value,
		selected: value.selected.includes(option)
			? value.selected.filter((v) => v !== option)
			: [...value.selected, option],
	};
}

/** 一个表单字段在草稿里的样子。 */
function draftFieldOf(
	doc: AskFormDoc,
	field: AskFormField,
	index: number,
): AskField {
	return {
		id: field.name,
		index,
		label: fieldPrompts(doc, field)[0] ?? field.name,
		from: field.kind === "text" ? field.value : "",
		secret: field.kind === "text" && field.type === "password",
	};
}

/** 交互式 `ask` / `form` 主体：独立滚动正文 + 固定底栏。 */
export function AskFormBody({
	threadId,
	req,
	answer,
}: {
	threadId: string;
	req: ExtensionUiRequestOf<"form">;
	answer: Answer;
}): ReactNode {
	const { t } = useTranslation();
	const liveTools = useThread(threadId, (s) => s.liveTools);
	const liveToolOrder = useThread(threadId, (s) => s.liveToolOrder);
	const entries = useThread(threadId, (s) => s.entries);

	const doc: AskFormDoc = useMemo(() => {
		if ("html" in req) {
			return (
				parseAskHtml(req.html) ?? {
					source: "html",
					sections: [],
					fields: [],
					hidden: [],
				}
			);
		}
		return resolveAskFormDoc(req.sections, liveTools, liveToolOrder, entries);
	}, [req, liveTools, liveToolOrder, entries]);

	const { answers, write, pick } = useAskDraft(threadId, {
		reqId: req.id,
		title: askFormTitle(doc) || t("ui.formTitle"),
	});
	const formRef = useRef<HTMLFormElement>(null);

	// 填过的字段用草稿，其余用表单自带的初始值；底层解析从 RPC 升级为匹配到的 HTML、字段集变化时也一样
	const values = useMemo<AskFormValues>(() => {
		const merged = createInitialFormValues(doc);
		for (const { id, text, selected, otherActive, secrets } of answers)
			if (Object.hasOwn(merged, id))
				merged[id] = { text, selected, otherActive, secrets };
		return merged;
	}, [doc, answers]);

	const fieldIndexMap = useMemo(() => {
		const map = new Map<string, number>();
		for (let i = 0; i < doc.fields.length; i++) {
			const f = doc.fields[i];
			if (f) map.set(f.name, i + 1);
		}
		return map;
	}, [doc.fields]);
	const totalFields = doc.fields.length;
	const answeredCount = doc.fields.filter((f) =>
		isFieldAnswered(f, values[f.name]),
	).length;
	const showIndex = totalFields > 1;
	const isMac =
		typeof navigator !== "undefined" &&
		/mac|iphone|ipad/i.test(navigator.platform || navigator.userAgent);
	const shortcutKey = isMac ? "⌘↵" : "Ctrl↵";

	// 对齐 omp 19.2.0：输入时即时标红提示校验问题，但不再阻断提交（允许直接回复问题而不被约束死锁）。
	const errors = useMemo<Record<string, AskValidationError>>(() => {
		const all = validateAskForm(doc, values);
		const shown: Record<string, AskValidationError> = {};
		for (const { id } of answers) if (all[id]) shown[id] = all[id];
		return shown;
	}, [doc, values, answers]);

	const handleFieldChange = (name: string, next: AskFieldValue) => {
		const index = doc.fields.findIndex((f) => f.name === name);
		const field = doc.fields[index];
		if (field) write(draftFieldOf(doc, field, index), next);
	};

	// 正在跑的回合里 agent 的提问（`ask`）才会被主人的消息结束；扩展自己的表单（`declinable`）、回退后重答旧提问
	// （没有回合在跑，消息要排到重答之后）都不行
	const running = useThread(threadId, (s) => s.running);
	const secretsAllowed = running && !req.declinable;
	const message = secretsAllowed ? askFormMessage(doc, values, t) : undefined;
	const exposed = message !== undefined && hasPlainPassword(doc, values);
	const submitForm = () => {
		if (exposed) return;
		const formData = buildAskFormData(doc, values);
		answer(
			"html" in req
				? { type: "extension_ui_response", id: req.id, data: formData }
				: { type: "extension_ui_response", id: req.id, formData },
			message,
		);
	};

	// 键盘作答（`state/ask-keys.ts`）：一次管一题。焦点进到哪一题就是哪一题，回车换到下一题；都过了一遍之后停在
	// 再按一次回车才提交。只有一题时回车直接提交
	const [at, setAt] = useState(0);
	const current = doc.fields[at];
	/** 都答过一遍了：再按一次回车就提交 */
	const reviewing = at > 0 && !current;
	const digitField =
		current?.kind === "choice" && !current.select ? current : undefined;
	/** 换题后要把焦点带过去：文字题与下拉框总是要，选项题只在焦点本来就在卡里时要（留在输入框里照样能按数字） */
	const moved = useRef(false);
	// 第一题收在折叠块里：展开，按数字之前先看得见选项
	useLayoutEffect(() => {
		const box = formRef.current?.querySelector("[data-field-name]");
		for (const fold of box ? closedFolds(box) : []) fold.open = true;
	}, []);
	const next = () => {
		if (
			current?.kind === "choice" &&
			!isFieldAnswered(current, values[current.name])
		)
			return;
		if (!current || totalFields === 1) {
			submitForm();
			return;
		}
		moved.current = true;
		setAt(at + 1);
	};
	useLayoutEffect(() => {
		const form = formRef.current;
		if (!moved.current || !form) return;
		moved.current = false;
		const inside = form.contains(document.activeElement);
		if (!current) {
			if (inside)
				form.querySelector<HTMLElement>("button[type=submit]")?.focus();
			return;
		}
		const box = form.querySelector<HTMLElement>(
			`[data-field-name="${CSS.escape(current.name)}"]`,
		);
		for (const fold of box ? closedFolds(box) : []) fold.open = true;
		box?.scrollIntoView?.({ block: "nearest" });
		const target = digitField
			? inside
				? box
				: null
			: box?.querySelector<HTMLElement>("input, textarea, button");
		target?.focus({ preventScroll: true });
	}, [current, digitField]);
	const projectId = useThread(threadId, (s) => s.thread?.projectId);
	const [inserting, setInserting] = useState<{
		name: string;
		input: TextControl;
		opener: HTMLElement;
		start: number;
		end: number;
	} | null>(null);
	/** 面板关掉、表单重新显示后把焦点放回去 */
	const refocus = useRef<(() => void) | null>(null);
	const openInsert = useCallback(
		(name: string, input: TextControl, opener: HTMLElement) => {
			const all = input.value.length;
			// 密码框里不能混着明文，整段换掉；没点进过的输入框选区在开头，插在末尾
			const [start, end] =
				input.type === "password"
					? [0, all]
					: document.activeElement === input || input.selectionEnd
						? [input.selectionStart ?? all, input.selectionEnd ?? all]
						: [all, all];
			setInserting({ name, input, opener, start, end });
		},
		[],
	);
	/** 把引用写进这一题：`text` 是写好的整段 */
	const putRefs = (name: string, text: string, ids: readonly string[]) => {
		const value = values[name] ?? { text: "", selected: [] };
		const field = doc.fields.find((f) => f.name === name);
		handleFieldChange(name, {
			...value,
			text,
			secrets: [...(value.secrets ?? []), ...ids],
			...(field?.kind === "choice" && !field.multi
				? { otherActive: true }
				: {}),
		});
	};
	// 直接粘贴密钥：同主输入框一样先问要不要保护
	const secretPrompt = useSecretPrompt({
		threadId,
		projectId: projectId ?? undefined,
	});
	const mounted = useMounted();
	const protectPaste = async (
		name: string,
		input: TextControl,
		pasted: string,
		spans: readonly DetectedSecretSpan[],
	) => {
		const text = input.value;
		const start = input.selectionStart ?? text.length;
		const end = input.selectionEnd ?? text.length;
		const saved = await secretPrompt.askPasted(spans);
		if (!mounted.current) return;
		let caret = end;
		if (saved) {
			const field = doc.fields.find((f) => f.name === name);
			const ids = [...saved.values()].map((s) => s.secret.id);
			// 密码框里整段是一个引用才不算明文
			const whole =
				field?.kind === "text" && field.type === "password" && ids.length === 1;
			const head = whole
				? `@s:${ids[0]}`
				: withSecretRefs(text.slice(0, start), pasted, saved, t);
			// 单行框会去掉换行，两个引用就粘在一起了
			const line =
				input instanceof HTMLInputElement ? head.replace(/\n+/g, " ") : head;
			caret = line.length;
			flushSync(() =>
				putRefs(name, whole ? line : line + text.slice(end), ids),
			);
		}
		input.focus({ preventScroll: true });
		input.setSelectionRange(caret, caret);
	};
	/** 提问被密钥面板盖住：表单还挂着，只是不显示 */
	const covered = inserting !== null || secretPrompt.pending;
	const pickOption = (n: number) => {
		const option = digitField?.options[n - 1];
		if (!digitField || !option || option.disabled) return null;
		const value = values[digitField.name];
		const box = formRef.current?.querySelector(
			`[data-field-name="${CSS.escape(digitField.name)}"]`,
		);
		// 主人又把这一题折起来了：看不见的选项不能选
		if (!value || !box || closedFolds(box).length > 0) return null;
		return pick(
			draftFieldOf(doc, digitField, at),
			toggleValue(digitField, value, option.value),
		);
	};
	const typed = useAskKeyCard(
		threadId,
		req.id,
		formRef,
		{
			question: current?.name ?? null,
			digits: digitField !== undefined,
			pick: pickOption,
			confirm: next,
		},
		// 扩展自己的表单打字答不了，也就不从输入框里接数字；被密钥面板盖住时看不见选项
		!req.declinable && !covered,
	);
	const coarse = useCoarsePointer();
	useLayoutEffect(() => {
		if (inserting) return;
		refocus.current?.();
		refocus.current = null;
	}, [inserting]);
	const finishInsert = (id: string | null) => {
		if (!inserting) return;
		const { name, input, opener, start, end } = inserting;
		if (id === null) {
			// 不回到输入框：「其他回答…」一聚焦就会被选上
			refocus.current = () => opener.focus({ preventScroll: true });
		} else {
			const value = values[name] ?? { text: "", selected: [] };
			const next = insertSecretRef(value.text, start, end, id);
			putRefs(name, next.text, [id]);
			refocus.current = () => {
				input.focus({ preventScroll: true });
				input.setSelectionRange(next.caret, next.caret);
			};
		}
		setInserting(null);
	};

	return (
		<DigitFieldContext value={digitField?.name ?? null}>
			<InsertSecretContext value={secretsAllowed ? openInsert : null}>
				{inserting && (
					<AskSecretPanel
						threadId={threadId}
						projectId={projectId ?? undefined}
						prefill={
							inserting.input.type === "password"
								? inserting.input.value
								: undefined
						}
						onDone={finishInsert}
					/>
				)}
				{secretPrompt.dialog}
				<form
					ref={formRef}
					noValidate
					data-testid="ask-form"
					data-ask-source={doc.source}
					data-draft-kept=""
					hidden={covered}
					className={covered ? undefined : "flex min-h-0 flex-1 flex-col"}
					onPaste={(e) => {
						const input = e.target;
						if (
							!secretsAllowed ||
							!(
								input instanceof HTMLTextAreaElement ||
								(input instanceof HTMLInputElement &&
									["text", "password"].includes(input.type))
							)
						)
							return;
						const name =
							input.closest<HTMLElement>("[data-field-name]")?.dataset
								.fieldName;
						const text = normalizePaste(e.clipboardData.getData("text/plain"));
						const spans = detectPastedSecrets(text);
						if (!name || spans.length === 0) return;
						e.preventDefault();
						void protectPaste(name, input, text, spans);
					}}
					onKeyDown={(e) => {
						if (isImeKeyEvent(e.nativeEvent)) return;
						if ((e.metaKey || e.ctrlKey) && e.key === "Enter") {
							e.preventDefault();
							submitForm();
							return;
						}
						if (e.ctrlKey || e.metaKey || e.altKey || e.shiftKey) return;
						const input =
							e.target instanceof HTMLInputElement ? e.target : null;
						if (e.key === "Enter") {
							// 单行输入框与选项上的回车，浏览器默认会直接提交整张表单：还有别的题时先换到下一题
							const box = e.target instanceof HTMLFieldSetElement;
							// 换题后焦点落在整题上：推荐项虽然勾着，主人还没选过就不算答了
							const chosen = answers.some((a) => a.id === current?.name);
							if (totalFields === 1 || e.target instanceof HTMLTextAreaElement)
								return;
							// 按住不放：换题后焦点可能已经在提交按钮上，不能接着把它按下去
							if (e.repeat) e.preventDefault();
							else if (input) {
								e.preventDefault();
								next();
							} else if (box) {
								e.preventDefault();
								if (chosen) next();
							}
							return;
						}
						// 焦点在按钮上时回车是按下那个按钮（如「不回答」），不在这里选
						const typing =
							coarse ||
							e.target instanceof HTMLButtonElement ||
							e.target instanceof HTMLTextAreaElement ||
							(input !== null && !["radio", "checkbox"].includes(input.type));
						if (typing || e.repeat || !/^[1-9]$/.test(e.key)) return;
						if (pickOption(Number(e.key))) e.preventDefault();
					}}
					onFocus={(e) => {
						const name =
							e.target.closest<HTMLElement>("[data-field-name]")?.dataset
								.fieldName;
						const index = doc.fields.findIndex((f) => f.name === name);
						if (index >= 0) setAt(index);
					}}
					onSubmit={(e) => {
						e.preventDefault();
						submitForm();
					}}
				>
					<CardScroll>
						<div className="flex flex-col gap-4">
							{doc.sections.map((sec, si) => {
								// 若分节有标题且恰好包裹一个无自有标签的字段，把分节标题直接作为该题题干并配编号，避免双标题
								const fieldBlocks = sec.blocks.filter(
									(b): b is Extract<AskFormBlock, { kind: "field" }> =>
										b.kind === "field",
								);
								const firstField = fieldBlocks[0]?.field ?? null;
								const singleField =
									sec.title.length > 0 &&
									fieldBlocks.length === 1 &&
									firstField &&
									firstField.label.length === 0
										? firstField
										: null;
								const singleIndex = singleField
									? (fieldIndexMap.get(singleField.name) ?? 1)
									: 0;
								const multiChoice =
									singleField?.kind === "choice" &&
									singleField.multi &&
									!singleField.standalone;

								return (
									<section
										// biome-ignore lint/suspicious/noArrayIndexKey: 表单分节无 id
										key={si}
										className={
											si > 0 && sec.title.length > 0
												? "flex flex-col gap-2.5 border-border/60 border-t pt-3.5"
												: "flex flex-col gap-2.5"
										}
									>
										{sec.title.length > 0 &&
											(singleField ? (
												<QuestionHeader
													index={singleIndex}
													showIndex={showIndex}
													label={sec.title}
													required={singleField.required}
													multi={multiChoice}
												/>
											) : (
												<h4 className="font-semibold text-sm text-fg leading-snug">
													<RichContent nodes={sec.title} />
												</h4>
											))}
										{sec.blocks.map((block, bi) => (
											<FormBlockView
												// biome-ignore lint/suspicious/noArrayIndexKey: 块无稳定 id
												key={`${si}-${bi}`}
												threadId={threadId}
												block={block}
												fieldIndexMap={fieldIndexMap}
												showIndex={showIndex}
												sectionTitleFieldName={singleField?.name ?? null}
												values={values}
												errors={errors}
												onFieldChange={handleFieldChange}
											/>
										))}
									</section>
								);
							})}
						</div>
						{message !== undefined && (
							<p
								role={exposed ? "alert" : undefined}
								className={`mt-3 text-xs ${exposed ? "text-err" : "text-muted"}`}
							>
								{t(exposed ? "ui.secretPlainPassword" : "ui.secretAnswerNote")}
							</p>
						)}
					</CardScroll>
					<div className="flex shrink-0 items-center gap-2 border-[var(--glass-line)] border-t px-4 py-2.5">
						<div className="flex min-w-0 flex-1 items-center gap-2.5 text-faint text-xs">
							{totalFields > 1 && (
								<span className="tabular-nums">
									{t("ui.formProgress", {
										answered: answeredCount,
										total: totalFields,
									})}
								</span>
							)}
							<AskTypedNote typed={typed} review={reviewing} />
						</div>
						{req.declinable ? (
							<Button
								size="sm"
								variant="ghost"
								onClick={() =>
									answer({
										type: "extension_ui_response",
										id: req.id,
										cancelled: true,
									})
								}
							>
								{t("common.cancel")}
							</Button>
						) : (
							<Button
								size="sm"
								variant="ghost"
								title={t("ui.declineAskHint")}
								onClick={() => void declineAsk(threadId, req.id)}
							>
								{t("ui.declineAsk")}
							</Button>
						)}
						<Button
							type="submit"
							size="sm"
							variant="accent"
							icon="check"
							disabled={exposed}
						>
							{t("common.submit")}
							{/* 还要接着答下一题时，回车和组合键都不提交 */}
							{(reviewing || !digitField || totalFields === 1) && (
								<ButtonKey>
									{reviewing || digitField ? "↵" : shortcutKey}
								</ButtonKey>
							)}
						</Button>
					</div>
				</form>
			</InsertSecretContext>
		</DigitFieldContext>
	);
}
