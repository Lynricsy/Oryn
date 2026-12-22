/**
 * 电子表格：xlsx / xlsm 缺省用 artifact 查看器同一套 XlsxView（`@silurus/ooxml` 的网格，带格式、合并单元格与图表），
 * 可切到「数据表」（SheetJS 的纯文本网格，可排序、筛选、选取）；其余格式（xlsb / xls / xltx / ods / fods / numbers）
 * 只有数据表。
 */
import { lazy, type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import { officeTypeOfName } from "../../../lib/artifacts/office/formats";
import { XlsxView } from "../../../lib/artifacts/office/XlsxView";
import { tabClass } from "../../ui/primitives";
import { OfficePreview } from "./OfficePreview";
import type { BlobPreviewProps } from "./types";

const SheetJsPreview = lazy(() => import("./SheetJsPreview"));

export default function SheetPreview({
	blob,
	name,
	path,
}: BlobPreviewProps & { path: string }): ReactNode {
	const { t } = useTranslation();
	const [data, setData] = useState(false);
	const type = officeTypeOfName(name);
	if (type !== "xlsx" && type !== "xlsm")
		return <SheetJsPreview blob={blob} name={name} path={path} />;
	return (
		<div className="flex h-full min-h-0 flex-col">
			<div className="flex shrink-0 gap-0.5 border-border border-b px-2 py-1">
				{[false, true].map((v) => (
					<button
						key={String(v)}
						type="button"
						aria-pressed={data === v}
						className={`${tabClass(data === v)} ${data === v ? "bg-hover" : ""}`}
						onClick={() => setData(v)}
					>
						{t(
							v
								? "files.preview.table.viewData"
								: "files.preview.table.viewLayout",
						)}
					</button>
				))}
			</div>
			<div className="min-h-0 flex-1">
				{data ? (
					<SheetJsPreview blob={blob} name={name} path={path} />
				) : (
					<OfficePreview blob={blob} View={XlsxView} />
				)}
			</div>
		</div>
	);
}
