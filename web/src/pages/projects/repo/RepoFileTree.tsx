/**
 * 文件页左侧的文件树（打开文件时才出现）：复用 `FileTree`，目录按需读取；当前文件的各级目录自动展开并滚到看得见的地方，
 * 手动展开的目录在换文件后保持展开。
 */
import { useQueries } from "@tanstack/react-query";
import { type ReactNode, useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { repoTreeQuery } from "../../../api/repo-queries";
import { type DirState, FileTree } from "../../../components/files/FileTree";
import {
	copyFilePath,
	shareFile,
} from "../../../components/files/file-actions";
import { describeError } from "../../../components/ui/primitives";
import { downloadUrl } from "../../../lib/artifacts/download";
import { type FileSource, repoFileEntry } from "../../../lib/file-source";
import { showToast } from "../../../state/toasts";

const CAPS = {
	write: false,
	mkdir: false,
	rename: false,
	upload: false,
	download: true,
};

/** 路径的各级上级目录，从浅到深，不含根。 */
function ancestors(path: string): string[] {
	const segs = path.split("/").slice(0, -1);
	return segs.map((_, i) => segs.slice(0, i + 1).join("/"));
}

const reveal = (path: string) =>
	Object.fromEntries(ancestors(path).map((d) => [d, true]));

export function RepoFileTree({
	projectId,
	refName,
	path,
	source,
	onOpen,
}: {
	projectId: string;
	refName: string;
	path: string;
	source: FileSource;
	onOpen: (path: string) => void;
}): ReactNode {
	const { t } = useTranslation();
	const box = useRef<HTMLDivElement>(null);
	const [shown, setShown] = useState({ path, expanded: reveal(path) });
	if (shown.path !== path)
		setShown({ path, expanded: { ...shown.expanded, ...reveal(path) } });
	const { expanded } = shown;
	const want = [
		"",
		...Object.keys(expanded).filter(
			(d) => expanded[d] && ancestors(d).every((a) => expanded[a]),
		),
	];
	const loaded = useQueries({
		queries: want.map((d) => repoTreeQuery(projectId, refName, d, false)),
	});
	const dirs: Record<string, DirState> = {};
	want.forEach((d, i) => {
		const q = loaded[i];
		if (q?.data)
			dirs[d] = { status: "ok", entries: q.data.entries.map(repoFileEntry) };
		else if (q?.error) dirs[d] = { status: "error", error: q.error };
		else dirs[d] = { status: "loading" };
	});
	const ready = ["", ...ancestors(path)].every((d) => dirs[d]?.status === "ok");
	// biome-ignore lint/correctness/useExhaustiveDependencies: 换文件、或它的各级目录读到之后，把它滚进视野
	useEffect(() => {
		const el = box.current;
		const row = el?.querySelector('[role="treeitem"][aria-selected="true"]');
		if (!el || !row) return;
		// 不用 scrollIntoView：左栏展开的动画中途它会把外层也横向推走
		const r = row.getBoundingClientRect();
		const b = el.getBoundingClientRect();
		if (r.top < b.top || r.top + 28 > b.bottom)
			el.scrollTop += r.top - b.top - b.height / 2;
	}, [path, ready]);
	return (
		<div ref={box} className="h-full overflow-y-auto">
			<FileTree
				rootPath=""
				dirs={dirs}
				expanded={expanded}
				selectedPath={path}
				caps={CAPS}
				filterable={false}
				onToggle={(e) =>
					setShown((s) => ({
						...s,
						expanded: { ...s.expanded, [e.path]: !s.expanded[e.path] },
					}))
				}
				onRetry={(d) => void loaded[want.indexOf(d)]?.refetch()}
				onOpen={(e) => onOpen(e.path)}
				onAction={(action, entry) => {
					if (!entry) return;
					if (action === "copyPath") void copyFilePath(entry.path, t);
					else if (action === "share")
						shareFile(source, entry).catch((e: unknown) =>
							showToast({ text: describeError(e, t), tone: "err" }),
						);
					else if (action === "download") {
						const url = source.downloadUrl(entry.path);
						if (url) downloadUrl(url, entry.name);
					}
				}}
				onDropFiles={() => {}}
			/>
		</div>
	);
}
