/**
 * 项目设置「环境」里的「外部触发线程可用的凭据」（M38）：访问令牌与 webhook 建的线程（及其子线程）跑在不可信 orb 上，
 * 默认拿不到主人的任何凭据。卡里列出已经给了哪些，「选择…」开小窗逐项勾选本项目允许它们使用的：全局 env 密钥、本项目的环境变量、Git 主机令牌、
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
import { Badge, Card } from "../../../components/ui/data";
import {
	Button,
	Checkbox,
	Dialog,
	ErrorText,
} from "../../../components/ui/primitives";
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

/** 挑凭据的小窗：打开时从已给的开始勾；没存成时不关，勾的都还在。 */
function PickDialog({
	project,
	onClose,
}: {
	project: Project;
	onClose: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const qc = useQueryClient();
	const save = useAsync();
	const secretList = useSecrets();
	const projectSecretList = useProjectSecrets(project.id);
	const mcpList = useAssistantMcpServers();
	const saved = project.untrustedCredentials;
	// null = 没改过
	const [draft, setDraft] = useState<Set<string> | null>(null);
	const chosen = draft ?? new Set(saved.map(keyOf));
	const dirty =
		chosen.size !== saved.length || saved.some((c) => !chosen.has(keyOf(c)));
	useUnsaved(dirty);
	const options = untrustedOptions(
		secretList.data?.secrets ?? [],
		projectSecretList.data?.secrets ?? [],
		mcpList.data?.servers ?? [],
		saved,
	);
	const toggle = (c: Credential, on: boolean) => {
		const next = new Set(chosen);
		if (on) next.add(keyOf(c));
		else next.delete(keyOf(c));
		setDraft(next);
	};
	return (
		<Dialog
			open
			onClose={save.busy ? undefined : onClose}
			unsaved={dirty}
			divided
			title={t("projectSettings.untrusted.pickTitle")}
			footer={
				<div className="flex w-full flex-col gap-2">
					<ErrorText error={save.error} />
					<div className="flex justify-end gap-2">
						<Button variant="ghost" disabled={save.busy} onClick={onClose}>
							{t("common.cancel")}
						</Button>
						<Button
							variant="primary"
							busy={save.busy}
							disabled={!dirty}
							onClick={async () => {
								const ok = await save.run(async () => {
									const next = await unwrap(
										api.PATCH("/api/v1/projects/{id}", {
											params: { path: { id: project.id } },
											body: {
												untrustedCredentials: options.filter((c) =>
													chosen.has(keyOf(c)),
												),
											},
										}),
									);
									qc.setQueryData(qk.project(project.id), next);
									await qc.invalidateQueries({ queryKey: qk.projects });
								});
								if (ok) onClose();
							}}
						>
							{chosen.size > 0
								? t("projectSettings.untrusted.give", { count: chosen.size })
								: t("projectSettings.untrusted.giveNone")}
						</Button>
					</div>
				</div>
			}
		>
			<div data-testid="untrusted-credentials" className="flex flex-col gap-4">
				<div className="flex flex-col gap-1.5">
					<p className="text-sm text-warn-ink">
						{t("projectSettings.untrusted.risk")}
					</p>
					<p className="text-muted text-xs">
						{t("projectSettings.untrusted.when")}
					</p>
				</div>
				<LoadError query={secretList} />
				<LoadError query={projectSecretList} />
				<LoadError query={mcpList} />
				{UNTRUSTED_KINDS.map((kind) => {
					const items = options.filter((c) => c.kind === kind);
					if (items.length === 0) return null;
					return (
						<fieldset key={kind} className="m-0 min-w-0 p-0">
							<legend className="mb-1 p-0 font-medium text-muted text-xs">
								{t(`projectSettings.untrusted.kinds.${kind}`)}
							</legend>
							<div className="grid gap-x-4 sm:grid-cols-2">
								{items.map((c) => (
									// biome-ignore lint/a11y/noLabelWithoutControl: 控件为 Checkbox 组件（内含原生 input）
									<label
										key={keyOf(c)}
										className={`-mx-2 flex min-h-9 min-w-0 cursor-pointer items-center gap-2 rounded-md px-2 text-sm transition-colors duration-150 hover:bg-hover pointer-coarse:min-h-11 ${c.name.length > 22 ? "sm:col-span-2" : ""}`}
									>
										<Checkbox
											checked={chosen.has(keyOf(c))}
											disabled={save.busy}
											onChange={(e) => toggle(c, e.target.checked)}
										/>
										<CredentialName c={c} />
									</label>
								))}
							</div>
						</fieldset>
					);
				})}
			</div>
		</Dialog>
	);
}

function CredentialName({ c }: { c: Credential }): ReactNode {
	const { t } = useTranslation();
	return c.kind === "memory" ? (
		<span className="min-w-0">{t("projectSettings.untrusted.memory")}</span>
	) : (
		<span className="min-w-0 break-all font-mono text-xs">{c.name}</span>
	);
}

export function UntrustedCredentialsCard({
	project,
}: {
	project: Project;
}): ReactNode {
	const { t } = useTranslation();
	const [picking, setPicking] = useState(false);
	const given = project.untrustedCredentials;
	return (
		<Card
			title={t("projectSettings.untrusted.title")}
			icon="lock"
			action={
				<Button size="sm" onClick={() => setPicking(true)}>
					{t("projectSettings.untrusted.pick")}
				</Button>
			}
		>
			<div data-testid="untrusted-given" className="flex flex-col gap-2 pt-1">
				{given.length === 0 ? (
					<p className="text-muted text-sm">
						{t("projectSettings.untrusted.none")}
					</p>
				) : (
					<>
						<ul className="flex flex-wrap gap-1.5">
							{given.map((c) => (
								<li key={keyOf(c)} className="flex min-w-0">
									<Badge title={t(`projectSettings.untrusted.kinds.${c.kind}`)}>
										<CredentialName c={c} />
									</Badge>
								</li>
							))}
						</ul>
						<p className="text-warn-ink text-xs">
							{t("projectSettings.untrusted.givenRisk")}
						</p>
					</>
				)}
			</div>
			{picking && (
				<PickDialog project={project} onClose={() => setPicking(false)} />
			)}
		</Card>
	);
}
