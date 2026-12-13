// Android 冒烟（android-smoke.sh）用的最小 CDP 客户端：在 debug 包 WebView 的远程页面里求值一个表达式，
// 把结果（returnByValue，Promise 会被等待）以 JSON 打印到标准输出。只用 Bun 自带的 fetch 与 WebSocket，不加依赖。
// 用法：bun android-cdp.mjs <本机端口（已 adb forward 到 webview_devtools_remote_<pid>）> <表达式>
// 退出码：0 成功；1 页面里抛错；2 找不到页面或连接失败。

const [port, expression] = process.argv.slice(2);
if (!port || expression === undefined) {
	console.error("用法：bun android-cdp.mjs <端口> <表达式>");
	process.exit(2);
}

const timer = setTimeout(() => {
	console.error("CDP 求值超时（15 秒）");
	process.exit(2);
}, 15_000);

let targets;
try {
	targets = await (await fetch(`http://127.0.0.1:${port}/json/list`)).json();
} catch (e) {
	console.error(`取不到 DevTools 目标：${e}`);
	process.exit(2);
}
// 主窗口只有一个页面；连接页（tauri://）之后才换成远程服务器的 http(s) 页面
const page = targets.find((t) => t.type === "page" && /^https?:/.test(t.url));
if (!page) {
	console.error(`没有 http(s) 页面：${JSON.stringify(targets.map((t) => t.url))}`);
	process.exit(2);
}

// WebView 回报的 webSocketDebuggerUrl 的主机部分随请求头变化，按 forward 的端口自己拼
const ws = new WebSocket(`ws://127.0.0.1:${port}/devtools/page/${page.id}`);
const reply = await new Promise((resolve, reject) => {
	ws.onerror = () => reject(new Error("WebSocket 连接失败"));
	ws.onopen = () =>
		ws.send(
			JSON.stringify({
				id: 1,
				method: "Runtime.evaluate",
				params: { expression, returnByValue: true, awaitPromise: true },
			}),
		);
	ws.onmessage = (m) => {
		const msg = JSON.parse(String(m.data));
		if (msg.id === 1) resolve(msg);
	};
}).catch((e) => {
	console.error(String(e));
	process.exit(2);
});
ws.close();
clearTimeout(timer);

if (reply.error || reply.result?.exceptionDetails) {
	console.error(JSON.stringify(reply.error ?? reply.result.exceptionDetails));
	process.exit(1);
}
process.stdout.write(`${JSON.stringify(reply.result.result.value ?? null)}\n`);
process.exit(0);
