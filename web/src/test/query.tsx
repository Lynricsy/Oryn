import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactNode } from "react";

/** 测试用的 React Query 包装（给 render 的 `wrapper`）：每次一个新的 QueryClient，查询不重试。 */
export function queryWrapper(): (props: { children: ReactNode }) => ReactNode {
	const client = new QueryClient({
		defaultOptions: { queries: { retry: false } },
	});
	return ({ children }) => (
		<QueryClientProvider client={client}>{children}</QueryClientProvider>
	);
}
