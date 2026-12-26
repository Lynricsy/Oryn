/**
 * 提交最前面的图：标题认得出类型时是类型的小瓷片（满屏同一位作者时，同一张脸分不出轻重），认不出时是作者头像。
 * 悬停写作者名。
 */
import type { ReactNode } from "react";
import type { Schemas } from "../../../api/client";
import { Avatar, TitleGlyph } from "../../../components/ui/data";
import { githubAvatarUrl } from "../../../lib/github-avatar";
import { describeCommit } from "../../../lib/gitmoji";

export function CommitLead({
	commit: c,
	size = 20,
}: {
	commit: Schemas["ProjectRepoCommitSummary"];
	size?: number;
}): ReactNode {
	const { glyph } = describeCommit(c.subject);
	return (
		<span className="inline-flex shrink-0" title={c.authorName}>
			{glyph ? (
				<TitleGlyph icon={glyph} size={size} colored />
			) : (
				<Avatar
					name={c.authorName}
					src={githubAvatarUrl(c.authorEmail, size * 2)}
					size={size}
					round
				/>
			)}
		</span>
	);
}
