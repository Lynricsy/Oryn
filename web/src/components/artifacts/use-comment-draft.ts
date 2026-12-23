/**
 * 查看器里正在写的新评论。评论框会跟着别的操作收起（看旧版本、换模式、打开编辑器、关面板、换 artifact、换页），
 * 这些都归到「现在能不能写评论」与卸载两件事上，不用每个入口各自处理：收起时写了的字连同锚点进「没发出的评论」列表，
 * 能写了就在原处重新打开，仍对着原来的元素。
 */
import { type RefObject, useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import type { ArtifactCommentAnchor } from "../../api/artifact-queries";
import { keepUnsentComment, takeClosedComment } from "./unsent-comments";

export interface CommentDraft {
	/** 评论框的 key：换了就是另一个框，原来的字不带过来。 */
	id: number;
	anchor: ArtifactCommentAnchor;
	/** 浮框位置（帧容器坐标）。 */
	at: { x: number; y: number };
	/** 打开时框里的字。 */
	body: string;
	/** 收起过又重新打开的：点别的元素时原来的字不跟过去。 */
	reopened: boolean;
}

let seq = 0;

export function useCommentDraft(
	artifactId: string,
	/** 现在能写评论。 */
	usable: boolean,
): {
	draft: CommentDraft | null;
	/** 框里还没提交的字，由评论框更新。 */
	bodyRef: RefObject<string>;
	start(anchor: ArtifactCommentAnchor, at: { x: number; y: number }): void;
	/** 收起 `which` 这个框；提交返回时可能已经在给别的元素写，那时不动，返回 `false`。 */
	close(which: CommentDraft): boolean;
} {
	const { t } = useTranslation();
	const [draft, setDraft] = useState<CommentDraft | null>(null);
	// 卸载与提交返回时要的是最新的，不等渲染
	const current = useRef<CommentDraft | null>(null);
	const bodyRef = useRef("");
	const [{ show, stash }] = useState(() => {
		const show = (next: CommentDraft | null) => {
			current.current = next;
			bodyRef.current = next?.body ?? "";
			setDraft(next);
		};
		const stash = (id: string, reason: string) => {
			if (current.current && bodyRef.current.trim() !== "")
				keepUnsentComment(id, {
					anchor: current.current.anchor,
					body: bodyRef.current,
					error: new Error(reason),
					at: current.current.at,
				});
			show(null);
		};
		return { show, stash };
	});

	useEffect(() => {
		if (!usable) return;
		const kept = takeClosedComment(artifactId);
		if (kept) show({ ...kept, id: ++seq, reopened: true });
		return () => stash(artifactId, t("artifacts.comments.boxClosed"));
	}, [artifactId, usable, t, show, stash]);

	return {
		draft: usable ? draft : null,
		bodyRef,
		start: (anchor, at) => {
			if (current.current?.reopened)
				stash(artifactId, t("artifacts.comments.boxClosed"));
			// 开着的框改点别的元素：框移过去，字跟着走
			const open = current.current;
			show({
				id: open?.id ?? ++seq,
				anchor,
				at,
				body: open ? bodyRef.current : "",
				reopened: false,
			});
		},
		close: (which) => {
			if (current.current !== which) return false;
			show(null);
			return true;
		},
	};
}
