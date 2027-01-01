/**
 * box 线程停机时代替「唤醒」的入口（M23 步骤 7.5）：box 的启停只由 Boxes 页决定，线程页不唤醒它。
 * 不知道是哪台（列表还没读到、读失败、box 已经不在）时去 Boxes 页，不让人没处可点。
 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import type { Schemas } from "../../api/client";
import { Icon } from "../ui/icons";
import { buttonClass } from "../ui/primitives";

export function BoxStartLink({
	box,
	accent,
}: {
	box: Pick<Schemas["Box"], "id" | "desired"> | undefined;
	/** 压在深色画面上、是那里唯一的动作时，和「唤醒」同样显眼 */
	accent?: boolean;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<Link
			to={box ? `/boxes/${box.id}` : "/boxes"}
			data-testid="box-start-link"
			className={
				accent
					? buttonClass("accent")
					: "inline-flex h-7 items-center gap-1 rounded-md px-2.5 font-medium text-fg text-xs shadow-xs ring-1 ring-border transition-colors duration-150 hover:bg-hover"
			}
		>
			<Icon name="hardDrives" size={13} />
			{/* 没被停下的（启动失败、还没停稳）在那里没有「启动」可点 */}
			{t(
				!box
					? "boxes.goPage"
					: box.desired === "stopped"
						? "boxes.startOnPage"
						: "boxes.openBox",
			)}
		</Link>
	);
}
