/**
 * 会话附属文件的留存（`GET threads/{id}/session-files`）。
 * `localStorage["oryn.mock.sessionFiles"]`：缺省都存好了；填 `saving`、`unreachable`、`outdated`、`disk_full`、`failed` 看各状态。
 */
import type { Schemas } from "../api/client";

export function mockSessionFiles(): Schemas["SessionFiles"] {
	const pending = localStorage.getItem("oryn.mock.sessionFiles");
	return {
		files: 14,
		bytes: 1_834_022,
		...(pending
			? { pending: pending as Schemas["SessionFiles"]["pending"] }
			: {}),
	};
}
