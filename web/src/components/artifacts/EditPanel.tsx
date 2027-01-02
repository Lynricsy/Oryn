/**
 * 元素直接编辑（计划 M14 3.6）：选择模式下选中页面元素时显示在查看器侧栏。字段：文字（仅内容全是文字的元素）、颜色、
 * 背景、字号、字重（100–900 九档）、对齐（左 / 中 / 右）、内边距、圆角；颜色框接受 3 位简写并展开成 6 位。
 *
 * - 字段一变就经帧通道发 `preview-style` / `preview-text`，页面立即显示；停手 800 ms 后保存
 *   （`POST …/element`，落成一个作者为「你」的版本），输入法组字期间不保存。换元素或面板关掉时把还没保存的改动立即保存。
 * - 正在写的内容与保存队列在 `element-edits.ts`，按元素存放：表单每次输入都立即写过去，新建的表单从那里接着显示。
 *   每次保存绑定发起时的元素，返回后不动当前的选中、焦点与输入。
 * - 表单跟着元素走：页面重载后同一个元素带着新偏移回来时表单不重建，正在输入的字还在。选中时还认不出它是不是正在
 *   保存的那个，就等应答到了再显示表单，接着最后写的内容改。
 * - 没存上的改动（请求失败，或 409：文件在别处改过）列在面板里，可以重试、填到当前选中的元素、复制或放弃。
 *   当前元素选中于旧版本、或它自己还有没落成版本的改动时不能填，两份都留着：填进去会盖掉当前元素的那一份。
 *
 * 只有跟随最新版本、不在回收站、且元素带本次响应源码标记（`src` 非空）时可编辑，否则显示原因。
 */

