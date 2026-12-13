/**
 * artifact 的导出（计划 M14 2.7；M52 S1 拆成「取 blob」与「保存 / 分享」两步）：
 * 每种格式先取回一个文件，再按 `deliver` 下载或交给系统分享面板（`openShareSheet`）。
 * 进度、结果与失败（可重试）用同一条 toast 报告。
 * `useExportLeaves` 给出各格式的菜单项，「导出」与「分享副本」两处共用。
 */
import { type QueryClient, useQueryClient } from "@tanstack/react-query";
import type { TFunction } from "i18next";
import { useTranslation } from "react-i18next";
import {
	type Artifact,
	artifactDetailQuery,
	fetchArtifactExport,
	fetchArtifactPng,
	useArtifactCapabilities,
} from "../../api/artifact-queries";
import { api, unwrap } from "../../api/client";
import { dispositionName, downloadBlob } from "../../lib/artifacts/download";
import { exportDocx } from "../../lib/artifacts/export-docx";
import { exportPptx } from "../../lib/artifacts/export-pptx";
import { isOfficeType, OFFICE_EXT } from "../../lib/artifacts/office/formats";
import { openShareSheet } from "../../lib/share-sheet";
import { showToast } from "../../state/toasts";
import { describeError, type MenuItem } from "../ui/primitives";

/** 取回的文件交给谁：下载，或系统分享面板。 */
export type Deliver = "save" | "share";

interface ExportedFile {
	blob: Blob;
	name: string;
	/** 文档转换时没能内嵌的图片数 */
	missing?: number;
}

async function deliverFile(
	title: string,
	f: ExportedFile,
	deliver: Deliver,
): Promise<void> {
	if (deliver === "save") downloadBlob(f.blob, f.name);
	else
		await openShareSheet({
			title,
			files: [{ name: f.name, blob: f.blob }],
		});
}

/** 统一的进度 / 结果 / 失败 toast；`kind` 决定文案前缀（`artifacts.export.*` 或 `artifacts.png.*`）。 */
async function runExport(
	a: Pick<Artifact, "id" | "title">,
	t: TFunction,
	kind: "export" | "png",
	get: () => Promise<ExportedFile>,
	deliver: Deliver,
	retry: () => void,
): Promise<void> {
	const id = `artifact-${kind}:${a.id}`;
	showToast({
		id,
		busy: true,
		text: t(`artifacts.${kind}.running`, { title: a.title }),
	});
	try {
		const f = await get();
		await deliverFile(a.title, f, deliver);
		showToast({
			id,
			text: f.missing
				? t("artifacts.export.doneMissing", {
						title: a.title,
						count: f.missing,
					})
				: t(`artifacts.${kind}.done`, { title: a.title }),
		});
	} catch (e) {
		showToast({
			id,
			tone: "err",
			text: t(`artifacts.${kind}.failed`, {
				title: a.title,
				reason: describeError(e, t),
			}),
			action: { label: t("artifacts.export.retry"), run: retry },
		});
	}
}

/**
 * 导出原始文件（plain artifact）：版本只有一个文件时请求 `format=html`（直接回那个文件），否则 `format=zip`。
 * 文件数取详情（缓存里有就不再请求）。
 */
export function exportRaw(
	qc: QueryClient,
	a: Pick<Artifact, "id" | "title">,
	t: TFunction,
	deliver: Deliver = "save",
): Promise<void> {
	return runExport(
		a,
		t,
		"export",
		async () => {
			const detail = await qc.fetchQuery({
				...artifactDetailQuery(a.id),
				staleTime: 5_000,
			});
			const format = detail.files.length === 1 ? "html" : "zip";
			const { blob, disposition } = await fetchArtifactExport(a.id, format);
			return {
				blob,
				name: dispositionName(disposition) ?? `${a.title}.${format}`,
			};
		},
		deliver,
		() => void exportRaw(qc, a, t, deliver),
	);
}

/** 文档、幻灯片与 Office 类型的导出格式：`md`、`pdf`、`original` 由服务端生成，`docx`、`pptx` 在浏览器里生成。 */
export type TypedExportFormat = "docx" | "md" | "pptx" | "pdf" | "original";

/** 读版本里的一个文件的字节。 */
async function fetchArtifactFile(
	id: string,
	version: number,
	path: string,
): Promise<Uint8Array> {
	const res = await api.GET("/api/v1/artifacts/{id}/file", {
		params: { path: { id }, query: { version, path } },
		parseAs: "arrayBuffer",
	});
	return new Uint8Array(await unwrap(Promise.resolve(res)));
}

/**
 * 导出文档（Word、Markdown）、幻灯片（PowerPoint、PDF）或 Office 文件（原件、PDF）：取卡片上的最新版本，入口与图片都从这个版本读。
 * 图片转不了时用占位代替，完成的 toast 里说明有几张。
 */
export function exportTyped(
	a: Pick<Artifact, "id" | "title" | "version" | "type">,
	format: TypedExportFormat,
	t: TFunction,
	deliver: Deliver = "save",
): Promise<void> {
	return runExport(
		a,
		t,
		"export",
		async () => {
			if (format === "md" || format === "pdf" || format === "original") {
				const { blob, disposition } = await fetchArtifactExport(
					a.id,
					format,
					a.version,
				);
				return {
					blob,
					name:
						dispositionName(disposition) ??
						`${a.title}.${format === "original" && isOfficeType(a.type) ? OFFICE_EXT[a.type] : format}`,
				};
			}
			const readFile = (path: string) =>
				fetchArtifactFile(a.id, a.version, path);
			const entry = new TextDecoder().decode(
				await readFile(format === "docx" ? "document.md" : "slides.json"),
			);
			const out =
				format === "docx"
					? await exportDocx({ title: a.title, markdown: entry, readFile })
					: await exportPptx({ title: a.title, deckText: entry, readFile });
			// 标题里的 / 会被当成目录分隔（同服务端）
			return {
				blob: out.blob,
				name: `${a.title.replaceAll("/", "_")}.${format}`,
				missing: out.missing.length,
			};
		},
		deliver,
		() => void exportTyped(a, format, t, deliver),
	);
}

