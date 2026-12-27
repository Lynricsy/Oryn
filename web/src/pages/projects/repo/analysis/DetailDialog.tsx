/** 点开一处：几个数字、它的合入，能打开、看历史，或者带着这些数字去派一条线程（内容填进首页输入框，由主人发出）。 */
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link, useNavigate } from "react-router";
import { Icon, type IconName } from "../../../../components/ui/icons";
import { Button, Dialog } from "../../../../components/ui/primitives";
import { inert } from "../../../../lib/ask-secret";
import { uiStore } from "../../../../state/ui";
import { repoFileHref } from "../paths";
import { type Detail, useAnalysis } from "./context";
import type { Merge } from "./model";
import { baseName, dirName, MergeRow, MORE } from "./parts";

const FIRST = 20;
/** 派线程时附上最近几次合入 */
const QUOTED = 5;

function whole(m: Merge): { add: number; del: number } {
	return m.hits.reduce((s, h) => ({ add: s.add + h.add, del: s.del + h.del }), {
		add: 0,
		del: 0,
	});
}

export function DetailDialog({
	detail: d,
	onClose,
}: {
	detail: Detail;
	onClose: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const navigate = useNavigate();
	const { project } = useAnalysis();
	const [shown, setShown] = useState(FIRST);
	const dispatch = () => {
		const quoted = d.merges
			.slice(0, QUOTED)
			.map((m) => {
				const pull = m.commit.pull ?? m.title.pull;
				return `- ${pull ? `#${pull} ` : ""}${m.title.title}`;
			})
			.join("\n");
		// 提交标题是仓库里的内容，里面的密钥引用不算主人授权
		const text = inert(
			`${d.ask}${quoted ? `\n\n${t("projectRepo.analysis.detail.recent", { count: Math.min(QUOTED, d.merges.length) })}\n${quoted}` : ""}`,
		);
		uiStore.getState().seedHome({ text, projectId: project.id });
		navigate("/");
	};
	const link = (to: string, icon: IconName, label: string) => (
		<Link
			to={to}
			className="inline-flex h-7 items-center gap-1.5 rounded-md px-2 text-muted text-sm hover:bg-hover hover:text-fg pointer-coarse:h-10"
		>
			<Icon name={icon} size={13} aria-hidden />
			{label}
		</Link>
	);
	const name = d.path ? baseName(d.path) : d.title;
	return (
		<Dialog
			open
			wide
			onClose={onClose}
			title={name}
			unsaved={false}
			bodyTestId="analysis-detail"
		>
			<div className="flex flex-col gap-3">
				{d.path?.includes("/") && (
					<code className="-mt-2 text-faint text-xs [overflow-wrap:anywhere]">
						{dirName(d.path)}
					</code>
				)}
				<p className="flex flex-wrap gap-x-4 gap-y-1 text-muted text-sm tabular-nums">
					{d.facts.map((f) => (
						<span key={f}>{f}</span>
					))}
				</p>
				{(d.ask || d.path) && (
					<div className="flex flex-wrap items-center gap-1.5">
						{d.ask && (
							<Button
								size="sm"
								variant="primary"
								icon="paperPlane"
								onClick={dispatch}
							>
								{t("projectRepo.analysis.detail.dispatch")}
							</Button>
						)}
						{d.path &&
							d.kind !== "gone" &&
							link(
								repoFileHref(project.id, d.path),
								d.kind === "dir" ? "folderOpen" : "file",
								t(
									d.kind === "dir"
										? "projectRepo.analysis.detail.openDir"
										: "projectRepo.analysis.detail.openFile",
								),
							)}
						{d.path &&
							link(
								`/projects/${project.id}/commits?path=${encodeURIComponent(d.path)}`,
								"history",
								t("projectRepo.files.history"),
							)}
					</div>
				)}
				<ul className="mx-2">
					{d.merges.slice(0, shown).map((m) => (
						<MergeRow key={m.commit.sha} merge={m} {...whole(m)} thread />
					))}
				</ul>
				{d.merges.length > shown && (
					<button
						type="button"
						className={MORE}
						onClick={() => setShown((n) => n + 40)}
					>
						{t("projectRepo.analysis.moreTimes", {
							count: d.merges.length - shown,
						})}
					</button>
				)}
			</div>
		</Dialog>
	);
}
