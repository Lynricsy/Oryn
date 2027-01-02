/**
 * 服务升级后，开着的旧网页知道自己旧了：重连、回到前台、分块加载失败时取一次首页，里面引用的构建产物本页没有，就是换了一份。
 * 只看网页构建，不看服务端版本号：只升级了后端时不打扰；旧服务端也认得。
 *
 * - 取不到、状态不对、被转走、不是我们的页面（登录页、代理错误页）：都不算，过一会儿再看，连着几次就等下一个时机。
 * - 换没换要连着两次取到一样的才算：升级到一半，新旧来回时不闪。换回本页这一份也一样。
 * - 几个时机合在一起限频，不在前台不取。
 */
import { useStore } from "zustand";
import { createStore } from "zustand/vanilla";
import { host } from "../lib/host";

/** 两次去取至少隔这么久 */
export const CHECK_GAP_MS = 60_000;
/** 第一次看到不一样之后，过这么久再取一次核对 */
export const CONFIRM_MS = 10_000;
const TIMEOUT_MS = 10_000;
const RETRIES = 3;
const SEEN_KEY = "oryn.web-build.seen";

interface WebBuild {
	/** 服务端现在给的是另一份网页（它引用的构建产物）；和本页一样时为 null */
	served: string | null;
	/** 提示卡露着 */
	card: boolean;
}

export const webBuildStore = createStore<WebBuild>(() => ({
	served: null,
	card: false,
}));

export const useWebBuild = <T>(select: (s: WebBuild) => T): T =>
	useStore(webBuildStore, select);

export const dismissBuildCard = (): void =>
	webBuildStore.setState({ card: false });

/** 页面引用的构建产物（名字里带内容哈希）；开发服务器上是源文件。 */
function assetsOf(doc: Document): string[] {
	return [...doc.querySelectorAll("script[src], link[href]")]
		.map((el) => el.getAttribute("src") ?? el.getAttribute("href") ?? "")
		.filter((url) => /^\/(?:assets|src)\//.test(url));
}

/** 取到的是不是我们的首页：有挂载点，也有入口脚本。 */
async function fetchServed(): Promise<string[] | null> {
	try {
		const res = await fetch("/", {
			cache: "no-store",
			credentials: "same-origin",
			signal: AbortSignal.timeout(TIMEOUT_MS),
		});
		if (!res.ok || res.redirected) return null;
		if (!res.headers.get("content-type")?.includes("text/html")) return null;
		const doc = new DOMParser().parseFromString(await res.text(), "text/html");
		const entry = doc.querySelector('script[type="module"][src]');
		const assets = assetsOf(doc);
		return doc.getElementById("root") && entry && assets.length > 0
			? assets
			: null;
	} catch {
		return null;
	}
}

function seenBefore(build: string): boolean {
	try {
		const seen: unknown = JSON.parse(sessionStorage.getItem(SEEN_KEY) ?? "[]");
		const list = Array.isArray(seen) ? seen : [];
		if (list.includes(build)) return true;
		sessionStorage.setItem(
			SEEN_KEY,
			JSON.stringify([...list, build].slice(-8)),
		);
	} catch {
		// 存不了就只在这一页里算
	}
	return false;
}

/**
 * 开始留意，返回停止函数。`rowInView`：侧栏里那一行看得见（看得见就不另出卡片）。
 * `onReconnected`：实时连接断了又连上。
 */
export function watchWebBuild({
	onReconnected,
	rowInView,
}: {
	onReconnected: (cb: () => void) => () => void;
	rowInView: () => boolean;
}): () => void {
	// 本页原来的引用一直在，之后按需加载的只会更多：取到的全在里面就是同一份
	const own = () => new Set(assetsOf(document));
	const shown = new Set<string>();
	let timer: ReturnType<typeof setTimeout> | undefined;
	let busy = false;
	let stopped = false;
	/** 上次去取的时刻 */
	let last = Number.NEGATIVE_INFINITY;
	/** 有时机来过、还没去取 */
	let wanted = false;
	let failures = 0;
	/** 等着核对的结果：另一份网页，或 null（又和本页一样） */
	let candidate: { build: string | null } | null = null;

	const settle = (build: string | null) => {
		candidate = null;
		const first =
			build !== null && !shown.has(build) && !seenBefore(build) && !rowInView();
		if (build !== null) shown.add(build);
		webBuildStore.setState({ served: build, card: first });
	};
	const run = async () => {
		clearTimeout(timer);
		timer = undefined;
		if (busy || stopped) return;
		if (!host.isForeground()) {
			wanted = true;
			return;
		}
		busy = true;
		wanted = false;
		last = Date.now();
		const assets = await fetchServed();
		busy = false;
		if (stopped) return;
		if (!assets) {
			failures += 1;
			if (failures < RETRIES) timer = setTimeout(run, CHECK_GAP_MS);
			return;
		}
		failures = 0;
		const mine = own();
		const build = assets.every((url) => mine.has(url))
			? null
			: assets.join(" ");
		if (build === webBuildStore.getState().served) candidate = null;
		else if (candidate && candidate.build === build) settle(build);
		else {
			candidate = { build };
			timer = setTimeout(run, CONFIRM_MS);
		}
		if (wanted) ask();
	};
	const ask = () => {
		wanted = true;
		if (timer !== undefined || busy || !host.isForeground()) return;
		failures = 0;
		const wait = last + CHECK_GAP_MS - Date.now();
		if (wait <= 0) void run();
		else timer = setTimeout(run, wait);
	};
	const offReconnected = onReconnected(ask);
	const offForeground = host.onForegroundChange(() => {
		if (host.isForeground()) ask();
	});
	window.addEventListener("vite:preloadError", ask);
	return () => {
		stopped = true;
		clearTimeout(timer);
		offReconnected();
		offForeground();
		window.removeEventListener("vite:preloadError", ask);
	};
}
