/**
 * 「在 App 中打开」（M52 计划 5.2）：网页（登录页、浏览器里的线程页）给出深链接 `oryn://go?path=<百分号编码的站内路径>`，
 * 装了 Oryn 的设备由壳按 `valid_app_path` 校验后打开这条站内路径（落在它已配对的服务器上）。
 * 只在浏览器里显示：已经在壳里时没有意义。没装 App 时系统不认这个 scheme，点了什么也不发生。
 */

/** 站内路径（`/` 开头、不是 `//` 开头、不含反斜杠与控制字符，规则同壳的 `valid_app_path`）；不合规时退回 `/`。 */
export function appPath(path: string): string {
	return path.startsWith("/") &&
		!path.startsWith("//") &&
		path.length <= 2048 &&
		// biome-ignore lint/suspicious/noControlCharactersInRegex: 与壳的校验一致，拒收控制字符
		!/[\\\u0000-\u001f\u007f]/.test(path)
		? path
		: "/";
}

/** 打开某条站内路径的深链接。 */
export function openInAppUrl(path: string): string {
	return `oryn://go?path=${encodeURIComponent(appPath(path))}`;
}
