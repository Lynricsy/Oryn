// Oryn CLA 签署机器人，由 .github/workflows/cla.yml 经 actions/github-script 调用。
// 安全约束：只经 GitHub API 读取 PR 元数据与评论，绝不检出、构建或执行 PR 代码。
//
// 判定规则：
// - 需要签署的人 = PR 作者 ∪ 各提交关联的 GitHub 作者，去掉白名单与机器人账号。
// - 提交作者邮箱没有关联 GitHub 账号时无法确认身份，检查失败，提示作者修正后评论 recheck。
// - 签署语句内嵌默认分支当前 CLA.md 的 SHA-256：签名只对这份确切文本有效，CLA.md 任何改动都会换出新语句，
//   旧评论（无论是旧摘要还是不带摘要）永远匹配不上新文本，不能被补记成对新文本的同意，贡献者须重新签署。
// - 每次运行都扫描本 PR 的全部评论，把待签署者发出的、摘要与当前文本一致的签署语句补记进签名库；
//   因此即使触发签署的那次运行被并发策略合并掉，后续任何一次运行都会补上。
// - 签名库是 cla-signatures 分支上的 JSON 文件，按 GitHub 用户 id 与 CLA 摘要去重（改名不影响）。
"use strict";

const crypto = require("node:crypto");

const CLA_PATH = "CLA.md";
const SIGN_PREFIX = "I have read the Oryn CLA";
const RECHECK_PHRASE = "recheck";
const STORE_BRANCH = "cla-signatures";
const STORE_PATH = "signatures/cla.json";
// 提交状态的 context 是 `cla/<CLA 摘要前 12 位>`：CLA 换版即换 context，必需检查随规则集切换，
// 旧文本留在 PR 头提交上的绿灯满足不了新的必需检查（换版流程见 scripts/cla-rollover.sh）
const STATUS_PREFIX = "cla";
const COMMENT_MARKER = "<!-- oryn-cla-bot -->";
// 免签账号（小写登录名）：项目所有者本人
const ALLOWLIST = new Set(["lynricsy"]);
// GitHub 列出 PR 提交的接口最多返回 250 个
const MAX_COMMITS = 250;
const WRITE_ATTEMPTS = 3;

/** 归一化评论正文：去首尾空白、合并空白、去句末标点、忽略大小写 */
function normalize(text) {
	return (text ?? "")
		.trim()
		.replace(/\s+/g, " ")
		.replace(/[.。!！]+$/u, "")
		.toLowerCase();
}

function isBot(user) {
	return user.type === "Bot" || user.login.endsWith("[bot]");
}

function needsSignature(user) {
	return !isBot(user) && !ALLOWLIST.has(user.login.toLowerCase());
}

/** 收集需要签署的账号（按 id）与无法关联到 GitHub 账号的提交 */
async function collectContributors(github, owner, repo, pr) {
	const required = new Map();
	const unlinked = [];
	const add = (user) => {
		if (needsSignature(user)) required.set(user.id, user.login);
	};
	add(pr.user);
	const commits = await github.paginate(github.rest.pulls.listCommits, {
		owner,
		repo,
		pull_number: pr.number,
		per_page: 100,
	});
	for (const c of commits) {
		if (c.author) add(c.author);
		else unlinked.push({ sha: c.sha.slice(0, 7), name: c.commit.author?.name ?? "unknown" });
	}
	return { required, unlinked };
}

async function branchExists(github, owner, repo) {
	try {
		await github.rest.repos.getBranch({ owner, repo, branch: STORE_BRANCH });
		return true;
	} catch (err) {
		if (err.status === 404) return false;
		throw err;
	}
}

/** 读签名库；分支或文件不存在时返回空库 */
async function readStore(github, owner, repo) {
	const exists = await branchExists(github, owner, repo);
	if (!exists) return { exists, sha: null, store: { signatures: [] } };
	try {
		const { data } = await github.rest.repos.getContent({ owner, repo, path: STORE_PATH, ref: STORE_BRANCH });
		const store = JSON.parse(Buffer.from(data.content, "base64").toString("utf8"));
		return { exists, sha: data.sha, store };
	} catch (err) {
		if (err.status === 404) return { exists, sha: null, store: { signatures: [] } };
		throw err;
	}
}

