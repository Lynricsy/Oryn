/** 文件页「找文件」的结果：在整个仓库的路径里按名字和目录匹配，名字命中的在前，同分时路径短的在前。 */
import { type ReactNode, useMemo } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import { useRepoPaths } from "../../../api/repo-queries";
import { Highlighted } from "../../../components/palette/PaletteFrame";
import { FileTypeIcon } from "../../../components/ui/FileTypeIcon";
import { EmptyState } from "../../../components/ui/primitives";
import { QueryState, Skeleton } from "../../../components/ui/QueryState";
import { baseName, parentPath } from "../../../lib/file-source";
import {
	fold,
	matchFields,
	queryTerms,
	type TextRange,
} from "../../../lib/palette-match";
import { RepoBox } from "../home/RepoBox";
import { repoFileHref } from "./paths";

/** 至多列出的条数 */
const HITS_MAX = 200;

interface Hit {
	path: string;
	name: string;
	dir: string;
	score: number;
	ranges: TextRange[][];
}

export function useFileHits(
	projectId: string,
	refName: string,
	query: string,
): { query: ReturnType<typeof useRepoPaths>; hits: Hit[]; total: number } {
	const terms = useMemo(() => queryTerms(query), [query]);
	const paths = useRepoPaths(projectId, refName, terms.length > 0);
	const files = useMemo(
		() =>
			paths.data?.paths.map((path) => {
				const name = baseName(path);
				const dir = parentPath(path);
				return { path, name, dir, fields: [fold(name), fold(dir)] };
			}),
		[paths.data],
	);
	const hits = useMemo(() => {
		if (!files || terms.length === 0) return [];
		const out: Hit[] = [];
		for (const { fields, ...f } of files) {
			const m = matchFields(terms, fields);
			if (m) out.push({ ...f, ...m });
		}
		return out.sort(
			(a, b) => b.score - a.score || a.path.length - b.path.length,
		);
	}, [files, terms]);
	return { query: paths, hits: hits.slice(0, HITS_MAX), total: hits.length };
}

export function FileHits({
	projectId,
	refName,
	found: { query, hits, total },
}: {
	projectId: string;
	refName: string;
	found: ReturnType<typeof useFileHits>;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<QueryState query={query} skeleton={<Skeleton count={8} />}>
			{() => (
				<RepoBox>
					{hits.length === 0 ? (
						<EmptyState icon="search" title={t("projectRepo.files.noMatch")} />
					) : (
						<ul data-testid="repo-file-hits">
							{hits.map((h) => (
								<li
									key={h.path}
									className="border-border border-t first:border-t-0"
								>
									<Link
										to={repoFileHref(projectId, h.path, refName)}
										className="flex min-h-10 items-center gap-3 px-4 py-2 text-sm transition-colors duration-150 hover:bg-hover"
									>
										<FileTypeIcon name={h.name} kind="file" size={16} />
										<span className="min-w-0 max-w-full shrink-0 truncate text-fg">
											<Highlighted text={h.name} ranges={h.ranges[0]} />
										</span>
										<span className="min-w-0 truncate text-faint text-xs">
											<Highlighted text={h.dir} ranges={h.ranges[1]} />
										</span>
									</Link>
								</li>
							))}
						</ul>
					)}
					{total > hits.length && (
						<p className="border-border border-t px-4 py-2 text-faint text-xs">
							{t("projectRepo.files.moreHits", { count: hits.length })}
						</p>
					)}
				</RepoBox>
			)}
		</QueryState>
	);
}
