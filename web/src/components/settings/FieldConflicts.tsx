/** 表单里同一字段在别处也改过：逐个列出别处的内容，由主人选用哪一份（`lib/field-edits.ts`）。选完之前表单不能保存。 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import type { FieldEdits } from "../../lib/field-edits";
import { Callout } from "../ui/data";
import { Button } from "../ui/primitives";

export function FieldConflicts<T extends object>({
	form,
	label,
	show,
}: {
	form: Pick<FieldEdits<T>, "conflicts" | "server" | "takeTheirs" | "keepMine">;
	label: (k: keyof T) => string;
	/** 不能直接显示的值（id、数组）换成给人看的文字；undefined = 按原样 */
	show?: (k: keyof T, v: T[keyof T]) => ReactNode;
}): ReactNode {
	const { t } = useTranslation();
	const text = (k: keyof T): ReactNode => {
		const v = form.server[k];
		const shown = show?.(k, v);
		if (shown !== undefined) return shown;
		if (typeof v === "boolean")
			return t(v ? "fieldConflict.on" : "fieldConflict.off");
		return v === undefined || v === null ? "" : String(v);
	};
	return (
		<div data-testid="field-conflicts" className="flex flex-col gap-2">
			{form.conflicts.map((k) => (
				<Callout
					key={String(k)}
					tone="warn"
					role="alert"
					title={t("fieldConflict.title", { label: label(k) })}
				>
					<div className="flex flex-col gap-1.5 text-fg">
						<span className="text-muted">{t("fieldConflict.theirs")}</span>
						<pre className="m-0 max-h-40 overflow-auto whitespace-pre-wrap rounded-md bg-inset px-2.5 py-2 font-mono text-2xs [overflow-wrap:anywhere]">
							{text(k) || t("fieldConflict.empty")}
						</pre>
						<div className="flex flex-wrap gap-1.5">
							<Button size="sm" onClick={() => form.keepMine(k)}>
								{t("fieldConflict.keepMine")}
							</Button>
							<Button
								size="sm"
								variant="ghost"
								onClick={() => form.takeTheirs(k)}
							>
								{t("fieldConflict.takeTheirs")}
							</Button>
						</div>
					</div>
				</Callout>
			))}
		</div>
	);
}
