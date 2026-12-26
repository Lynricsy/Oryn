// 首个工具一获放行就同步写两个仓库。
import { execFileSync } from "node:child_process";
import { driver } from "./turn_driver.ts";

const [extension, repo, linked] = process.argv.slice(2);
const { append, emit, user, tool } = await driver(extension);
const bash = (id: string, late = false) =>
	tool(
		id,
		() =>
			void execFileSync("bash", [
				"-ec",
				'printf "%s\\n" "$1" > "$2/a.txt"; printf "%s\\n" "$1" > "$3/a.txt"',
				"bash",
				id,
				repo,
				linked,
			]),
		late,
	);

user("first");
user("continued");
await bash("one");
// agent_end 是通知，不等待，下一回合必须仍然等前一轮收拍。
void emit("agent_end");
user("second");
await bash("two");
await emit("agent_end", { willContinue: true });
user("steer");
await bash("three");
await emit("agent_end");
user("overrun");
await bash("before-late");
await emit("agent_end");
// 上轮收拍还在进行，本轮起拍也已排队。阻止事件循环处理回执，强行执行 bash，两个边界都必须失效。
await emit("message_end", { message: append("late", "user") });
await bash("four", true);
await emit("agent_end");
user("text");
append("answer", "assistant");
await emit("agent_end");
await emit("session_shutdown");
