/** 查看器里没发出去的评论：评论框已经收起，字留在这里，可以重发、复制或放弃。 */
import { type ReactNode, useEffect } from "react";
import { useTranslation } from "react-i18next";
import { useCreateArtifactComment } from "../../api/artifact-queries";
import { copyWithToast } from "../../lib/context-menu/selection-groups";
import { Button, describeError } from "../ui/primitives";
import { anchorLabel } from "./anchors";
import {
	dropUnsentComment,
	patchUnsentComment,
	type UnsentComment,
	useUnsentComments,
	watchUnsentComments,
} from "./unsent-comments";

export function UnsentComments({
	artifactId,
}: {
	artifactId: string;
}): ReactNode {
	const { t } = useTranslation();
	const list = useUnsentComments(artifactId);
	const { mutateAsync } = useCreateArtifactComment();
	useEffect(() => watchUnsentComments(artifactId), [artifactId]);
	if (list.length === 0) return null;

	const resend = ({ id, anchor, body }: UnsentComment) => {
		patchUnsentComment(artifactId, id, { sending: true });
		mutateAsync({ id: artifactId, anchor, body: body.trim() }).then(
			() => dropUnsentComment(artifactId, id),
			(error: unknown) =>
				patchUnsentComment(artifactId, id, { sending: false, error }),
		);
	};

	return (
		<ul
			role="alert"
			data-testid="comments-unsent"
			data-unsaved=""
			className="flex max-h-48 shrink-0 flex-col gap-3 overflow-y-auto border-border border-b bg-inset px-3 py-2 text-xs"
		>
			{list.map((x) => (
				<li key={x.id} className="flex min-w-0 flex-col gap-1.5">
					<p className="break-words text-err">
						<span className="mr-1 text-muted">{anchorLabel(x.anchor, t)}</span>
						{t("artifacts.comments.failedOther", {
							reason: describeError(x.error, t),
						})}
					</p>
					<p className="max-h-20 select-text overflow-y-auto whitespace-pre-wrap break-words rounded bg-panel px-2 py-1 text-fg">
						{x.body}
					</p>
					<div className="flex flex-wrap gap-1.5">
						<Button size="sm" disabled={x.sending} onClick={() => resend(x)}>
							{t("artifacts.comments.resend")}
						</Button>
						<Button
							size="sm"
							variant="ghost"
							onClick={() => void copyWithToast(x.body)}
						>
							{t("common.copy")}
						</Button>
						<Button
							size="sm"
							variant="ghost"
							disabled={x.sending}
							onClick={() => dropUnsentComment(artifactId, x.id)}
						>
							{t("artifacts.edit.discard")}
						</Button>
					</div>
				</li>
			))}
		</ul>
	);
}
