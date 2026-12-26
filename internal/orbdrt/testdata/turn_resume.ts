// 收尾之后 agent 又被叫起来（顾问插话、后台任务）：同一轮接着记，下一轮不受影响。
import { rmSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { driver } from "./turn_driver.ts";

const [extension, repo] = process.argv.slice(2);
const d = await driver(extension);
const write = (name: string, text = `${name}\n`) => writeFileSync(join(repo, name), text);
const reply = async (id: string) => {
	d.append(id, "assistant");
	await d.emit("agent_end");
};
let n = 0;
/** 被叫起来做一件事再停下。 */
async function wake(run?: () => void) {
	const id = `wake${++n}`;
	d.custom(id, "advisor");
	if (run) await d.tool(`${id}-tool`, run);
	await reply(`${id}-reply`);
}

// 连着动几次：新文件都算进这一轮；两段之间主人写的不算
d.user("again");
await d.tool("t1", () => write("again-1"));
await reply("r1");
await d.emit("session_shutdown"); // 等收拍写完，主人在这之后才动手
write("owner");
await wake(() => write("again-2"));
await wake(() => rmSync(join(repo, "again-1")));
// 只读文件、只说一句话，都不影响下一轮
d.user("read");
await d.tool("t2", () => write("read-1"));
await reply("r2");
await wake(() => {});
await wake();
d.user("next");
await d.tool("t3", () => write("next-1"));
await reply("r3");
// 没有用户消息的技能回合不属于上一轮，也不连累下一轮
d.custom("skill", "skill-prompt");
await d.tool("t4", () => write("skill-1"));
await reply("r4");
d.user("after-skill");
await d.tool("t5", () => write("after-skill-1"));
await reply("r5");
// 又动起来、还没停下时插进来一个技能：技能改的不算这一轮
d.user("steered");
await d.tool("t51", () => write("steered-1"));
await reply("r51");
d.custom("w51", "advisor");
await d.tool("t52", () => write("steered-2"));
d.custom("skill2", "skill-prompt");
await d.tool("t53", () => write("skill-2"));
await reply("r53");
// 清空上下文之后没有新消息就动手：不算清空之前那一轮
d.user("cleared");
await d.tool("t54", () => write("cleared-1"));
await reply("r54");
d.clear("clear");
d.custom("btw", "btw");
await d.tool("t55", () => write("btw-1"));
await reply("r55");
// 停下后退回到更早的一轮再被叫起来：中间那几轮的改动不算它的
d.rewind("r2");
await wake(() => write("read-2"));
// agent 进程重启：说话不影响原来的快照，动手就接着记
d.user("restart");
await d.tool("t6", () => write("restart-1"));
await reply("r6");
await d.emit("session_shutdown");
d.start();
await wake();
await wake(() => write("restart-2"));
// 没等回执就动了手：这一轮说不清，只作废它自己
d.user("late");
await d.tool("t7", () => write("late-1"));
await reply("r7");
await d.emit("session_shutdown");
d.custom("w-late", "advisor");
await d.tool("t8", () => write("late-2"), true);
await reply("r8");
d.user("after-late");
await d.tool("t9", () => write("after-late-1"));
await reply("r9");
// 重开之后被强杀：没有收尾
d.user("killed");
await d.tool("t10", () => write("killed-1"));
await reply("r10");
d.custom("w-killed", "advisor");
await d.tool("t11", () => write("killed-2"));
await d.emit("session_shutdown");
if (process.argv[4] === "revive") {
	d.start();
	await wake(() => write("killed-3"));
	await d.emit("session_shutdown");
}