import {
	type ReactNode,
	useEffect,
	useLayoutEffect,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import {
	type PageSelection,
	type ParentMessageBody,
	SELECTION_TEXT_CHARS,
} from "../../../sandbox/runtime/messages";
import {
	EDITABLE_PROPS,
	type EditableProp,
	type EditableStyle,
	expandHex,
	MAX_EDIT_TEXT_RUNES,
	panelStyle,
	validEditText,
	validStyleValue,
} from "../../lib/artifacts/editable";
import { copyWithToast } from "../../lib/context-menu/selection-groups";
import {
	Button,
	describeError,
	Field,
	IconButton,
	Select,
	Spinner,
	TextArea,
	TextInput,
	tabClass,
} from "../ui/primitives";
import { mergeTyped } from "./edit-landed";
import {
	awaitsReply,
	contentOf,
	discardEdit,
	type ElementChange,
	type ElementEdit,
	type ElementRef,
	earlyText,
	failureOf,
	fetchSource,
	isEditing,
	landEarly,
	leaveElement,
	moveEdit,
	openEarly,
	rebase,
	recheckLost,
	refOf,
	retryEdit,
	sameElement,
	unsavedChange,
	useElementEdits,
	watchElementEdits,
	writeEarly,
	writeElement,
} from "./element-edits";

/** 隔多久再查一次没有应答的保存写进去没有（有表单等着时）。 */
const RECHECK_MS = 3000;

/** 不能编辑的原因（由查看器给出）：看的是旧版本、artifact 在回收站里，或是设计画布的源码帧。 */
export type EditBlock = "old-version" | "deleted" | "design-source";

export interface EditPanelProps {
	artifactId: string;
	/** 选中的元素；`null` 时只列出没存上的改动。 */
	selection: PageSelection | null;
	/** 帧当前显示的版本（跟随最新时 = 最新版本）；选中的元素没带版本时用它。 */
	version: number;
	block: EditBlock | null;
	/** 发给帧里的页面；帧重建期间为 `null`。 */
	post: ((body: ParentMessageBody) => void) | null;
	onClose(): void;
}

const WEIGHTS = ["100", "200", "300", "400", "500", "600", "700", "800", "900"];
const ALIGNS = ["left", "center", "right"] as const;
const PX_PROPS: readonly EditableProp[] = ["font-size", "border-radius"];

/** 输入框里的原文换成要写回的值；不合规（含空）回 `null`。字号与圆角的输入框不带单位。 */
export function fieldValue(prop: EditableProp, raw: string): string | null {
	const s = raw.trim();
	if (s === "") return null;
	let v = s;
	if (prop === "color" || prop === "background-color") v = expandHex(s) ?? "";
	else if (PX_PROPS.includes(prop)) v = `${s}px`;
	return validStyleValue(prop, v) ? v : null;
}

/** 面板初始值（页面回报的计算值规整后，再盖上还没保存的改动）换成输入框的原文。 */
function initialRaw(
	style: EditableStyle,
	unsaved: Partial<EditableStyle> | undefined,
): EditableStyle {
	const out = { ...panelStyle(style), ...unsaved };
	for (const prop of PX_PROPS) out[prop] = out[prop].replace(/px$/, "");
	return out;
}

/** 把改动发给页面预览。 */
function preview(
	post: EditPanelProps["post"],
	{ style, text }: ElementChange,
): void {
	if (style) post?.({ kind: "preview-style", style });
	if (text !== undefined) post?.({ kind: "preview-text", text });
}

export function EditPanel({
	artifactId,
	selection,
	version,
	block,
	post,
	onClose,
}: EditPanelProps): ReactNode {
	const { t } = useTranslation();
	const { edits, saved } = useElementEdits(artifactId);
	const unsaved = edits.filter((e) => failureOf(e));
	const saving = edits.some((e) => e.queued || e.sending);
	useEffect(() => watchElementEdits(artifactId), [artifactId]);
	// 上次打开面板时留下的「已保存」不再显示
	const [savedBefore] = useState(saved);
	// 当前表单对应的元素：`el` 在选中那一刻定下；同一个元素（页面重载后偏移变了也算）沿用 `id`，表单不重建
	const [form, setForm] = useState(() => ({
		selection,
		el: selection && refOf(selection, version),
		id: 0,
	}));
	if (form.selection !== selection) {
		const el = selection && refOf(selection, version);
		const same = form.el && el && sameElement(artifactId, form.el, el);
		setForm({ selection, el, id: same ? form.id : form.id + 1 });
	}
	const rebuildForm = () => setForm((f) => ({ ...f, id: f.id + 1 }));

	let body: ReactNode;
	if (block === "old-version") body = t("artifacts.edit.oldVersion");
	else if (block === "deleted") body = t("artifacts.edit.deleted");
	else if (block === "design-source" || selection?.loc)
		body = t("artifacts.edit.designSource");
	else if (!selection) body = t("artifacts.edit.pick");
	else if (selection.src === null) body = t("artifacts.edit.scripted");
	const editable = body === undefined && selection && form.el;

	/** 当前元素现在为什么不能填；`null` = 能填。点按时重新算，不用渲染时的结果。 */
	const fillBlock = (el: ElementRef): "stale" | "unsaved" | null =>
		// 刚冲突过的元素也是旧版本的：`version` 可能还没更新到
		rebase(artifactId, el).version < version ||
		unsaved.some(
			(x) => x.failed?.error === null && sameElement(artifactId, x.el, el),
		)
			? "stale"
			: isEditing(artifactId, el) || awaitsReply(artifactId, el)
				? "unsaved"
				: null;
	const blocked = editable && form.el ? fillBlock(form.el) : null;

	const fill = (x: ElementEdit) => {
		if (!editable || !form.el || fillBlock(form.el)) return;
		moveEdit(artifactId, x.id, form.el);
		rebuildForm();
	};
	const discard = (x: ElementEdit) => {
		discardEdit(artifactId, x.id);
		if (!form.el || !sameElement(artifactId, x.el, form.el)) return;
		post?.({ kind: "preview-reset" });
		rebuildForm();
	};

	return (
		<div
			data-testid="edit-panel"
			data-unsaved={unsaved.length > 0 ? "" : undefined}
			className="flex min-h-0 flex-1 flex-col"
		>
			<div className="flex h-10 shrink-0 items-center gap-2 border-border border-b pr-1.5 pl-3">
				<h2 className="min-w-0 flex-1 truncate font-semibold text-sm">
					{t("artifacts.edit.title")}
				</h2>
				{selection && (
					<code className="shrink-0 rounded bg-inset px-1.5 font-mono text-2xs text-muted leading-5">
						{`<${selection.tag}>`}
					</code>
				)}
				<IconButton
					icon="close"
					box="sm"
					label={t("artifacts.edit.close")}
					onClick={onClose}
				/>
			</div>
			{editable && form.el ? (
				<ElementFormGate
					key={`${artifactId}:${form.id}`}
					artifactId={artifactId}
					selection={selection}
					el={form.el}
					post={post}
				/>
			) : (
				<p
					data-testid="edit-blocked"
					className="min-h-0 flex-1 px-3 py-6 text-center text-muted text-sm"
				>
					{body}
				</p>
			)}
			{unsaved.length > 0 && (
				<ul
					role="alert"
					data-testid="edit-unsaved"
					className="flex max-h-48 shrink-0 flex-col gap-3 overflow-y-auto border-border border-t px-3 py-2.5 text-xs"
				>
					{blocked && unsaved.some((x) => x.failed?.error === null) && (
						<li data-testid="edit-fill-blocked" className="text-muted">
							{t(
								blocked === "stale"
									? "artifacts.edit.fillStale"
									: "artifacts.edit.fillUnsaved",
							)}
						</li>
					)}
					{unsaved.map((x) => (
						<UnsavedItem
							key={x.id}
							item={x}
							onRetry={() => retryEdit(artifactId, x.id)}
							onFill={
								editable &&
								!blocked &&
								(contentOf(x).text === undefined || selection.textOnly)
									? () => fill(x)
									: undefined
							}
							onDiscard={() => discard(x)}
						/>
					))}
				</ul>
			)}
			<div
				role="status"
				aria-live="polite"
				data-testid="edit-status"
				className="flex min-h-9 shrink-0 items-center gap-2 border-border border-t px-3 text-muted text-xs"
			>
				{saving ? (
					<>
						<Spinner size={12} />
						{t("artifacts.edit.saving")}
					</>
				) : (
					saved !== null &&
					saved !== savedBefore &&
					t("artifacts.edit.saved", { n: saved })
				)}
			</div>
		</div>
	);
}

/** 一条没存上的改动：原因、改了什么，以及怎么处理。 */
function UnsavedItem({
	item,
	onRetry,
	onFill,
	onDiscard,
}: {
	item: ElementEdit;
	onRetry(): void;
	/** 缺省 = 现在没有能填的元素。 */
	onFill?: () => void;
	onDiscard(): void;
}): ReactNode {
	const { t } = useTranslation();
	const { el } = item;
	const { text, style } = contentOf(item);
	const error = failureOf(item)?.error;
	return (
		<li className="flex min-w-0 flex-col gap-1.5">
			<p className="break-words text-err">
				<code className="mr-1 font-mono">{`<${el.tag}>`}</code>
				{error === null
					? t("artifacts.edit.unsavedConflict")
					: t("artifacts.edit.failed", { reason: describeError(error, t) })}
			</p>
			{text !== undefined && (
				<p className="max-h-20 select-text overflow-y-auto whitespace-pre-wrap break-words rounded bg-inset px-2 py-1 text-fg">
					{text}
				</p>
			)}
			{style && (
				<p className="select-text break-words font-mono text-2xs text-muted">
					{EDITABLE_PROPS.filter((p) => style[p] !== undefined)
						.map((p) => `${p}: ${style[p]}`)
						.join("; ")}
				</p>
			)}
			<div className="flex flex-wrap gap-1.5">
				{error === null ? (
					<Button size="sm" disabled={!onFill} onClick={onFill}>
						{t("artifacts.edit.fill")}
					</Button>
				) : (
					<Button size="sm" onClick={onRetry}>
						{t("artifacts.edit.retry")}
					</Button>
				)}
				{text !== undefined && (
					<Button
						size="sm"
						variant="ghost"
						onClick={() => void copyWithToast(text)}
					>
						{t("common.copy")}
					</Button>
				)}
				<Button size="sm" variant="ghost" onClick={onDiscard}>
					{t("artifacts.edit.discard")}
				</Button>
			</div>
		</li>
	);
}

type TextState =
	/** 原文还没取到，先显示页面给的摘录；这期间写的字见 {@link earlyText} */
	| { kind: "excerpt" }
	| { kind: "ready"; value: string }
	| { kind: "unavailable" };

type ElementFormProps = {
	artifactId: string;
	selection: PageSelection;
	el: ElementRef;
	post: ((body: ParentMessageBody) => void) | null;
};

/** 认得出元素有没有还没存完的改动之后才显示表单（{@link awaitsReply}）；显示了就不再收起。 */
function ElementFormGate(props: ElementFormProps): ReactNode {
	const { t } = useTranslation();
	const { artifactId, el } = props;
	const [ready, setReady] = useState(false);
	if (!ready && !awaitsReply(artifactId, el)) setReady(true);
	useEffect(() => {
		if (ready) return;
		recheckLost(artifactId);
		const id = setInterval(() => recheckLost(artifactId), RECHECK_MS);
		return () => clearInterval(id);
	}, [ready, artifactId]);
	if (ready) return <ElementForm {...props} />;
	return (
		<p
			data-testid="edit-waiting"
			className="flex min-h-0 flex-1 items-start justify-center gap-2 px-3 py-6 text-muted text-sm"
		>
			<Spinner size={14} />
			{t("artifacts.edit.waiting")}
		</p>
	);
}

/** 页面回报的文字可能不全。 */
const isPartial = (sel: PageSelection) =>
	sel.textCut === true || [...sel.text].length >= SELECTION_TEXT_CHARS;

/** 框里的内容换成 `value` 之后，光标与选区放回哪里。 */
interface Caret {
	value: string;
	range: [number, number, "forward" | "backward" | "none"];
}

/** 内容马上要换成 `value`，按 `at` 换算现在的光标与选区；焦点不在框里的不用管。 */
function caretFor(
	box: HTMLTextAreaElement | null,
	value: string,
	at: (position: number) => number,
): Caret | null {
	if (!box || document.activeElement !== box) return null;
	const { selectionStart, selectionEnd, selectionDirection } = box;
	return {
		value,
		range: [at(selectionStart), at(selectionEnd), selectionDirection],
	};
}

/** 一个元素的编辑表单；换元素 = 换 key 重建（卸载时把没保存的改动立即保存到原来的元素）。 */
function ElementForm({
	artifactId,
	selection,
	el,
	post,
}: ElementFormProps): ReactNode {
	const { t } = useTranslation();
	// 建表单时的元素与它还没落成版本的改动：回到刚改过、还在保存或没存上的元素时，接着那份内容改
	const [initial] = useState(() => ({
		at: rebase(artifactId, el),
		change: unsavedChange(artifactId, el),
		excerpt: selection.text,
	}));
	const [raw, setRaw] = useState(() =>
		initialRaw(selection.style, initial.change?.style),
	);
	const [text, setText] = useState<TextState>(() =>
		!selection.textOnly
			? { kind: "unavailable" }
			: initial.change?.text !== undefined
				? { kind: "ready", value: initial.change.text }
				: { kind: "excerpt" },
	);
	const early = earlyText(artifactId, initial.at);
	const partial = isPartial(selection);
	const composing = useRef(false);
	const box = useRef<HTMLTextAreaElement>(null);
	const caret = useRef<Caret | null>(null);
	/** 上屏之后过一拍才为 `false`：输入法收尾时还会自己挪光标。 */
	const held = useRef(false);
	const release = useRef(0);
	const [released, setReleased] = useState(0);
	const tooLong = text.kind === "ready" && !validEditText(text.value);
	const live = useRef({ post, el });
	live.current = { post, el };

	// 卸载（换元素、关面板）时立即保存刚打的字
	useEffect(() => {
		openEarly(artifactId, initial.at);
		return () => {
			clearTimeout(release.current);
			leaveElement(artifactId, live.current.el);
		};
	}, [artifactId, initial]);

	// 帧重载后页面重新选中同一元素：它显示的是已保存的版本，把还没落成版本的改动重新预览上去
	useEffect(() => {
		void selection;
		const cur = live.current;
		preview(cur.post, unsavedChange(artifactId, cur.el) ?? {});
	}, [artifactId, selection]);

	useLayoutEffect(() => {
		const el = box.current;
		if (!caret.current || el?.value !== caret.current.value) return;
		el.setSelectionRange(...caret.current.range);
		caret.current = null;
	});

	// 文字框要填完整的原文（页面回报的只是前 120 个字符的摘录）；只在建表单时读一次，之后以框里的字为准
	const waiting = text.kind === "excerpt";
	useEffect(() => {
		if (!waiting) return;
		let alive = true;
		// 已经写了字的由下面那段并进原文
		const untouched = () => alive && !earlyText(artifactId, initial.at);
		fetchSource(artifactId, initial.at).then(
			(source) => {
				if (!untouched()) return;
				if (source === null) {
					setText({ kind: "unavailable" });
					return;
				}
				const { excerpt } = initial;
				const { text, at } = mergeTyped(source, excerpt, excerpt);
				caret.current = caretFor(
					box.current,
					source,
					text === source ? at : (p) => p,
				);
				setText({ kind: "ready", value: source });
			},
			() => {
				// 摘录是全的就照样能写，写的时候会再取一次
				if (untouched() && partial) setText({ kind: "unavailable" });
			},
		);
		return () => {
			alive = false;
		};
	}, [artifactId, initial, waiting, partial]);

	// 原文到了，把早写的字并进去；正在组字时换掉框里的内容会打断输入法，等上屏
	useEffect(() => {
		void released;
		if (!early || early.source === null || held.current) return;
		const merged = landEarly(artifactId, initial.at);
		if (!merged) return;
		caret.current = caretFor(box.current, merged.text, merged.at);
		setText({ kind: "ready", value: merged.text });
		if (validEditText(merged.text))
			preview(live.current.post, { text: merged.text });
	}, [artifactId, initial, early, released]);

	const change = (prop: EditableProp, value: string) => {
		setRaw((r) => ({ ...r, [prop]: value }));
		const v = fieldValue(prop, value);
		if (v === null) return;
		const style = { [prop]: v };
		writeElement(artifactId, el, { style });
		preview(post, { style });
	};

	const changeText = (value: string) => {
		if (early || waiting) {
			writeEarly(artifactId, initial.at, initial.excerpt, value);
			return;
		}
		setText({ kind: "ready", value });
		// 组字中的拼音不是要保存的内容，等上屏
		if (!composing.current) writeElement(artifactId, el, { text: value });
		if (validEditText(value)) preview(post, { text: value });
	};

	const invalid = (prop: EditableProp) =>
		raw[prop].trim() !== "" && fieldValue(prop, raw[prop]) === null;

	const colorField = (prop: "color" | "background-color", label: string) => {
		const hex = fieldValue(prop, raw[prop]);
		return (
			<Field label={label}>
				<span className="flex items-center gap-2">
					<input
						type="color"
						aria-label={label}
						data-testid={`edit-${prop}-swatch`}
						value={hex ? hex.slice(0, 7) : "#000000"}
						onChange={(e) => change(prop, e.target.value)}
						className="h-8 w-9 shrink-0 cursor-pointer rounded-md border border-border bg-inset p-0.5"
					/>
					<TextInput
						data-testid={`edit-${prop}`}
						value={raw[prop]}
						spellCheck={false}
						placeholder="#000000"
						aria-invalid={invalid(prop) || undefined}
						onChange={(e) => change(prop, e.target.value)}
						className="font-mono"
					/>
				</span>
			</Field>
		);
	};

	const pxField = (prop: "font-size" | "border-radius", label: string) => (
		<Field label={label}>
			<span className="flex items-center gap-1.5">
				<TextInput
					data-testid={`edit-${prop}`}
					type="number"
					inputMode="decimal"
					min={prop === "font-size" ? 1 : 0}
					max={9999}
					step={1}
					value={raw[prop]}
					aria-invalid={invalid(prop) || undefined}
					onChange={(e) => change(prop, e.target.value)}
				/>
				<span className="text-faint text-xs">px</span>
			</span>
		</Field>
	);

	return (
		// 输入会自动保存、失败时也留着，离开页面不必为它再问
		<div
			data-draft-kept=""
			className="flex min-h-0 flex-1 flex-col gap-3 overflow-y-auto p-3"
		>
			{selection.textOnly && (
				<Field
					label={t("artifacts.edit.text")}
					hint={
						tooLong
							? t("artifacts.edit.textTooLong", { max: MAX_EDIT_TEXT_RUNES })
							: text.kind === "unavailable"
								? t("artifacts.edit.textUnavailable")
								: undefined
					}
				>
					<TextArea
						data-testid="edit-text"
						rows={3}
						// 摘录不全的长文字等原文来了才能写；全的先写着，不然点进来接着打的字会丢
						ref={box}
						disabled={!early && text.kind !== "ready" && !(waiting && !partial)}
						value={
							early?.text ??
							(text.kind === "ready"
								? text.value
								: (unsavedChange(artifactId, initial.at)?.text ??
									selection.text))
						}
						aria-invalid={tooLong || undefined}
						onChange={(e) => changeText(e.target.value)}
						onCompositionStart={(e) => {
							composing.current = true;
							held.current = true;
							clearTimeout(release.current);
							if (early || waiting) changeText(e.currentTarget.value);
							else writeElement(artifactId, el, {});
						}}
						onCompositionEnd={(e) => {
							composing.current = false;
							changeText(e.currentTarget.value);
							release.current = window.setTimeout(() => {
								held.current = false;
								setReleased((n) => n + 1);
							});
						}}
						className="resize-y font-sans"
					/>
				</Field>
			)}
			{colorField("color", t("artifacts.edit.color"))}
			{colorField("background-color", t("artifacts.edit.background"))}
			<div className="grid grid-cols-2 gap-3">
				{pxField("font-size", t("artifacts.edit.fontSize"))}
				<Field label={t("artifacts.edit.fontWeight")}>
					<Select
						value={raw["font-weight"]}
						placeholder="—"
						onChange={(v) => change("font-weight", v)}
						options={WEIGHTS.map((w) => ({ value: w, label: w }))}
					/>
				</Field>
			</div>
			<fieldset className="flex min-w-0 flex-col gap-1 text-sm">
				<legend className="mb-1 font-medium text-muted text-xs">
					{t("artifacts.edit.align")}
				</legend>
				<div className="flex gap-0.5 self-start rounded-full border border-border bg-inset p-0.5">
					{ALIGNS.map((a) => {
						const on = raw["text-align"] === a;
						return (
							<button
								key={a}
								type="button"
								aria-pressed={on}
								data-testid={`edit-align-${a}`}
								className={`${tabClass(on)} ${on ? "bg-[var(--segment-on)] shadow-xs" : ""}`}
								onClick={() => change("text-align", a)}
							>
								{t(`artifacts.edit.align_${a}`)}
							</button>
						);
					})}
				</div>
			</fieldset>
			<Field
				label={t("artifacts.edit.padding")}
				hint={t("artifacts.edit.paddingHint")}
			>
				<TextInput
					data-testid="edit-padding"
					value={raw.padding}
					spellCheck={false}
					placeholder="8px 16px"
					aria-invalid={invalid("padding") || undefined}
					onChange={(e) => change("padding", e.target.value)}
					className="font-mono"
				/>
			</Field>
			{pxField("border-radius", t("artifacts.edit.radius"))}
		</div>
	);
}
