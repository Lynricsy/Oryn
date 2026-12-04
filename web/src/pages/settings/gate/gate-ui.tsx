/**
 * 守门人设置页的共用件（M42）：页内编辑器（当前值、整体保存、字段错误）与字段错误的显示。
 * PUT 是整体替换：各分组在当前值（请求进行中取要改成的值）上改自己的字段再提交；字段错误按 message 开头的字段路径
 * 归到对应控件，其它错误显示在发起保存的那一组下方。
 */
import type { ReactNode } from "react";
import type {
	GateDefaults,
	GateFieldError,
	GateSettings,
} from "../../../api/gate-queries";

/** 发起保存的分组：非字段错误显示在它下方。 */
export type GateArea =
	| "mode"
	| "tools"
	| "limits"
	| "about"
	| "allow"
	| "block";

export interface GateEditor {
	/** 当前设置：请求进行中是要改成的值，否则是服务端的值 */
	current: GateSettings;
	defaults: GateDefaults;
	busy: boolean;
	/** 在当前值上改 `patch` 后整体 PUT；成功后调用 `onSuccess`（清掉草稿） */
	save: (
		area: GateArea,
		patch: Partial<GateSettings>,
		onSuccess?: () => void,
	) => void;
	/** 最近一次保存的字段错误（400 且 message 以字段路径开头） */
	fieldError: GateFieldError | null;
	/** 最近一次提交的整份设置：字段错误里的下标指向它 */
	submitted: GateSettings | undefined;
	/** `area` 发起的最近一次保存失败、且不是字段错误时的错误块 */
	areaError: (area: GateArea) => ReactNode;
}

/** 控件下方的字段错误（服务端字段错误或本地校验）。 */
export function FieldMessage({ children }: { children: ReactNode }): ReactNode {
	return (
		<p role="alert" className="m-0 text-err text-xs">
			{children}
		</p>
	);
}
