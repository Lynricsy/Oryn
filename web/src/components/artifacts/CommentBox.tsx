/**
 * 新建评论的浮框（计划 M14 3.3）：评论模式下点页面元素后，在点击处弹出（宽 340）。
 * 定位在调用方的 `relative` 容器里：`at` 是容器坐标，浮框自己夹在容器之内（下方放不下就翻到上方），容器变了大小跟着挪。
 * `Mod+Enter` 提交，`Esc` 取消；正文超过 4000 字禁用提交。提交成功后由调用方收起；提交在途时又补写了字，框留着，只剩补写的部分。
 * 提交失败时框还在就把原因写在框里；框已经收起或换到别的元素，那条评论留在查看器的「没发出」列表里（`unsent-comments.ts`）。
 */

import {
	type KeyboardEvent,
	type ReactNode,
	type RefObject,
	useEffect,
	useLayoutEffect,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import {
	type ArtifactCommentAnchor,
	type ArtifactCommentThread,
	useCreateArtifactComment,
} from "../../api/artifact-queries";
import { runeCount } from "../../lib/artifacts/editable";
import { copyWithToast } from "../../lib/context-menu/selection-groups";
import { confirmDiscard } from "../../lib/dialog-draft";
import { isImeKeyEvent } from "../../lib/ime";
import { holdsOnUnload } from "../../lib/leave-page";
import { showToast } from "../../state/toasts";
import { Icon } from "../ui/icons";
import { Button, describeError } from "../ui/primitives";
import { anchorLabel } from "./anchors";
import { keepUnsentComment } from "./unsent-comments";

export const COMMENT_BOX_WIDTH = 340;
/** 单条评论的码点上限（同服务端 `MaxCommentRunes`）。 */
export const MAX_COMMENT_RUNES = 4000;
/** 浮框离容器边缘与点击处的间距。 */
const GAP = 8;
/** 估计的浮框高度：下方放不下时翻到点击处上方。 */
const EST_HEIGHT = 176;

/** 评论正文输入框的样式（新建与回复共用）。 */
export const COMMENT_FIELD =
	"w-full resize-none rounded-md border border-border bg-inset px-2.5 py-1.5 text-sm text-fg placeholder:text-faint transition-[border-color,box-shadow] duration-150 focus-visible:border-accent focus-visible:outline-none focus-visible:ring-3 focus-visible:ring-accent/20";

/** `Mod+Enter`（⌘ 或 Ctrl）；输入法组字中的不算。 */
export function isSubmitKey(e: KeyboardEvent): boolean {
	return (
		e.key === "Enter" &&
		(e.metaKey || e.ctrlKey) &&
		!isImeKeyEvent(e.nativeEvent)
	);
}

/** 正文能否提交：非空且不超过上限。 */
export function commentSubmittable(body: string): boolean {
	return body.trim() !== "" && runeCount(body) <= MAX_COMMENT_RUNES;
}

/** 字数接近或超过上限时显示「n / 4000」。 */
export function CommentCount({ body }: { body: string }): ReactNode {
	const n = runeCount(body);
	if (n <= MAX_COMMENT_RUNES * 0.9) return null;
	return (
		<span
			data-testid="comment-count"
			className={`text-xs tabular-nums ${n > MAX_COMMENT_RUNES ? "text-err" : "text-faint"}`}
		>
			{n} / {MAX_COMMENT_RUNES}
		</span>
	);
}

/** 浮框在容器里的位置与宽度。 */
export function commentBoxPlacement(
	at: { x: number; y: number },
	bounds: { width: number; height: number },
): { left: number; top: number; width: number } {
	const width = Math.max(
		0,
		Math.min(COMMENT_BOX_WIDTH, bounds.width - 2 * GAP),
	);
	const left = Math.max(GAP, Math.min(at.x, bounds.width - width - GAP));
	const below = at.y + GAP;
	const top =
		below + EST_HEIGHT <= bounds.height - GAP
			? below
			: Math.max(GAP, at.y - EST_HEIGHT - GAP);
	return { left, top, width };
}

/** 框里的字去掉已经提交的那段；改过前文、认不出那段时原样返回。 */
function restOf(body: string, sent: string): string {
	const s = body.trimStart();
	return s.startsWith(sent) ? s.slice(sent.length).trimStart() : body;
}

export function CommentBox({
	artifactId,
	anchor,
	at,
	onDone,
	onCancel,
	bodyRef,
}: {
	/** 打开时框里的字；之后这里写当前内容，已在途的那份不算。调用方据此在收起时留住没提交的字。 */
	bodyRef: RefObject<string>;
	artifactId: string;
	anchor: ArtifactCommentAnchor;
	/** 点击处（容器坐标）。 */
	at: { x: number; y: number };
	onDone(thread: ArtifactCommentThread): void;
	onCancel(): void;
}): ReactNode {
	const { t } = useTranslation();
	const [body, setBody] = useState(() => bodyRef.current);
	const fieldRef = useRef<HTMLTextAreaElement>(null);
	// 点了元素就是要写评论：弹出即聚焦
	useEffect(() => fieldRef.current?.focus(), []);
	const create = useCreateArtifactComment();
	const ok = commentSubmittable(body) && !create.isPending;
	const rootRef = useRef<HTMLDivElement>(null);
	const [bounds, setBounds] = useState({ width: 0, height: 0 });
	useLayoutEffect(() => {
		const box = rootRef.current?.parentElement;
		if (!box) return;
		const measure = () => {
			const { width, height } = box.getBoundingClientRect();
			// 手机上看侧栏时容器是隐藏的
			if (width > 0) setBounds({ width, height });
		};
		measure();
		if (typeof ResizeObserver === "undefined") return;
		const ro = new ResizeObserver(measure);
		ro.observe(box);
		return () => ro.disconnect();
	}, []);
	const place = commentBoxPlacement(at, bounds);
	const label = anchorLabel(anchor, t);

	const live = useRef({ anchor, body });
	live.current = { anchor, body };
	bodyRef.current =
		create.isPending && create.variables.anchor === anchor
			? restOf(body, create.variables.body)
			: body;
	const mounted = useRef(false);
	useEffect(() => {
		mounted.current = true;
		return () => {
			mounted.current = false;
		};
	}, []);
	const composing = useRef(false);
	/** 组字期间已提交成功的正文：等上屏再从框里去掉，否则会打断组字。 */
	const sentWhileComposing = useRef<string | null>(null);
	// 提交在途时改点了别的元素：已提交的字属于原来那条评论，不带到新的框里
	const [shownAnchor, setShownAnchor] = useState(anchor);
	if (shownAnchor !== anchor) {
		setShownAnchor(anchor);
		if (create.isPending) setBody(restOf(body, create.variables.body));
	}

	// 换页、收起都由调用方留住；刷新页面留不住
	useEffect(() => holdsOnUnload(() => live.current.body.trim() !== ""), []);
	/** 主人要收起评论框：写了字先确认。 */
	const cancel = () => {
		if (body.trim() === "") onCancel();
		else
			void confirmDiscard(t).then((ok) => {
				if (ok) onCancel();
			});
	};
	const submit = () => {
		if (!ok) return;
		const text = body.trim();
		/** 框还开着，且还是给发起时的那个元素写的。 */
		const shown = () => mounted.current && live.current.anchor === anchor;
		// 用 Promise 而不是 mutate 的回调：框卸载之后那些回调不再触发
		create.mutateAsync({ id: artifactId, anchor, body: text }).then(
			(thread) => {
				if (!shown() || restOf(live.current.body, text) === "") {
					onDone(thread);
					return;
				}
				if (composing.current) sentWhileComposing.current = text;
				else setBody((now) => restOf(now, text));
			},
			(error: unknown) => {
				if (shown()) return;
				if (keepUnsentComment(artifactId, { anchor, body: text, error }))
					return;
				showToast({
					tone: "err",
					text: t("artifacts.comments.failedClosed", {
						reason: describeError(error, t),
					}),
					action: {
						label: t("artifacts.comments.copyBody"),
						run: () => void copyWithToast(text),
					},
				});
			},
		);
	};

	return (
		<div
			ref={rootRef}
			role="dialog"
			aria-label={t("artifacts.comments.new")}
			data-testid="comment-box"
			style={place}
			className="absolute z-20 flex flex-col gap-2 rounded-lg border border-border bg-panel p-2.5 shadow-xl"
		>
			<div className="flex min-w-0 items-center gap-1.5 text-faint text-xs">
				<Icon name="message" size={12} className="shrink-0" />
				<span className="min-w-0 truncate" title={label}>
					{label}
				</span>
			</div>
			<textarea
				ref={fieldRef}
				rows={3}
				data-draft-kept=""
				value={body}
				aria-label={t("artifacts.comments.new")}
				placeholder={t("artifacts.comments.placeholder")}
				onChange={(e) => setBody(e.target.value)}
				onCompositionStart={() => {
					composing.current = true;
				}}
				onCompositionEnd={() => {
					composing.current = false;
					const sent = sentWhileComposing.current;
					sentWhileComposing.current = null;
					if (sent !== null) setBody((now) => restOf(now, sent));
				}}
				onKeyDown={(e) => {
					if (isImeKeyEvent(e.nativeEvent)) return;
					if (e.key === "Escape") {
						e.preventDefault();
						e.stopPropagation();
						cancel();
					} else if (isSubmitKey(e)) {
						e.preventDefault();
						submit();
					}
				}}
				className={COMMENT_FIELD}
			/>
			{create.isError && create.variables.anchor === anchor && (
				<p role="alert" className="break-words text-err text-xs">
					{describeError(create.error, t)}
				</p>
			)}
			<div className="flex items-center gap-2">
				<CommentCount body={body} />
				<span className="flex-1" />
				<Button size="sm" variant="ghost" onClick={cancel}>
					{t("common.cancel")}
				</Button>
				<Button
					size="sm"
					variant="primary"
					data-testid="comment-submit"
					title={t("artifacts.comments.submitHint")}
					disabled={!ok}
					onClick={submit}
				>
					{t("artifacts.comments.submit")}
				</Button>
			</div>
		</div>
	);
}
