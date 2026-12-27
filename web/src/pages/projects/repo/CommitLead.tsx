/**
 * 提交最前面的图，以及「谁做的」：
 * - 知道是哪个 agent 或 role 时是它的头像，提交类型缩在角上；
 * - 只有作者时是提交类型的小瓷片，作者头像缩在角上（满屏同一张脸分不出轻重）；
 * - 标题里认不出类型时直接放作者头像。
 */
import { useQueries } from "@tanstack/react-query";
import { type ReactNode, useCallback } from "react";
import type { Schemas } from "../../../api/client";
import {
	agentFace,
	useAgentAvatars,
	useRoleIdentities,
} from "../../../api/identity-queries";
import { type RepoCommit, repoAvatarsQuery } from "../../../api/repo-queries";
import { useRoleAvatar } from "../../../components/composer/RoleTrack";
import { Avatar, TitleGlyph } from "../../../components/ui/data";
import { IdentityAvatar } from "../../../components/ui/IdentityAvatar";
import { githubAvatarUrl } from "../../../lib/github-avatar";
import { type CommitTitle, describeCommit } from "../../../lib/gitmoji";
import { BUILTIN_ROLE_NAMES, type BuiltinRole } from "../../../lib/model-roles";
import { roleLabel } from "../../../lib/role-label";

type Role = Schemas["ProjectRepoRole"];
type LeadCommit = Schemas["ProjectRepoCommitSummary"] &
	Pick<RepoCommit, "role" | "title" | "stat">;

const MERGE_GLYPH = "🔀";

/**
 * 列表里的标题与类型：GitHub 合并提交用正文里的 PR 标题；标题只说了「合并」的，类型看它带进来的第一个提交。
 */
export function commitTitle(
	c: Pick<LeadCommit, "subject" | "title" | "stat">,
): CommitTitle {
	const own = describeCommit(c.subject);
	const pr = c.title ? describeCommit(c.title) : undefined;
	const glyph = pr?.glyph ?? own.glyph;
	const first =
		glyph === MERGE_GLYPH && c.stat?.firstSubject
			? describeCommit(c.stat.firstSubject)
			: undefined;
	const kind = pr?.kind ?? own.kind ?? first?.kind;
	return {
		...own,
		...pr,
		glyph: first?.glyph ?? glyph,
		...(kind ? { kind } : {}),
	};
}

const MERGE_PULL_RE = /^Merge pull request #(\d+) from /;

/**
 * 详情里的标题与说明，标题与列表同一写法：GitHub 合并提交用正文第一行的 PR 标题。说明里不再重复标题那一行。
 */
export function commitHeading(
	subject: string,
	rawBody: string,
): { title: string; pull?: number; body: string } {
	const [first = "", ...rest] = rawBody.trim().split("\n");
	const merged = MERGE_PULL_RE.exec(subject);
	const own = describeCommit(merged && first ? first : subject);
	const pull = merged ? Number(merged[1]) : own.pull;
	const repeated = describeCommit(first).title === own.title;
	return {
		title: own.title,
		...(pull ? { pull } : {}),
		body: (repeated ? rest.join("\n") : rawBody).trim(),
	};
}

/** 是谁做的，归到一起用的键；与服务端 `personKey` 相同。 */
export const personKey = (
	c: Pick<LeadCommit, "role" | "authorEmail" | "authorName">,
): string =>
	c.role
		? `${c.role.agent ? "agent" : "role"}:${c.role.role}`
		: `author:${(c.authorEmail || c.authorName).toLowerCase()}`;

/** 一次列表里至多问几位作者的 GitHub 头像 */
const AUTHORS_MAX = 6;

/** 按邮箱取作者头像：noreply 邮箱直接推出来，其余每个邮箱借一个提交问服务端。 */
export function useAuthorAvatars(
	projectId: string,
	commits: readonly Schemas["ProjectRepoCommitSummary"][],
): (email: string, size: number) => string | undefined {
	const ask = new Map<string, string>();
	for (const c of commits) {
		const e = c.authorEmail.toLowerCase();
		if (e && !ask.has(e) && !githubAvatarUrl(e, 1)) ask.set(e, c.sha);
		if (ask.size === AUTHORS_MAX) break;
	}
	const found = useQueries({
		queries: [...ask.values()].map((sha) => repoAvatarsQuery(projectId, sha)),
	});
	const urls = new Map(
		found.flatMap(
			(q) =>
				q.data?.avatars.map((a) => [a.email.toLowerCase(), a.avatarUrl]) ?? [],
		) as [string, string][],
	);
	return (email, size) =>
		githubAvatarUrl(email, size * 2) ?? urls.get(email.toLowerCase());
}

/** 谁做的（agent 或 role）的名字与头像。agent 与线程列表同一份；role 自己没设头像时看它指向的别名；两者都没有时是默认 Agent 身份。 */
export function useRoleFace(): (role: Role) => {
	name: string;
	avatar: ReturnType<ReturnType<typeof useRoleAvatar>>;
} {
	const avatarOf = useRoleAvatar();
	const roles = useRoleIdentities().data?.roles;
	const agents = useAgentAvatars().data;
	return useCallback(
		(r) => {
			if (r.agent) {
				const own = agentFace(agents, r.role);
				return {
					name: r.role,
					avatar: { identity: own.face, of: "agent", glyph: own.glyph },
				};
			}
			const own = avatarOf(r.role);
			const avatar = own.of === "agent" && r.alias ? avatarOf(r.alias) : own;
			const name =
				roles?.find((x) => x.role === r.role)?.name ??
				(Object.hasOwn(BUILTIN_ROLE_NAMES, r.role)
					? BUILTIN_ROLE_NAMES[r.role as BuiltinRole]
					: r.role);
			return { name: roleLabel({ id: r.role, name }), avatar };
		},
		[avatarOf, roles, agents],
	);
}

export function CommitLead({
	commit: c,
	size = 20,
	badge = false,
	authorAvatar,
}: {
	commit: LeadCommit;
	size?: number;
	/** 角上带第二张小图（类型或作者） */
	badge?: boolean;
	/** 作者头像地址（`useAuthorAvatars`）；缺省只认 noreply 邮箱 */
	authorAvatar?: (email: string, size: number) => string | undefined;
}): ReactNode {
	const face = useRoleFace();
	const { glyph } = commitTitle(c);
	const small = Math.round(size * 0.53);
	const author = (px: number) => (
		<Avatar
			name={c.authorName}
			src={(authorAvatar ?? ((e, s) => githubAvatarUrl(e, s * 2)))(
				c.authorEmail,
				px,
			)}
			size={px}
			round
		/>
	);
	let main: ReactNode;
	let corner: ReactNode = null;
	if (c.role) {
		const { avatar } = face(c.role);
		main = (
			<IdentityAvatar
				identity={avatar.identity}
				of={avatar.of}
				glyph={avatar.glyph}
				size={size}
			/>
		);
		corner = glyph && (
			<span style={{ fontSize: Math.round(small * 0.62) }}>{glyph}</span>
		);
	} else if (glyph) {
		main = <TitleGlyph icon={glyph} size={size} colored />;
		corner = author(small - 1);
	} else main = author(size);
	return (
		<span
			aria-hidden
			className="relative inline-flex shrink-0"
			title={c.role ? face(c.role).name : c.authorName}
		>
			{main}
			{badge && corner && (
				<span
					className="absolute -right-1.5 -bottom-1 grid place-items-center rounded-full bg-panel leading-none ring-1 ring-border"
					style={{ width: small, height: small }}
				>
					{corner}
				</span>
			)}
		</span>
	);
}
