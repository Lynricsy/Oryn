/**
 * URL 的主机部分（带端口）；解析不了时原样返回。
 * 不用 `URL.canParse`：Safari 17 才有，iOS 16.4–16.7 上一调用就让整页报错。
 */
export function urlHost(url: string): string {
	try {
		return new URL(url).host;
	} catch {
		return url;
	}
}
