/**
 * 项目设置「环境」里的「外部触发线程可用的凭据」（M38）：访问令牌与 webhook 建的线程（及其子线程）跑在不可信 orb 上，
 * 默认拿不到主人的任何凭据。这里逐项勾选本项目允许它们使用的：全局 env 密钥、本项目的环境变量、Git 主机令牌、
 * proxy 模式密钥、MCP 服务器与记忆，默认全不勾。经 `PATCH projects/{id}` 的 `untrustedCredentials` 整体写入；
 * 已勾选但条目已被删除的仍列出，便于取消。
 */
import { useQueryClient } from "@tanstack/react-query";
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import { useAssistantMcpServers } from "../../../api/assistant-queries";
import { api, type Project, type Schemas, unwrap } from "../../../api/client";
import { useProjectSecrets } from "../../../api/project-secrets-queries";
import { qk, useSecrets } from "../../../api/queries";
import { useAsync } from "../../../components/settings/useAsync";
import { Card } from "../../../components/ui/data";
import { Button, Checkbox, ErrorText } from "../../../components/ui/primitives";
import { LoadError } from "../../../components/ui/QueryState";
import { useUnsaved } from "../../../lib/leave-page";

type Credential = Schemas["UntrustedCredential"];
type Kind = Credential["kind"];

/** 分组顺序。 */
export const UNTRUSTED_KINDS: readonly Kind[] = [
	"env",
	"project_env",
	"git_host",
	"proxy_secret",
	"mcp",
	"memory",
];

const keyOf = (c: Credential) => `${c.kind}\u0000${c.name}`;

/** `git/<host>/token` 的主机；不是 Git 令牌时为 undefined。 */
function gitHostOf(name: string): string | undefined {
	return /^git\/(.+)\/token$/.exec(name)?.[1];
}

/** 可勾选的条目（按种类、名字去重排序），并入已勾选但已不存在的条目。 */
export function untrustedOptions(
	secrets: readonly Pick<Schemas["SecretMeta"], "name" | "mode">[],
	projectSecrets: readonly Pick<Schemas["ProjectSecret"], "name" | "mode">[],
	mcpServers: readonly Pick<Schemas["AssistantMcpServer"], "name">[],
	selected: readonly Credential[],
): Credential[] {
	const out = new Map<string, Credential>();
	const add = (kind: Kind, name: string) => {
		const c = { kind, name };
		out.set(keyOf(c), c);
	};
	for (const s of secrets) {
		const host = gitHostOf(s.name);
		if (host) add("git_host", host.toLowerCase());
		else add(s.mode === "env" ? "env" : "proxy_secret", s.name);
	}
	for (const s of projectSecrets) {
		const host = gitHostOf(s.name);
		if (host) add("git_host", host.toLowerCase());
		else if (s.mode === "env") add("project_env", s.name);
	}
	for (const m of mcpServers) add("mcp", m.name);
	add("memory", "");
	for (const c of selected) out.set(keyOf(c), c);
	return [...out.values()].sort(
		(a, b) =>
			UNTRUSTED_KINDS.indexOf(a.kind) - UNTRUSTED_KINDS.indexOf(b.kind) ||
			a.name.localeCompare(b.name),
	);
}

export function UntrustedCredentialsCard({
	project,
}: {
	project: Project;
}): ReactNode {
	const { t } = useTranslation();
	const qc = useQueryClient();
	const save = useAsync();
	const secretList = useSecrets();
	const projectSecretList = useProjectSecrets(project.id);
	const mcpList = useAssistantMcpServers();
	const secrets = secretList.data?.secrets ?? [];
	const projectSecrets = projectSecretList.data?.secrets ?? [];
	const mcp = mcpList.data?.servers ?? [];
	const saved = project.untrustedCredentials;
	// null = 没改过
	const [draft, setDraft] = useState<Set<string> | null>(null);
	useUnsaved(
		draft !== null &&
			(draft.size !== saved.length || saved.some((c) => !draft.has(keyOf(c)))),
	);
	const chosen = draft ?? new Set(saved.map(keyOf));
	const options = untrustedOptions(secrets, projectSecrets, mcp, saved);
	const toggle = (c: Credential, on: boolean) => {
		const next = new Set(chosen);
		if (on) next.add(keyOf(c));
		else next.delete(keyOf(c));
		setDraft(next);
	};
	return (
		<Card title={t("projectSettings.untrusted.title")} icon="lock">
			<div
				data-testid="untrusted-credentials"
				data-draft-kept=""
				className="flex flex-col gap-3"
			>
				<p className="text-faint text-xs">
					{t("projectSettings.untrusted.intro")}
				</p>
				<LoadError query={secretList} />
				<LoadError query={projectSecretList} />
				<LoadError query={mcpList} />
				{UNTRUSTED_KINDS.map((kind) => {
					const items = options.filter((c) => c.kind === kind);
					if (items.length === 0) return null;
					return (
						<fieldset key={kind} className="m-0 flex flex-col gap-1.5 p-0">
							<legend className="mb-1 p-0 font-medium text-sm">
								{t(`projectSettings.untrusted.kinds.${kind}`)}
							</legend>
							{items.map((c) => (
								// biome-ignore lint/a11y/noLabelWithoutControl: 控件为 Checkbox 组件（内含原生 input）
								<label
									key={keyOf(c)}
									className="inline-flex items-center gap-2 text-sm"
								>
									<Checkbox
										checked={chosen.has(keyOf(c))}
										onChange={(e) => toggle(c, e.target.checked)}
									/>
									<span className="min-w-0 truncate font-mono text-xs">
										{c.kind === "memory"
											? t("projectSettings.untrusted.memory")
											: c.name}
									</span>
								</label>
							))}
						</fieldset>
					);
				})}
				<div className="flex gap-2">
					<Button
						variant="primary"
						busy={save.busy}
						disabled={draft === null}
						onClick={() =>
							void save.run(async () => {
								const body = options.filter((c) => chosen.has(keyOf(c)));
								await unwrap(
									api.PATCH("/api/v1/projects/{id}", {
										params: { path: { id: project.id } },
										body: { untrustedCredentials: body },
									}),
								);
								await qc.invalidateQueries({ queryKey: qk.projects });
								setDraft(null);
							})
						}
					>
						{t("common.save")}
					</Button>
					<Button disabled={draft === null} onClick={() => setDraft(null)}>
						{t("common.cancel")}
					</Button>
				</div>
				<ErrorText error={save.error} />
			</div>
		</Card>
	);
}