/** 写签名库：分支不存在时建一个无父提交的孤立分支，存在时带 sha 乐观锁更新 */
async function writeStore(github, owner, repo, current, store, message) {
	const content = `${JSON.stringify(store, null, 2)}\n`;
	if (current.exists) {
		await github.rest.repos.createOrUpdateFileContents({
			owner,
			repo,
			branch: STORE_BRANCH,
			path: STORE_PATH,
			message,
			content: Buffer.from(content, "utf8").toString("base64"),
			...(current.sha ? { sha: current.sha } : {}),
		});
		return;
	}
	const { data: tree } = await github.rest.git.createTree({
		owner,
		repo,
		tree: [{ path: STORE_PATH, mode: "100644", type: "blob", content }],
	});
	const { data: commit } = await github.rest.git.createCommit({ owner, repo, message, tree: tree.sha, parents: [] });
	await github.rest.git.createRef({ owner, repo, ref: `refs/heads/${STORE_BRANCH}`, sha: commit.sha });
}

/** 并发写入冲突（文件 sha 过期 409、分支已被别的运行创建 422）时重读重试 */
function isWriteConflict(err) {
	return err.status === 409 || err.status === 422;
}

/** 读取默认分支当前提交上的 CLA.md，算出内容摘要、签署语句与指向该不可变修订的链接 */
async function loadCla(github, owner, repo, defaultBranch) {
	const { data: branch } = await github.rest.repos.getBranch({ owner, repo, branch: defaultBranch });
	const commit = branch.commit.sha;
	const { data: doc } = await github.rest.repos.getContent({ owner, repo, path: CLA_PATH, ref: commit });
	const sha256 = crypto.createHash("sha256").update(Buffer.from(doc.content, "base64")).digest("hex");
	return {
		commit,
		sha256,
		phrase: `${SIGN_PREFIX} (sha256:${sha256}) and I hereby sign it`,
		context: `${STATUS_PREFIX}/${sha256.slice(0, 12)}`,
		url: `https://github.com/${owner}/${repo}/blob/${commit}/${CLA_PATH}`,
	};
}

/** 签名库中对当前 CLA 文本有效的已签 id */
function signedFor(store, cla) {
	return new Set(store.signatures.filter((s) => s.cla_sha256 === cla.sha256).map((s) => s.id));
}

/** 把本 PR 评论里待签署者对当前 CLA 文本的签署语句补记进签名库，返回对当前文本有效的已签 id 集合 */
async function recordSignatures(github, owner, repo, pr, required, cla, core) {
	const comments = await github.paginate(github.rest.issues.listComments, {
		owner,
		repo,
		issue_number: pr.number,
		per_page: 100,
	});
	const phrase = normalize(cla.phrase);
	// 每位待签署者取最早的一条与当前摘要一致的签署评论
	const candidates = new Map();
	for (const c of comments) {
		if (!required.has(c.user.id) || normalize(c.body) !== phrase) continue;
		if (!candidates.has(c.user.id)) candidates.set(c.user.id, c);
	}

	for (let attempt = 1; ; attempt++) {
		const current = await readStore(github, owner, repo);
		const signed = signedFor(current.store, cla);
		const fresh = [...candidates.values()].filter((c) => !signed.has(c.user.id));
		if (fresh.length === 0) return signed;

		const store = {
			signatures: [
				...current.store.signatures,
				...fresh.map((c) => ({
					login: c.user.login,
					id: c.user.id,
					signed_at: c.created_at,
					comment_id: c.id,
					comment_url: c.html_url,
					statement: c.body,
					pull_request: pr.number,
					cla_sha256: cla.sha256,
					cla_commit: cla.commit,
				})),
			],
		};
		const who = fresh.map((c) => `@${c.user.login}`).join(", ");
		try {
			await writeStore(
				github,
				owner,
				repo,
				current,
				store,
				`chore(cla): ${who} signed CLA sha256:${cla.sha256.slice(0, 12)} in #${pr.number}`,
			);
			for (const c of fresh) signed.add(c.user.id);
			return signed;
		} catch (err) {
			if (!isWriteConflict(err) || attempt >= WRITE_ATTEMPTS) throw err;
			core.info(`签名库写入冲突（${err.status}），第 ${attempt} 次重试`);
		}
	}
}

