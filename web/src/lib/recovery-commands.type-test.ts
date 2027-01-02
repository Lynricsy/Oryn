import type { OmpCommandType } from "../omp/types";
import type commands from "./recovery-commands.json";

// Go 的 TestRecoveryCommands 用同一张表逐个验证接管、停止和保留。
// 升级 Core 漏分一项或删掉命令后忘记清理时，类型检查直接报出名字。
type NoExtra<T extends never> = T;
export type MissingRecoveryCommand = NoExtra<
	Exclude<OmpCommandType, keyof typeof commands>
>;
export type ObsoleteRecoveryCommand = NoExtra<
	Exclude<keyof typeof commands, OmpCommandType>
>;