/** 下载 PNG：控制面以 1280×800 渲染入口页。 */
export function downloadPng(
	a: Pick<Artifact, "id" | "title">,
	t: TFunction,
	deliver: Deliver = "save",
): Promise<void> {
	return runExport(
		a,
		t,
		"png",
		async () => {
			const { blob, disposition } = await fetchArtifactPng(a.id);
			return { blob, name: dispositionName(disposition) ?? `${a.title}.png` };
		},
		deliver,
		() => void downloadPng(a, t, deliver),
	);
}

/** 导出设计画布工程（`format=project`）：可独立构建与部署的 zip。 */
export function exportProject(
	a: Pick<Artifact, "id" | "title" | "version">,
	t: TFunction,
	deliver: Deliver = "save",
): Promise<void> {
	return runExport(
		a,
		t,
		"export",
		async () => {
			const { blob, disposition } = await fetchArtifactExport(
				a.id,
				"project",
				a.version,
			);
			return {
				blob,
				name:
					dispositionName(disposition) ??
					`${a.title.replaceAll("/", "_")}-v${a.version}-project.zip`,
			};
		},
		deliver,
		() => void exportProject(a, t, deliver),
	);
}

export type ExportArtifact = Pick<
	Artifact,
	"id" | "title" | "kind" | "version" | "type"
>;

/**
 * 各导出格式的菜单项（不含画布的样机与部署）：
 * - `formats`：画布 = 工程（设计画布）+ 原始文件；页面 = 原始文件；文档 / 幻灯片 / Office = 各自的格式；
 * - `png`：页面类型的 PNG（其它类型为 null）。
 * 渲染不可用时依赖渲染器的项置灰并给出原因。
 */
export function useExportLeaves(
	a: ExportArtifact,
	opts: { designDelivery?: boolean } = {},
): {
	formats: (deliver: Deliver) => MenuItem[];
	png: (deliver: Deliver) => MenuItem | null;
} {
	const { t } = useTranslation();
	const qc = useQueryClient();
	const caps = useArtifactCapabilities();
	const render = caps.data?.render === true;
	const renderReason = caps.data?.renderReason;
	// 配置了 Office 引擎（M32）时 Office 类型的 PDF 由引擎转换，不依赖渲染器
	const convert = caps.data?.office.convert === true;
	const unavailable = !render
		? { title: renderReason ?? t("artifacts.menu.pngUnavailable") }
		: {};
	const typed = (format: TypedExportFormat, deliver: Deliver) => () =>
		void exportTyped(a, format, t, deliver);

	const formats = (deliver: Deliver): MenuItem[] => {
		const pdf: MenuItem = {
			key: "pdf",
			label: t("artifacts.export.pdf"),
			disabled: !render,
			...unavailable,
			onSelect: typed("pdf", deliver),
		};
		// 引擎转换的 PDF：始终可用
		const enginePdf: MenuItem = {
			key: "pdf",
			label: t("artifacts.export.pdf"),
			onSelect: typed("pdf", deliver),
		};
		const original: MenuItem = {
			key: "original",
			label: t("artifacts.export.original", {
				ext: isOfficeType(a.type) ? OFFICE_EXT[a.type] : "",
			}),
			onSelect: typed("original", deliver),
		};
		const raw: MenuItem = {
			key: "raw",
			icon: deliver === "save" ? "download" : "file",
			label: t("artifacts.export.rawZip"),
			attrs: { "data-menu": "export-raw" },
			onSelect: () => void exportRaw(qc, a, t, deliver),
		};
		switch (a.type) {
			case undefined:
				return a.kind === "canvas" && opts.designDelivery
					? [
							{
								key: "project",
								icon: "package",
								label: t("artifacts.export.project"),
								attrs: { "data-menu": "export-project" },
								onSelect: () => void exportProject(a, t, deliver),
							},
							raw,
						]
					: [raw];
			case "document":
				return [
					{
						key: "docx",
						label: t("artifacts.export.docx"),
						onSelect: typed("docx", deliver),
					},
					{
						key: "md",
						label: t("artifacts.export.md"),
						onSelect: typed("md", deliver),
					},
				];
			case "slides":
				return [
					{
						key: "pptx",
						label: t("artifacts.export.pptx"),
						onSelect: typed("pptx", deliver),
					},
					pdf,
				];
			case "docx":
			case "docm":
			case "pptx":
			case "pptm":
				return [original, convert ? enginePdf : pdf];
			case "xlsx":
			case "xlsm":
				// 表格的 PDF 只能由 Office 引擎转换（M32）
				return [
					original,
					convert
						? enginePdf
						: {
								...pdf,
								disabled: true,
								title: t("artifacts.export.needsEngine"),
							},
				];
			default:
				return [original];
		}
	};

	const png = (deliver: Deliver): MenuItem | null =>
		a.kind === "web"
			? {
					key: "png",
					icon: "image",
					label:
						deliver === "save" ? t("artifacts.menu.png") : t("shareSheet.png"),
					disabled: !render,
					...unavailable,
					onSelect: () => void downloadPng(a, t, deliver),
				}
			: null;

	return { formats, png };
}