function renderComment({ cla, required, signed, unlinked, tooMany }) {
	const lines = [
		COMMENT_MARKER,
		"### Contributor License Agreement / 贡献者许可协议",
		"",
	];
	if (tooMany) {
		lines.push(
			`This pull request has more than ${MAX_COMMITS} commits, so the bot cannot verify every author. Please split or squash it.`,
			`本 PR 超过 ${MAX_COMMITS} 个提交，机器人无法核对全部作者，请拆分或压缩提交。`,
		);
		return lines.join("\n");
	}
	const pending = [...required].filter(([id]) => !signed.has(id));
	if (pending.length === 0 && unlinked.length === 0) {
		lines.push("All contributors have signed the CLA. ✅", "所有贡献者均已签署 CLA。✅");
		return lines.join("\n");
	}
	lines.push(
		`Thank you for your contribution! Before it can be merged, every contributor needs to sign the [Oryn CLA](${cla.url}) (revision \`${cla.commit.slice(0, 12)}\`).`,
		`感谢贡献！合并前，每位贡献者都需要签署 [Oryn CLA](${cla.url})（修订 \`${cla.commit.slice(0, 12)}\`）。`,
		"",
		"To sign, read that revision and post a comment containing exactly the line below. It contains the SHA-256 of the CLA text, so it only accepts that exact text; if the CLA changes, you will be asked to sign again.",
		"阅读该修订后，在本 PR 评论下面这句原文即可签署。语句内含 CLA 文本的 SHA-256，只表示同意这份确切文本；CLA 改动后需要重新签署。",
		"",
		"```text",
		cla.phrase,
		"```",
		"",
	);
	for (const [id, login] of required) lines.push(`- [${signed.has(id) ? "x" : " "}] @${login}`);
	if (unlinked.length > 0) {
		lines.push(
			"",
			"These commits are authored by an email address that is not linked to any GitHub account. Add the email to your GitHub account (or rewrite the commits with a linked email), then comment `recheck`.",
			"下列提交的作者邮箱没有关联 GitHub 账号：请把该邮箱加入你的 GitHub 账号（或改用已关联的邮箱重写提交），然后评论 `recheck`。",
			"",
		);
		for (const u of unlinked) lines.push(`- \`${u.sha}\` ${u.name}`);
	}
	return lines.join("\n");
}

/** 更新机器人自己的那条说明评论；全部签署且之前没发过评论时保持安静 */
async function upsertComment(github, owner, repo, pr, body, ok) {
	const comments = await github.paginate(github.rest.issues.listComments, {
		owner,
		repo,
		issue_number: pr.number,
		per_page: 100,
	});
	const mine = comments.find((c) => isBot(c.user) && c.body?.includes(COMMENT_MARKER));
	if (mine) {
		if (mine.body !== body) await github.rest.issues.updateComment({ owner, repo, comment_id: mine.id, body });
		return;
	}
	if (!ok) await github.rest.issues.createComment({ owner, repo, issue_number: pr.number, body });
}

/** 状态 context 是否属于 CLA 检查（含最初部署用过的固定 context `cla`） */
function isClaContext(context) {
	return context === STATUS_PREFIX || context.startsWith(`${STATUS_PREFIX}/`);
}

