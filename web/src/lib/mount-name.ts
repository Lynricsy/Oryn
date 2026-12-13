/**
 * 关联仓库的挂载名规则（M53），与服务端 `internal/links/mountname` 逐条一致：添加关联时预览缺省挂载名、
 * 提交前校验输入；以服务端返回为准。
 */

/** 挂载名的最大长度。 */
export const MOUNT_NAME_MAX = 40;

const MOUNT_NAME_RE = /^[a-z0-9][a-z0-9._-]{0,39}$/;

/** 是否是合法挂载名：`^[a-z0-9][a-z0-9._-]{0,39}$`。 */
export const validMountName = (s: string): boolean => MOUNT_NAME_RE.test(s);

/** 挂载名对应的环境变量名：`ORYN_LINKED_` + 大写后把非 `[A-Z0-9]` 的字符换成 `_`。 */
export function mountEnvKey(mount: string): string {
	return `ORYN_LINKED_${mount.toUpperCase().replace(/[^A-Z0-9]/gu, "_")}`;
}

/** 任意文本 → 挂载名：转小写、非法字符换成 -、去掉开头的非字母数字、截到 40 字符；结果为空时为 repo。 */
export function sanitizeMountName(s: string): string {
	const out = [...s.toLowerCase()]
		.map((c) => (/^[a-z0-9._-]$/.test(c) ? c : "-"))
		.join("")
		.replace(/^[^a-z0-9]+/, "")
		.slice(0, MOUNT_NAME_MAX);
	return out || "repo";
}

/** 由仓库地址（https、scp 式 `git@host:owner/repo.git` 等）的最后一段生成挂载名候选。 */
export function mountNameFromRepo(repoURL: string): string {
	const s = repoURL
		.trim()
		.replace(/\/+$/, "")
		.replace(/\.git$/, "");
	const i = Math.max(s.lastIndexOf("/"), s.lastIndexOf(":"));
	return sanitizeMountName(i >= 0 ? s.slice(i + 1) : s);
}

/** 项目的缺省挂载名（未去重）：仓库地址最后一段；托管项目或没有仓库地址时用项目名。 */
export function defaultMountName(p: {
	name: string;
	repoUrl?: string;
	hosted?: boolean;
}): string {
	return p.hosted || !p.repoUrl
		? sanitizeMountName(p.name)
		: mountNameFromRepo(p.repoUrl);
}

/** 挂载名是否被已有的挂载名占用：挂载名相同或环境变量名相同都算。 */
export function mountNameTaken(
	name: string,
	existing: readonly string[],
): boolean {
	const key = mountEnvKey(name);
	return existing.some((n) => n === name || mountEnvKey(n) === key);
}

/** `base` 本身，或与 `existing` 冲突时依次试 `base-2`、`base-3`……；加后缀时截短 `base`，总长不超过 40。 */
export function uniqueMountName(
	base: string,
	existing: readonly string[],
): string {
	if (!mountNameTaken(base, existing)) return base;
	for (let i = 2; ; i++) {
		const suffix = `-${i}`;
		const name = base.slice(0, MOUNT_NAME_MAX - suffix.length) + suffix;
		if (!mountNameTaken(name, existing)) return name;
	}
}
