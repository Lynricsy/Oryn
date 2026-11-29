// Oryn CLA 签署机器人，由 .github/workflows/cla.yml 经 actions/github-script 调用。
// 安全约束：只经 GitHub API 读取 PR 元数据与评论，绝不检出、构建或执行 PR 代码。
//
// 判定规则：
// - 需要签署的人 = PR 作者 ∪ 各提交关联的 GitHub 作者，去掉白名单与机器人账号。
// - 提交作者邮箱没有关联 GitHub 账号时无法确认身份，检查失败，提示作者修正后评论 recheck。
// - 每次运行都扫描本 PR 的全部评论，把待签署者发出的签署语句补记进签名库；
//   因此即使触发签署的那次运行被并发策略合并掉，后续任何一次运行都会补上。
// - 签名库是 cla-signatures 分支上的 JSON 文件，按 GitHub 用户 id 去重（改名不影响）。
"use strict";

const CLA_VERSION = "1";
const CLA_PATH = "CLA.md";
const SIGN_PHRASE = "I have read the Oryn CLA and I hereby sign it";
const RECHECK_PHRASE = "recheck";
const STORE_BRANCH = "cla-signatures";
const STORE_PATH = `signatures/cla-v${CLA_VERSION}.json`;
const STATUS_CONTEXT = "cla";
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
	if (!exists) return { exists, sha: null, store: { cla_version: CLA_VERSION, signatures: [] } };
	try {
		const { data } = await github.rest.repos.getContent({ owner, repo, path: STORE_PATH, ref: STORE_BRANCH });
		const store = JSON.parse(Buffer.from(data.content, "base64").toString("utf8"));
		return { exists, sha: data.sha, store };
	} catch (err) {
		if (err.status === 404) return { exists, sha: null, store: { cla_version: CLA_VERSION, signatures: [] } };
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

/** 把本 PR 评论里待签署者的签署语句补记进签名库，返回最新的已签 id 集合 */
async function recordSignatures(github, owner, repo, pr, required, claBlobSha, core) {
	const comments = await github.paginate(github.rest.issues.listComments, {
		owner,
		repo,
		issue_number: pr.number,
		per_page: 100,
	});
	const phrase = normalize(SIGN_PHRASE);
	// 每位待签署者取最早的一条签署评论
	const candidates = new Map();
	for (const c of comments) {
		if (!required.has(c.user.id) || normalize(c.body) !== phrase) continue;
		if (!candidates.has(c.user.id)) candidates.set(c.user.id, c);
	}

	for (let attempt = 1; ; attempt++) {
		const current = await readStore(github, owner, repo);
		const signed = new Set(current.store.signatures.map((s) => s.id));
		const fresh = [...candidates.values()].filter((c) => !signed.has(c.user.id));
		if (fresh.length === 0) return signed;

		const store = {
			cla_version: CLA_VERSION,
			signatures: [
				...current.store.signatures,
				...fresh.map((c) => ({
					login: c.user.login,
					id: c.user.id,
					signed_at: c.created_at,
					comment_id: c.id,
					comment_url: c.html_url,
					pull_request: pr.number,
					cla_version: CLA_VERSION,
					cla_blob_sha: claBlobSha,
				})),
			],
		};
		const who = fresh.map((c) => `@${c.user.login}`).join(", ");
		try {
			await writeStore(github, owner, repo, current, store, `chore(cla): ${who} signed CLA v${CLA_VERSION} in #${pr.number}`);
			for (const c of fresh) signed.add(c.user.id);
			return signed;
		} catch (err) {
			if (!isWriteConflict(err) || attempt >= WRITE_ATTEMPTS) throw err;
			core.info(`签名库写入冲突（${err.status}），第 ${attempt} 次重试`);
		}
	}
}

function claUrl(owner, repo, defaultBranch) {
	return `https://github.com/${owner}/${repo}/blob/${defaultBranch}/${CLA_PATH}`;
}

function renderComment({ url, required, signed, unlinked, tooMany }) {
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
		`Thank you for your contribution! Before it can be merged, every contributor needs to sign the [Oryn CLA](${url}).`,
		`感谢贡献！合并前，每位贡献者都需要签署 [Oryn CLA](${url})。`,
		"",
		"To sign, read the CLA and post a comment containing exactly / 阅读后在本 PR 评论下面这句原文即可签署：",
		"",
		"```text",
		SIGN_PHRASE,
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

module.exports = async function run({ github, context, core }) {
	const { owner, repo } = context.repo;
	let number;
	if (context.eventName === "pull_request_target") {
		number = context.payload.pull_request.number;
	} else if (context.eventName === "issue_comment") {
		const { issue, comment } = context.payload;
		const text = normalize(comment.body);
		if (!issue.pull_request || (text !== normalize(SIGN_PHRASE) && text !== RECHECK_PHRASE)) {
			core.info("与 CLA 无关的评论，跳过");
			return;
		}
		number = issue.number;
	} else {
		core.info(`不处理的事件 ${context.eventName}`);
		return;
	}

	const { data: pr } = await github.rest.pulls.get({ owner, repo, pull_number: number });
	const defaultBranch = context.payload.repository.default_branch;
	const url = claUrl(owner, repo, defaultBranch);

	const tooMany = pr.commits > MAX_COMMITS;
	let required = new Map();
	let unlinked = [];
	let signed = new Set();
	if (!tooMany) {
		({ required, unlinked } = await collectContributors(github, owner, repo, pr));
		if (required.size > 0) {
			const { data: doc } = await github.rest.repos.getContent({ owner, repo, path: CLA_PATH, ref: defaultBranch });
			signed = await recordSignatures(github, owner, repo, pr, required, doc.sha, core);
		}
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
		context: STATUS_CONTEXT,
		description,
		target_url: url,
	});
	await upsertComment(github, owner, repo, pr, renderComment({ url, required, signed, unlinked, tooMany }), ok);
	core.info(`CLA 检查：${ok ? "通过" : "未通过"}（${description}）`);
};
