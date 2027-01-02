/** 没写说明时，这一步叫什么。同一个工具能做几件事的，按动作分开叫；认不出动作就用工具的总称。 */
import { str } from "../util";
import { named, say } from "./say";

/** 按动作的叫法；没有就是 undefined */
export const verbOf = (
	name: string,
	args: Record<string, unknown>,
): string | undefined =>
	named(
		"verb",
		`${name === "puppeteer" ? "browser" : name}.${str(args.op) ?? str(args.action) ?? (name === "set_schedule" ? "set" : "")}`,
	);

const EVERY = { m: "everyMinutes", h: "everyHours", d: "everyDays" } as const;

/** 少见的工具，标题后面露的那一句。空串是「没有更多可说」，undefined 是不认识、交给原来的写法。 */
export function gistArg(
	name: string,
	args: Record<string, unknown>,
): string | undefined {
	const first = (...keys: string[]) => {
		for (const k of keys) {
			const v = str(args[k])?.trim();
			if (v)
				return v
					.replace(/^#+ .*\n+/, "")
					.split("\n")[0]
					?.replace(/\*\*|`/g, "");
		}
		return "";
	};
	switch (name) {
		case "resolve":
		case "reject":
			return first("reason");
		case "goal":
			return first("objective");
		case "yield": {
			const data = args.data as Record<string, unknown> | undefined;
			return first("error") || (str(data?.summary) ?? undefined);
		}
		case "checkpoint":
			return first("goal");
		case "rewind":
			return first("report");
		case "propose":
		case "create_artifact":
			return first("title");
		case "get_stats":
			return named("grouped", str(args.groupBy) ?? "") ?? "";
		case "list_threads":
			return named("threadState", str(args.state) ?? "") ?? "";
		case "set_schedule": {
			const every = str(args.every) ?? "";
			const [, count, unit] = /^(\d+)([mhd])$/.exec(every) ?? [];
			return [
				first("name"),
				unit
					? say(EVERY[unit as keyof typeof EVERY], { count: Number(count) })
					: (str(args.cron) ?? every),
			]
				.filter(Boolean)
				.join(" · ");
		}
		case "list_artifacts":
			return first("query");
		case "terminal": {
			const to = str(args.host) ?? str(args.label) ?? "";
			return first("text") || first("label") || to || "";
		}
		case "sandbox_list":
		case "list_schedules":
		case "list_projects":
		case "list_spaces":
		case "list_runners":
			return "";
		default:
			return undefined;
	}
}
