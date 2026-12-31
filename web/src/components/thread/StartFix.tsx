/**
 * 没启动起来时给哪个按钮，只在这里决定：输入框上方的横幅、信息栏的红卡、Space 栏的失败卡都用它。
 * - 工作区备份没恢复成（或还没恢复）：走恢复接口，线程马上显示「恢复中」；
 * - box：启停只由 Boxes 页决定，去它自己的页面；它已经就绪、只是 agent 没起来的照旧重试；
 * - 机器不见了：唤醒一定被拒绝，重新查找一次；
 * - 其余重试。orb 就绪时唤醒会直接重新启动 agent（例如 runner 改了服务目录之后）。
 */
import { useMutation } from "@tanstack/react-query";
import type { ComponentProps, ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { useBoxOfOrb } from "../../api/box-queries";
import type { Orb, Thread } from "../../api/client";
import {
	restoreThreadWorkspace,
	resumeOrb,
	wakeThread,
} from "../../state/actions";
import { BoxStartLink } from "../boxes/BoxStartLink";
import { Button, ErrorText } from "../ui/primitives";

export function StartFix({
	threadId,
	workspace,
	orb,
	...look
}: {
	threadId: string;
	workspace?: Thread["workspace"];
	orb: Pick<Orb, "id" | "state" | "box" | "missing"> | undefined;
} & Pick<
	ComponentProps<typeof Button>,
	"size" | "variant" | "icon"
>): ReactNode {
	const { t } = useTranslation();
	const inBox = !workspace && orb?.box === true && orb.state !== "ready";
	const box = useBoxOfOrb(inBox ? orb.id : undefined);
	const lost = !workspace && orb?.missing ? orb : undefined;
	const fix = useMutation({
		mutationFn: async () => {
			if (workspace) await restoreThreadWorkspace(threadId);
			else if (lost) await resumeOrb(lost.id);
			else await wakeThread(threadId);
		},
	});
	if (inBox) return <BoxStartLink box={box} />;
	const label =
		workspace?.state === "saved"
			? "envBanner.restoreNow"
			: lost?.missing?.kind === "lost"
				? "envBanner.lookAgain"
				: "env.retry";
	return (
		<>
			<Button
				{...look}
				busy={fix.isPending || workspace?.state === "restoring"}
				onClick={() => fix.mutate()}
			>
				{t(label)}
			</Button>
			{/* 放在能折行的按钮排里：出错原因单独占一行 */}
			<div className="order-last basis-full empty:hidden">
				<ErrorText error={fix.error} />
			</div>
		</>
	);
}
