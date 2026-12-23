/**
 * 元素直接编辑（计划 M14 3.6）：选择模式下选中页面元素时显示在查看器侧栏。字段：文字（仅内容全是文字的元素）、颜色、
 * 背景、字号、字重（100–900 九档）、对齐（左 / 中 / 右）、内边距、圆角；颜色框接受 3 位简写并展开成 6 位。
 *
 * - 字段一变就经帧通道发 `preview-style` / `preview-text`，页面立即显示；停手 800 ms 后保存
 *   （`POST …/element`，落成一个作者为「你」的版本），输入法组字期间不保存。换元素或面板关掉时把还没保存的改动立即保存。
 * - 保存队列在 `element-edits.ts`：每次保存绑定发起时的元素，返回后不动当前的选中、焦点与输入。
 * - 表单跟着元素走：页面重载后同一个元素带着新偏移回来时表单不重建，正在输入的字还在。选中时还认不出它是不是正在
 *   保存的那个，就等应答到了再显示表单，接着最后写的内容改。
 * - 没存上的改动（请求失败，或 409：文件在别处改过）列在面板里，可以重试、填到当前选中的元素、复制或放弃。
 *   当前元素选中于旧版本、或它自己还有没落成版本的改动时不能填，两份都留着：填进去会盖掉当前元素的那一份。
 *
 * 只有跟随最新版本、不在回收站、且元素带本次响应源码标记（`src` 非空）时可编辑，否则显示原因。
 */

