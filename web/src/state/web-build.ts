/**
 * 服务升级后，开着的旧网页知道自己旧了：重连和回到前台时取一次首页，入口脚本的文件名和本页的不一样就是换了版本。
 * 只看网页构建本身，不看服务端版本号：只升级了后端时不打扰；旧服务端也认得。
 */
import { useStore } from "zustand";
import { createStore } from "zustand/vanilla";

interface WebBuild {
	/** 服务端已经换成别的网页构建 */
	stale: boolean;
	/** 提示卡还露着（侧栏看不见时才用） */
	card: boolean;
}

export const webBuildStore = createStore<WebBuild>(() => ({
	stale: false,
	card: false,
}));

export const useWebBuild = <T>(select: (s: WebBuild) => T): T =>
	useStore(webBuildStore, select);

export const dismissBuildCard = (): void =>
	webBuildStore.setState({ card: false });
