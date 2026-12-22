/**
 * 整页的 artifact 查看器（`/artifacts/:artifactId`，计划 M14 2.3、2.6）：进入时记一次「打开过」；
 * 带 `?history=1` 时直接打开版本历史（卡片菜单的「版本历史」）；带 `?v=N` 时先看那个历史版本。
 * 返回：站内有上一页就后退，否则（直接打开的链接）回首页。
 */
import { type ReactNode, useEffect, useState } from "react";
import {
	Navigate,
	useLocation,
	useNavigate,
	useParams,
	useSearchParams,
} from "react-router";
import { useMarkArtifactOpened } from "../api/artifact-queries";
import { ArtifactViewer } from "../components/artifacts/ArtifactViewer";
import { Sheet } from "../components/ui/data";
import { useIntentKey } from "../lib/intent";
import { useBreakpoint } from "../lib/viewport";

export function ArtifactPage(): ReactNode {
	const { artifactId } = useParams();
	if (!artifactId) return <Navigate to="/" replace />;
	return <ArtifactScreen key={artifactId} artifactId={artifactId} />;
}

function ArtifactScreen({ artifactId }: { artifactId: string }): ReactNode {
	const bp = useBreakpoint();
	const navigate = useNavigate();
	const location = useLocation();
	const [sp] = useSearchParams();
	// 记住最近一次显式打开：返回手势等 POP 会让意图 key 变回空，不能当成又打开了一次
	const intentKey = useIntentKey();
	const [openedKey, setOpenedKey] = useState(intentKey);
	if (intentKey && intentKey !== openedKey) setOpenedKey(intentKey);
	const { mutate: markOpened } = useMarkArtifactOpened();
	useEffect(() => {
		markOpened(artifactId);
	}, [artifactId, markOpened]);
	// 首个历史条目的 key 是 "default"：没有站内上一页
	const canGoBack = location.key !== "default";
	const version = Number(sp.get("v")) || undefined;
	return (
		<Sheet inset={bp === "expanded"} className="flex h-full min-h-0 flex-col">
			<ArtifactViewer
				// 换一个指定版本就重建，重新钉到那个版本
				key={version ?? "latest"}
				artifactId={artifactId}
				variant="page"
				initialHistory={sp.get("history") === "1"}
				initialVersion={version}
				openedKey={openedKey}
				onBack={() => (canGoBack ? navigate(-1) : navigate("/"))}
			/>
		</Sheet>
	);
}
