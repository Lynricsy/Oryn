/**
 * 删掉整个工作区或仓库时，Core 在审批里加的那一句（oryn-core `tools/workspace-deletion.ts`，中英文各一种）→ 删哪几个目录、在哪台机器。
 * 认不出的写法保留原句。
 */
export type DeletionMachine =
	| { is: "runner"; name: string }
	| { is: "shared" }
	| { is: "own"; name: string }
	| { is: "self" }
	| { is: "other"; name: string };

export interface WorkspaceDeletion {
	/** 原句；认不出写法时照它显示 */
	text: string;
	dirs: string[];
	machine?: DeletionMachine;
	/** 没能确认是不是仓库 */
	unsure: boolean;
}

const LIST = '"(?:[^"\\\\]|\\\\.)*"(?:, "(?:[^"\\\\]|\\\\.)*")*';
const ZH = new RegExp(
	`^要删除(.+?)上的 (${LIST}) 吗？Oryn 没有备份。(没能确认这是不是仓库。)?$`,
);
const EN = new RegExp(
	`^Delete (${LIST}) on (.+)\\? Oryn has no backup\\.( Could not verify whether this is a repository\\.)?$`,
);

function machineOf(name: string): DeletionMachine {
	if (name === "共享电脑" || name === "the shared computer")
		return { is: "shared" };
	if (name === "当前助手的电脑" || name === "this assistant’s computer")
		return { is: "self" };
	const runner = /^Runner(?:（(.*)）| \((.*)\))$/.exec(name);
	if (runner) return { is: "runner", name: runner[1] ?? runner[2] ?? "" };
	const own = /^(?:独立电脑（(.*)）|computer (.*))$/.exec(name);
	if (own) return { is: "own", name: own[1] ?? own[2] ?? "" };
	return { is: "other", name };
}

function dirsOf(list: string): string[] | null {
	try {
		return JSON.parse(`[${list}]`) as string[];
	} catch {
		return null;
	}
}

export function parseWorkspaceDeletion(text: string): WorkspaceDeletion {
	const zh = ZH.exec(text);
	const en = zh ? null : EN.exec(text);
	const [machine, list, unsure] = zh
		? [zh[1], zh[2], zh[3]]
		: [en?.[2], en?.[1], en?.[3]];
	const dirs = list ? dirsOf(list) : null;
	return machine && dirs
		? { text, dirs, machine: machineOf(machine), unsure: unsure !== undefined }
		: { text, dirs: [], unsure: false };
}