/** 把头提交上旧 CLA 文本留下的通过状态改判为失败：即使规则集还没切到新 context，旧绿灯也不再放行 */
async function supersedeStale(github, owner, repo, sha, cla) {
	const statuses = await github.paginate(github.rest.repos.listCommitStatusesForRef, {
		owner,
		repo,
		ref: sha,
		per_page: 100,
	});
	// 接口按时间倒序返回，每个 context 第一次出现的就是它的当前状态
	const latest = new Map();
	for (const s of statuses) if (!latest.has(s.context)) latest.set(s.context, s);
	for (const [context, s] of latest) {
		if (!isClaContext(context) || context === cla.context || s.state !== "success") continue;
		await github.rest.repos.createCommitStatus({
			owner,
			repo,
			sha,
			state: "failure",
			context,
			description: "Superseded: the CLA text has changed",
			target_url: cla.url,
		});
	}
}

/** 核对一个 PR：补记签名、写当前 CLA 的状态、作废旧 CLA 的绿灯、更新说明评论 */
async function checkPr(github, owner, repo, pr, cla, core) {
	const tooMany = pr.commits > MAX_COMMITS;
	let required = new Map();
	let unlinked = [];
	let signed = new Set();
	if (!tooMany) {
		({ required, unlinked } = await collectContributors(github, owner, repo, pr));
		if (required.size > 0) signed = await recordSignatures(github, owner, repo, pr, required, cla, core);
	}

	const pending = [...required.keys()].filter((id) => !signed.has(id));
	const ok = !tooMany && pending.length === 0 && unlinked.length === 0;
	const description = tooMany
		? `More than ${MAX_COMMITS} commits; cannot verify authors`
		: ok
			? "All contributors have signed the CLA"
			: [
					pending.length > 0 ? `${pending.length} contributor(s) need to sign the CLA` : null,
					unlinked.length > 0 ? `${unlinked.length} commit(s) without a linked GitHub account` : null,
				]
					.filter(Boolean)
					.join("; ");

	await github.rest.repos.createCommitStatus({
		owner,
		repo,
		sha: pr.head.sha,
		state: ok ? "success" : "failure",
		context: cla.context,
		description,
		target_url: cla.url,
	});
	await supersedeStale(github, owner, repo, pr.head.sha, cla);
	await upsertComment(github, owner, repo, pr, renderComment({ cla, required, signed, unlinked, tooMany }), ok);
	core.info(`#${pr.number} CLA 检查：${ok ? "通过" : "未通过"}（${description}）`);
}

module.exports = async function run({ github, context, core }) {
	const { owner, repo } = context.repo;
	const cla = () => loadCla(github, owner, repo, context.payload.repository.default_branch);

	// CLA.md 在默认分支上变更（或手动触发）：按新文本重查全部开放 PR
	if (context.eventName === "push" || context.eventName === "workflow_dispatch") {
		const current = await cla();
		core.info(`当前 CLA 摘要 ${current.sha256}，状态 context ${current.context}`);
		const open = await github.paginate(github.rest.pulls.list, { owner, repo, state: "open", per_page: 100 });
		const failed = [];
		for (const { number } of open) {
			try {
				const { data: pr } = await github.rest.pulls.get({ owner, repo, pull_number: number });
				await checkPr(github, owner, repo, pr, current, core);
			} catch (err) {
				failed.push(number);
				core.error(`#${number} 重查失败：${err.message}`);
			}
		}
		if (failed.length > 0) core.setFailed(`以下 PR 重查失败：${failed.map((n) => `#${n}`).join(", ")}`);
		return;
	}

	let number;
	if (context.eventName === "pull_request_target") {
		number = context.payload.pull_request.number;
	} else if (context.eventName === "issue_comment") {
		const { issue, comment } = context.payload;
		const text = normalize(comment.body);
		// 任何摘要的签署语句都触发一次检查；摘要不符的语句不计入签名，机器人会回复当前应签的语句
		if (!issue.pull_request || (!text.startsWith(normalize(SIGN_PREFIX)) && text !== RECHECK_PHRASE)) {
			core.info("与 CLA 无关的评论，跳过");
			return;
		}
		number = issue.number;
	} else {
		core.info(`不处理的事件 ${context.eventName}`);
		return;
	}

	const { data: pr } = await github.rest.pulls.get({ owner, repo, pull_number: number });
	await checkPr(github, owner, repo, pr, await cla(), core);
};