import {
	type ReactNode,
	type RefObject,
	useEffect,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import type {
	PageSelection,
	ParentMessageBody,
} from "../../../sandbox/runtime/messages";
import { fetchArtifactFileBytes } from "../../api/artifact-queries";
import i18n from "../../i18n";
import {
	EDITABLE_PROPS,
	type EditableProp,
	type EditableStyle,
	expandHex,
	MAX_EDIT_TEXT_RUNES,
	panelStyle,
	sourceTextAt,
	validEditText,
	validStyleValue,
} from "../../lib/artifacts/editable";
import { copyWithToast } from "../../lib/context-menu/selection-groups";
import { showToast } from "../../state/toasts";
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
import { decodeEntities } from "./edit-landed";
import {
	awaitsReply,
	dropUnsaved,
	type ElementChange,
	type ElementRef,
	isEditing,
	isUnsaved,
	keepText,
	mergeChange,
	rebase,
	refOf,
	type SaveOutcome,
	sameElement,
	saveElement,
	setTyping,
	type UnsavedEdit,
	unsavedChange,
	useElementEdits,
} from "./element-edits";

/** 停手多久后保存。 */
export const EDIT_SAVE_DELAY_MS = 800;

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
	const { saving, saved, unsaved } = useElementEdits(artifactId);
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
	const flush = useRef<(() => void) | null>(null);

	const mounted = useRef(false);
	useEffect(() => {
		mounted.current = true;
		return () => {
			mounted.current = false;
		};
	}, []);

	const onSaved = (outcome: SaveOutcome) => {
		// 面板开着时没存上的改动就列在里面；已经关了才另外提示
		if (outcome.kind === "saved" || mounted.current) return;
		showToast({
			id: `element-edit:${artifactId}`,
			tone: "err",
			text:
				outcome.kind === "conflict"
					? t("artifacts.edit.conflict")
					: t("artifacts.edit.failedClosed", {
							reason: describeError(outcome.error, t),
						}),
		});
	};
	const save = (el: ElementRef, change: ElementChange) =>
		saveElement(artifactId, el, change, onSaved);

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
		unsaved.some((x) => x.error === null && sameElement(artifactId, x.el, el))
			? "stale"
			: isEditing(artifactId, el) || awaitsReply(artifactId, el)
				? "unsaved"
				: null;
	const blocked = editable && form.el ? fillBlock(form.el) : null;

	const fill = (x: UnsavedEdit) => {
		if (!editable || !form.el || fillBlock(form.el)) return;
		dropUnsaved(artifactId, x.id);
		save(form.el, x.change);
		rebuildForm();
	};
	const retry = (x: UnsavedEdit) => {
		// 刚打的字先交出去：同一个元素的话，这一条已经并进那次保存
		flush.current?.();
		if (isUnsaved(artifactId, x.id)) save(x.el, {});
	};
	const discard = (x: UnsavedEdit) => {
		dropUnsaved(artifactId, x.id);
		if (!form.el || !sameElement(artifactId, x.el, form.el)) return;
		// 之后又打的字不在这一条里：先交出去保存，重建的表单接着它显示
		flush.current?.();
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
					size={14}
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
					save={save}
					flushRef={flush}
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
					{blocked && unsaved.some((x) => x.error === null) && (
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
							onRetry={() => retry(x)}
							onFill={
								editable &&
								!blocked &&
								(x.change.text === undefined || selection.textOnly)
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
				{saving > 0 ? (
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
	item: { el, change, error },
	onRetry,
	onFill,
	onDiscard,
}: {
	item: UnsavedEdit;
	onRetry(): void;
	/** 缺省 = 现在没有能填的元素。 */
	onFill?: () => void;
	onDiscard(): void;
}): ReactNode {
	const { t } = useTranslation();
	const { text, style } = change;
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
	| { kind: "loading" }
	| { kind: "ready"; value: string }
	| { kind: "unavailable" };

type ElementFormProps = {
	artifactId: string;
	selection: PageSelection;
	el: ElementRef;
	post: ((body: ParentMessageBody) => void) | null;
	save(el: ElementRef, change: ElementChange): void;
	/** 立即保存还没保存的改动。 */
	flushRef: RefObject<(() => void) | null>;
};

/** 认得出元素有没有还没存完的改动之后才显示表单（{@link awaitsReply}）；显示了就不再收起。 */
function ElementFormGate(props: ElementFormProps): ReactNode {
	const { t } = useTranslation();
	const [ready, setReady] = useState(false);
	if (!ready && !awaitsReply(props.artifactId, props.el)) setReady(true);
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

/** 一个元素的编辑表单；换元素 = 换 key 重建（卸载时把没保存的改动立即保存到原来的元素）。 */
function ElementForm({
	artifactId,
	selection,
	el,
	post,
	save,
	flushRef,
}: ElementFormProps): ReactNode {
	const { t } = useTranslation();
	// 建表单时的元素与它还没落成版本的改动：回到刚改过、还在保存或没存上的元素时，接着原来的内容改
	const [initial] = useState(() => ({
		at: rebase(artifactId, el),
		change: unsavedChange(artifactId, el),
	}));
	const [raw, setRaw] = useState(() =>
		initialRaw(selection.style, initial.change?.style),
	);
	const [text, setText] = useState<TextState>(() =>
		!selection.textOnly
			? { kind: "unavailable" }
			: initial.change?.text !== undefined
				? { kind: "ready", value: initial.change.text }
				: { kind: "loading" },
	);
	// 还没保存的改动（只含合规的值）
	const pending = useRef<ElementChange>({});
	// 打出来的超长文字：存不了，离开这个元素时留在没存上的改动里
	const overlong = useRef<string | undefined>(undefined);
	const composing = useRef(false);
	const timer = useRef<number | undefined>(undefined);
	const tooLong = text.kind === "ready" && !validEditText(text.value);
	const live = useRef({ artifactId, post, save, el, tooLong });
	live.current = { artifactId, post, save, el, tooLong };

	const flush = useRef(() => {
		clearTimeout(timer.current);
		timer.current = undefined;
		const change = pending.current;
		if (!change.style && change.text === undefined) return;
		pending.current = {};
		// 超长的文字存不了，但仍是没保存的输入
		setTyping(live.current.artifactId, live.current.tooLong);
		live.current.save(live.current.el, change);
	});

	// 卸载（换元素、关面板）时立即保存没保存的改动
	useEffect(() => {
		const f = flush.current;
		flushRef.current = f;
		return () => {
			f();
			if (overlong.current !== undefined)
				keepText(
					artifactId,
					live.current.el,
					overlong.current,
					new Error(
						i18n.t("artifacts.edit.textTooLong", { max: MAX_EDIT_TEXT_RUNES }),
					),
				);
			setTyping(artifactId, false);
			if (flushRef.current === f) flushRef.current = null;
		};
	}, [flushRef, artifactId]);

	// 帧重载后页面重新选中同一元素：它显示的是已保存的版本，把还没落成版本的改动重新预览上去
	useEffect(() => {
		void selection;
		const cur = live.current;
		const queued = unsavedChange(cur.artifactId, cur.el);
		const style = { ...queued?.style, ...pending.current.style };
		preview(cur.post, {
			...(Object.keys(style).length > 0 ? { style } : {}),
			text: pending.current.text ?? queued?.text,
		});
	}, [selection]);

	// 文字框要填完整的原文（页面回报的只是前 120 个字符的摘录）；只在建表单时读一次，之后以框里的字为准
	const loading = text.kind === "loading";
	useEffect(() => {
		if (!loading) return;
		let alive = true;
		const { version, path, offset, tag } = initial.at;
		fetchArtifactFileBytes(artifactId, version, path).then(
			(bytes) => {
				if (!alive) return;
				const src = sourceTextAt(bytes, offset, tag);
				setText(
					src === null
						? { kind: "unavailable" }
						: { kind: "ready", value: decodeEntities(src) },
				);
			},
			() => {
				if (alive) setText({ kind: "unavailable" });
			},
		);
		return () => {
			alive = false;
		};
	}, [artifactId, initial, loading]);

	const schedule = () => {
		clearTimeout(timer.current);
		// 组字中的拼音不是要保存的内容，等上屏
		if (composing.current) return;
		timer.current = window.setTimeout(
			() => flush.current(),
			EDIT_SAVE_DELAY_MS,
		);
	};

	const edit = (change: ElementChange) => {
		pending.current = mergeChange(pending.current, change);
		setTyping(artifactId, true);
		preview(post, change);
		schedule();
	};

	const change = (prop: EditableProp, value: string) => {
		setRaw((r) => ({ ...r, [prop]: value }));
		const v = fieldValue(prop, value);
		if (v === null) return;
		edit({ style: { [prop]: v } });
	};

	const changeText = (value: string) => {
		setText({ kind: "ready", value });
		overlong.current = validEditText(value) ? undefined : value;
		if (overlong.current !== undefined) {
			setTyping(artifactId, true);
			return;
		}
		edit({ text: value });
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
						disabled={text.kind !== "ready"}
						value={text.kind === "ready" ? text.value : selection.text}
						aria-invalid={tooLong || undefined}
						onChange={(e) => changeText(e.target.value)}
						onCompositionStart={() => {
							composing.current = true;
							clearTimeout(timer.current);
						}}
						onCompositionEnd={() => {
							composing.current = false;
							if (pending.current.style || pending.current.text !== undefined)
								schedule();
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
								className={`${tabClass(on)} ${on ? "bg-panel shadow-xs" : ""}`}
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
