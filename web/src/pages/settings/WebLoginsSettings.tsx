/** 设置 → 网站登录：让 agent 用主人的账号打开网站的两种办法（浏览器 Profile、1Password）与浏览器的出口代理。 */
import type { ReactNode } from "react";
import BrowserProfilesSettings from "./BrowserProfilesSettings";
import BrowserProxiesGroup from "./BrowserProxiesGroup";
import OnePasswordSettings from "./OnePasswordSettings";

export default function WebLoginsSettings(): ReactNode {
	return (
		<>
			<BrowserProfilesSettings />
			<OnePasswordSettings />
			<BrowserProxiesGroup />
		</>
	);
}
