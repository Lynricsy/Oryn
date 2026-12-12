/**
 * `/intake`：PWA 分享目标的中转页（M52 计划 4.3），在 AppShell 之内（未登录先去登录，回跳时带着查询串回来）。
 * - `?pwa=<id>`：从 Cache Storage 取回 Service Worker 存下的分享，构造浏览器版 `IntakeSource` 交给落点选择页，
 *   然后替换到首页（选择页浮在首页上；取消就留在首页）。
 * - `?lost=1`（SW 没接住，服务端兜底的 303）或取不回内容：提示回到原来的 App 再分享一次。
 */
import { type ReactNode, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { useNavigate, useSearchParams } from "react-router";
import { EmptyState, Spinner } from "../components/ui/primitives";
import { browserIntakeSource } from "../lib/intake";
import { pwaShareText, takePwaIntake } from "../lib/pwa-intake";
import { shareIntakeStore } from "../state/share-intake";

export function IntakePage(): ReactNode {
	const { t } = useTranslation();
	const navigate = useNavigate();
	const [params] = useSearchParams();
	const id = params.get("pwa");
	const [lost, setLost] = useState(!id);

	useEffect(() => {
		if (!id) {
			setLost(true);
			return;
		}
		setLost(false);
		let alive = true;
		void takePwaIntake(id).then(
			(share) => {
				if (!share) {
					if (alive) setLost(true);
					return;
				}
				// 取回即已从 Cache Storage 删掉：页面已离开也照样交给选择页，免得内容丢失
				shareIntakeStore.getState().set(
					browserIntakeSource({
						source: "share",
						text: pwaShareText(share),
						files: share.files,
						rejected: share.dropped.map((name) => ({
							name,
							reason: "too_many",
						})),
					}),
				);
				if (alive) navigate("/", { replace: true });
			},
			() => {
				if (alive) setLost(true);
			},
		);
		return () => {
			alive = false;
		};
	}, [id, navigate]);

	return (
		<div
			data-testid="intake-page"
			className="flex flex-1 items-center justify-center"
		>
			{lost ? (
				<EmptyState icon="alert" title={t("intake.lostTitle")}>
					{t("intake.lostBody")}
				</EmptyState>
			) : (
				<Spinner size={20} />
			)}
		</div>
	);
}
