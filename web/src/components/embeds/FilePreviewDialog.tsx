/** 回复里普通文件的预览：按文件类型显示（与文件面板同一个查看器，只读），另有下载。 */
import { type ReactNode, useMemo } from "react";
import { useTranslation } from "react-i18next";
import { storedFileSource } from "../../lib/stored-file-source";
import { FileViewer } from "../files/FileViewer";
import { Icon } from "../ui/icons";
import { Dialog } from "../ui/primitives";
import { CARD_ACTION } from "./RefParts";

export default function FilePreviewDialog({
	name,
	size,
	url,
	onClose,
}: {
	name: string;
	size: number;
	url: string;
	onClose(): void;
}): ReactNode {
	const { t } = useTranslation();
	const source = useMemo(
		() => storedFileSource({ id: `embed:${url}`, name, size, url }),
		[name, size, url],
	);
	return (
		<Dialog
			open
			size="xl"
			title={name}
			onClose={onClose}
			footer={
				<a className={CARD_ACTION} href={url} download={name}>
					<Icon name="download" size={13} />
					{t("embed.download")}
				</a>
			}
		>
			<div className="-mx-(--dialog-x) h-[65dvh] border-border border-y">
				<FileViewer source={source} path={name} readOnly />
			</div>
		</Dialog>
	);
}
