/** 标签：因为什么在等、为什么停下。卡上和电脑页头共用。 */
import type { ReactNode } from "react";
import { Icon, type IconName } from "../ui/icons";
import type { RecoveryView } from "./view";
import "./recovery.css";

export function recoveryIcon(v: RecoveryView): {
	name: IconName;
	weight: "fill" | "bold";
} {
	if (v.ready) return { name: "check", weight: "bold" };
	if (v.group === "stop") return { name: "pause", weight: "fill" };
	return { name: v.group === "wake" ? "restart" : "hourglass", weight: "bold" };
}

export function RecoveryTag({ view }: { view: RecoveryView }): ReactNode {
	return (
		<span className="rc-tag" data-g={view.own ? "own" : view.group}>
			<Icon {...recoveryIcon(view)} size={11} aria-hidden />
			{view.tag}
		</span>
	);
}
