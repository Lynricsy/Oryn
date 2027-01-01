/** Artifact 的操作在手机上的面板：抬头是缩略图、标题和版本。 */
import type { TFunction } from "i18next";
import { type ReactNode, useState } from "react";
import { artifactThumbnailUrl } from "../../api/artifact-queries";
import { kindIcon, kindLabelKey } from "../../lib/artifacts/kinds";
import { formatRelative } from "../../lib/format";
import { Icon } from "../ui/icons";
import type { PanelSpec } from "../ui/menu-panel";
import type { ArtifactCardData } from "./ArtifactCard";

function Thumb({ artifact: a }: { artifact: ArtifactCardData }): ReactNode {
	const [failed, setFailed] = useState(false);
	return (
		<span data-plain="" className="relative overflow-hidden">
			<Icon name={kindIcon(a.kind)} size={20} />
			{!failed && (
				<img
					src={artifactThumbnailUrl(a.id, a.version)}
					alt=""
					className="absolute inset-0 h-full w-full object-cover object-top"
					onError={() => setFailed(true)}
				/>
			)}
		</span>
	);
}

export function artifactPanel(a: ArtifactCardData, t: TFunction): PanelSpec {
	return {
		title: a.title,
		sub: (
			<span className="truncate">
				{[
					t(kindLabelKey(a.kind)),
					t("artifacts.viewer.version", { n: a.version }),
					...(a.updatedAt === undefined ? [] : [formatRelative(a.updatedAt)]),
				].join(" · ")}
			</span>
		),
		picture: <Thumb artifact={a} />,
		tiles: ["share", "export", "rename", "history"],
		groups: [
			["open", "page", "browser", "reload"],
			["systemShare", "png", "upload"],
			["thread"],
		],
	};
}
