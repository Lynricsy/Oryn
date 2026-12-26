/**
 * 文件表表头里的一行「最近一次提交」：作者与 Co-authored-by 共同作者的圆形头像叠放和名字、标题、短 sha、多久前，
 * 行尾是 `history`（通常是 {@link HistoryLink}）。主页「文件」区块与文件页共用。
 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import {
	type RepoCommit,
	useRepoCommitAvatars,
} from "../../../api/repo-queries";
import { Avatar } from "../../../components/ui/data";
import { Icon } from "../../../components/ui/icons";
import { formatCount, formatRelative } from "../../../lib/format";
import { githubAvatarUrl } from "../../../lib/github-avatar";
import { describeCommit } from "../../../lib/gitmoji";

/** 头像最多叠放几个；越靠前（作者）层级越高，共同作者依次压在下面 */
const AVATAR_LAYERS = ["z-30", "z-20", "z-10"];

/**
 * 作者与共同作者：「A」「A 和 B」「A 和其他 N 人」，名字加粗；悬停显示全部 `名字 <邮箱>`。
 * 头像：GitHub noreply 邮箱直接推出地址（按 2 倍像素取）；其余邮箱问服务端（GitHub 按邮箱对账号），
 * 只在叠放的几个人里有这种邮箱时才请求；对不上或加载失败时是首字。
 */
function Authors({
	projectId,
	commit: c,
}: {
	projectId: string;
	commit: RepoCommit;
}): ReactNode {
	const { t } = useTranslation();
	const people = [
		{ name: c.authorName, email: c.authorEmail },
		...(c.coAuthors ?? []),
	];
	const shown = people.slice(0, AVATAR_LAYERS.length).map((p) => ({
		...p,
		derived: githubAvatarUrl(p.email, 40),
	}));
	const resolved = useRepoCommitAvatars(
		projectId,
		c.sha,
		shown.some((p) => p.email && !p.derived),
	);
	const byEmail = new Map(
		resolved.data?.avatars.map((a) => [a.email.toLowerCase(), a.avatarUrl]),
	);
	const [first, second] = people;
	return (
		<span
			// 可收缩、至多占一半：窄屏上作者名先截断，同排的提交标题与右侧总数仍留得下
			className="flex min-w-0 max-w-[50%] shrink items-center gap-2"
			title={people
				.map((p) => (p.email ? `${p.name} <${p.email}>` : p.name))
				.join("\n")}
		>
			{/* isolate：头像的 z 层级只在这一组里比较，不会压到页面上的弹层 */}
			<span className="isolate flex shrink-0 items-center">
				{shown.map((p, i) => (
					<Avatar
						key={`${p.email}\0${p.name}`}
						name={p.name}
						size={20}
						round
						src={p.derived ?? byEmail.get(p.email.toLowerCase())}
						// 叠放：后面的往左塞到前一个下面（不盖住首字），每个都描一圈表头底色隔开
						className={`relative ring-2 ring-raised ${AVATAR_LAYERS[i]} ${i ? "-ml-1" : ""}`}
					/>
				))}
			</span>
			<span className="min-w-0 max-w-72 truncate text-muted">
				<b className="font-medium text-fg">{first?.name}</b>
				{people.length === 2 && second ? (
					<>
						{` ${t("projectRepo.files.and")} `}
						<b className="font-medium text-fg">{second.name}</b>
					</>
				) : people.length > 2 ? (
					` ${t("projectRepo.files.andOthers", { count: people.length - 1 })}`
				) : null}
			</span>
		</span>
	);
}

/** 进提交子页的「N 次提交」；总数统计不出来时只写「提交」。 */
export function HistoryLink({
	to,
	total,
}: {
	to: string;
	total?: number;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<Link
			to={to}
			className="inline-flex shrink-0 items-center gap-1 rounded-md px-1.5 py-1 font-medium text-fg text-xs transition-colors duration-150 hover:bg-hover"
		>
			<Icon name="history" size={14} aria-hidden className="text-faint" />
			{total === undefined
				? t("projectRepo.nav.commits")
				: t("projectRepo.files.commitCount", {
						count: total,
						n: formatCount(total),
					})}
		</Link>
	);
}

export function HeadCommit({
	projectId,
	commit: c,
	search = "",
	history,
	now,
}: {
	projectId: string;
	commit: RepoCommit;
	/** 接在提交详情地址后面的查询串（`?ref=…`） */
	search?: string;
	history?: ReactNode;
	now: number;
}): ReactNode {
	const to = `/projects/${projectId}/commits/${c.sha}${search}`;
	return (
		<>
			<div
				data-testid="repo-head-commit"
				className="flex min-w-0 flex-1 items-center gap-2"
			>
				<Authors projectId={projectId} commit={c} />
				<Link
					to={to}
					title={c.subject}
					className="min-w-0 flex-1 truncate text-muted hover:text-accent-ink hover:underline"
				>
					{describeCommit(c.subject).title}
				</Link>
				<Link
					to={to}
					className="hidden shrink-0 font-mono text-faint text-xs hover:text-accent-ink hover:underline sm:inline"
				>
					{c.shortSha}
				</Link>
				<span className="shrink-0 text-faint text-xs tabular-nums">
					{formatRelative(c.ts, now)}
				</span>
			</div>
			{history}
		</>
	);
}
