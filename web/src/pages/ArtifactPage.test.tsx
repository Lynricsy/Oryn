/** 整页查看器在页内切走版本后，再次打开同一地址要重新定位（T48）；返回手势等不是打开，不能改回去。 */
import { act, render, screen } from "@testing-library/react";
import {
	MemoryRouter,
	type NavigateFunction,
	Route,
	Routes,
	useNavigate,
} from "react-router";
import { expect, it, vi } from "vitest";
import type * as ViewerModule from "../components/artifacts/ArtifactViewer";
import { useIntentNavigation } from "../lib/intent";
import { ArtifactPage } from "./ArtifactPage";

vi.mock("../api/artifact-queries", () => ({
	useMarkArtifactOpened: () => ({ mutate: () => {} }),
}));
const seen: (string | undefined)[] = [];
vi.mock("../components/artifacts/ArtifactViewer", () => ({
	ArtifactViewer: ({
		openedKey,
		initialVersion,
	}: ViewerModule.ArtifactViewerProps) => {
		seen.push(openedKey);
		return <output data-testid="v">{initialVersion}</output>;
	},
}));
let go: (url: string) => void;
let browse: NavigateFunction;
function Nav() {
	browse = useNavigate();
	go = useIntentNavigation();
	return null;
}

it("同一地址再次打开给查看器新的标识；POP 不改变它", () => {
	render(
		<MemoryRouter initialEntries={["/artifacts/art_1?v=1"]}>
			<Nav />
			<Routes>
				<Route path="/artifacts/:artifactId" element={<ArtifactPage />} />
			</Routes>
		</MemoryRouter>,
	);
	const first = seen.at(-1);
	act(() => go("/artifacts/art_1?v=1"));
	const second = seen.at(-1);
	expect(second).not.toBe(first);
	expect(screen.getByTestId("v")).toHaveTextContent("1");
	// 页内压一条历史再后退（返回手势的拦截就是这样做的）
	act(() => void browse("/artifacts/art_1?v=1#x"));
	act(() => void browse(-1));
	expect(seen.at(-1)).toBe(second);
});
