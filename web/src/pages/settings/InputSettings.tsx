/**
 * 设置 → 输入与快捷键（个人），「输入」「快捷键」两个标签，前四项在「输入」：
 * 1. 新对话：默认对象（`NewThreadTargetCard`，在 IdentitySettings）。
 * 2. 输入框：发送键（本机偏好，`lib/composer` 的 `setSendKey`）；下一条消息预测两个开关（omp `config.yml`：
 *    `composer.predictions` 总开关，`composer.predictionAlternatives` 只在总开关打开时可改；关闭即删除该键，
 *    每次改动都在最新的 config.yml 上执行 `useOmpConfig().mutate`）。
 * 3. 常用语与习惯（M47，`ComposerPhrasesSettings`）：两个开关、清空学习记录、常用语列表。
 * 4. 选区快捷动作（`SelectionActionsSettings`）。
 * 5. 快捷键：应用与线程动作可在本机改键，默认键被其他动作的自定义键占用时写明占用者；输入框按键只读，跟随当前发送键。
 */
import { Fragment, type ReactNode, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import {
	OMP_CONFIG_PATH,
	useAgentText,
	useOmpConfig,
} from "../../api/agent-config-queries";
import { ApplyStatusBanner } from "../../components/settings/ApplyStatusBanner";
import { AgentErrorText } from "../../components/settings/agent-config-ui";
import ComposerPhrasesSettings from "../../components/settings/ComposerPhrasesSettings";
import SelectionActionsSettings from "../../components/settings/SelectionActionsSettings";
import { Callout } from "../../components/ui/data";
import { Icon } from "../../components/ui/icons";
import {
	Button,
	IconButton,
	Kbd,
	Select,
	Spinner,
	Toggle,
} from "../../components/ui/primitives";
import { LoadError } from "../../components/ui/QueryState";
import { Group, GroupList, GroupRow } from "../../components/ui/workbench";
import {
	ACTIONS,
	type AppAction,
	displacedDefaults,
	effectiveCombos,
	type Keymap,
	recordCombo,
	resetKeymap,
	setBinding,
	useKeymap,
} from "../../lib/actions";
import { type SendKey, setSendKey, useSendKey } from "../../lib/composer";
import { isImeKeyEvent } from "../../lib/ime";
import {
	type ComposerPredictionSettings,
	composerPredictionSettings,
	setComposerPredictionSetting,
} from "../../lib/omp-config";
import {
	composerShortcuts,
	formatCombo,
	isApplePlatform,
	type KeyCombo,
} from "../../lib/shortcuts";
import { NewThreadTargetCard } from "./IdentitySettings";

export default function InputSettings({ tab }: { tab?: string }): ReactNode {
	if (tab === "?tab=shortcuts") return <ShortcutsGroup />;
	return (
		<>
			<NewThreadTargetCard />
			<ComposerGroup />
			<ComposerPhrasesSettings />
			<SelectionActionsSettings />
		</>
	);
}

const SEND_KEYS: readonly SendKey[] = ["enter", "mod"];

function ComposerGroup(): ReactNode {
	const { t } = useTranslation();
	const send = useSendKey();
	const mac = isApplePlatform();
	const config = useOmpConfig();
	const configFile = useAgentText(OMP_CONFIG_PATH);
	const settings = useMemo(
		() => composerPredictionSettings(config.doc),
		[config.doc],
	);
	const invalid = config.doc !== undefined && config.doc.errors.length > 0;
	const ready = config.doc !== undefined && !invalid;
	const set = (key: keyof ComposerPredictionSettings, on: boolean) =>
		void config.mutate((doc) => {
			if (composerPredictionSettings(doc)[key] === on) return false;
			setComposerPredictionSetting(doc, key, on);
			return true;
		});
	return (
		<Group
			title={t("inputSettings.composer")}
			action={config.pending ? <Spinner /> : undefined}
		>
			<GroupList>
				<GroupRow
					id="send-key"
					icon="keyboard"
					title={t("inputSettings.sendKey.title")}
					trailing={
						<Select
							className="w-64 max-sm:w-56"
							aria-label={t("inputSettings.sendKey.title")}
							value={send}
							options={SEND_KEYS.map((k) => ({
								value: k,
								label: t("inputSettings.sendKey.option", {
									key: formatCombo(
										{ key: "Enter", code: "Enter", mod: k === "mod" },
										mac,
									),
									newline: formatCombo(
										{ key: "Enter", code: "Enter", shift: k === "enter" },
										mac,
									),
								}),
							}))}
							onChange={setSendKey}
						/>
					}
				/>
				<GroupRow
					id="predictions"
					icon="sparkle"
					title={t("inputSettings.predictions.title")}
					tip={t("inputSettings.predictions.tip")}
					meta={t("inputSettings.predictions.hint")}
					trailing={
						<Toggle
							hideLabel
							label={t("inputSettings.predictions.title")}
							checked={settings.predictions}
							disabled={!ready}
							onChange={(on) => set("predictions", on)}
						/>
					}
				/>
				<GroupRow
					icon="stack"
					title={t("inputSettings.predictions.alternatives")}
					tip={t("inputSettings.predictions.alternativesHint")}
					meta={
						!settings.predictions &&
						t("inputSettings.predictions.needsPredictions")
					}
					trailing={
						<Toggle
							hideLabel
							label={t("inputSettings.predictions.alternatives")}
							checked={settings.alternatives}
							disabled={!ready || !settings.predictions}
							onChange={(on) => set("alternatives", on)}
						/>
					}
				/>
			</GroupList>
			{invalid && (
				<Callout tone="warn" role="status">
					{t("agentPages.errors.configInvalid", {
						reason: config.doc?.errors[0]?.message ?? "",
					})}
				</Callout>
			)}
			<LoadError query={configFile} />
			<AgentErrorText error={config.mutateError} />
			<ApplyStatusBanner />
		</Group>
	);
}

/** 逐个列出组合键，连按两次的按键显示两遍（Esc Esc）。 */
function Keys({
	combos,
	twice,
	mac,
}: {
	combos: readonly KeyCombo[];
	twice?: boolean;
	mac: boolean;
}): ReactNode {
	return (
		<span className="inline-flex min-w-0 flex-wrap items-center gap-1 text-faint text-xs [overflow-wrap:anywhere]">
			{combos.map((c, i) => {
				const label = formatCombo(c, mac);
				return (
					<Fragment key={label}>
						{i > 0 && <span aria-hidden>/</span>}
						<Kbd>{label}</Kbd>
						{twice && <Kbd>{label}</Kbd>}
					</Fragment>
				);
			})}
		</span>
	);
}

function ShortcutRow({
	action,
	keymap,
	mac,
}: {
	action: AppAction;
	keymap: Keymap;
	mac: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const [recording, setRecording] = useState(false);
	const [conflict, setConflict] = useState<AppAction>();
	const name = t(action.title);
	const combos = effectiveCombos(action, keymap);
	const displaced = displacedDefaults(action, keymap);
	const label = t(recording ? "actions.cancelRecord" : "actions.record", {
		name,
	});
	function cancel() {
		setRecording(false);
		setConflict(undefined);
	}
	function bind(value: readonly KeyCombo[] | null | undefined) {
		const owner = setBinding(action, value);
		if (owner) setConflict(owner);
		else cancel();
	}
	return (
		<GroupRow
			title={name}
			meta={t(
				`inputSettings.shortcuts.scope.${action.scope === "app" ? (action.notInInput ? "appNotInInput" : "app") : action.scope}`,
			)}
			trailing={
				<div className="flex max-w-52 flex-wrap items-center justify-end gap-1">
					<button
						type="button"
						title={label}
						className={`inline-flex min-h-7 min-w-7 items-center justify-center gap-1.5 rounded-[9px] px-1.5 text-muted text-xs hover:bg-hover hover:text-fg ${recording ? "bg-active text-fg" : ""}`}
						onClick={(e) => {
							// Safari 点击按钮默认不聚焦；录制只接收本按钮上的按键。
							e.currentTarget.focus();
							if (recording) cancel();
							else setRecording(true);
						}}
						onBlur={cancel}
						onKeyDown={(e) => {
							if (!recording || e.key === "Tab") return;
							e.stopPropagation();
							if (isImeKeyEvent(e.nativeEvent)) return;
							e.preventDefault();
							if (e.key === "Escape") return cancel();
							const combo = recordCombo(e.nativeEvent);
							if (combo) bind([combo]);
						}}
					>
						<span className="sr-only">{label}</span>
						{combos.length ? (
							<Keys combos={combos} mac={mac} />
						) : (
							t(
								keymap[action.id] === null
									? "actions.disabled"
									: "actions.unbound",
							)
						)}
						<Icon name={recording ? "close" : "edit"} size={14} />
					</button>
					<IconButton
						icon="minus"
						label={t("actions.disable", { name })}
						disabled={!combos.length}
						onClick={() => bind(null)}
					/>
					<IconButton
						icon="rotateCcw"
						label={t("actions.reset", { name })}
						disabled={keymap[action.id] === undefined && !displaced.length}
						onClick={(e) => {
							e.currentTarget.focus();
							bind(undefined);
						}}
						onBlur={cancel}
					/>
				</div>
			}
		>
			{conflict ? (
				<p role="alert" className="text-err text-xs">
					{t("actions.conflict", { name: t(conflict.title) })}
				</p>
			) : recording ? (
				<p role="status" className="text-muted text-xs">
					{t("actions.recordHint")}
				</p>
			) : (
				displaced.map(({ combo, owner }) => {
					const keys = formatCombo(combo, mac);
					return (
						<p key={keys} className="text-muted text-xs">
							{t("actions.displaced", { keys, name: t(owner.title) })}
						</p>
					);
				})
			)}
		</GroupRow>
	);
}

function ShortcutsGroup(): ReactNode {
	const { t } = useTranslation();
	const send = useSendKey();
	const keymap = useKeymap();
	const mac = isApplePlatform();
	return (
		<Group
			id="shortcuts"
			title={t("inputSettings.shortcuts.title")}
			action={
				<Button
					size="sm"
					variant="ghost"
					disabled={!Object.keys(keymap).length}
					onClick={resetKeymap}
				>
					{t("actions.resetAll")}
				</Button>
			}
		>
			<GroupList>
				{ACTIONS.map((action) => (
					<ShortcutRow
						key={action.id}
						action={action}
						keymap={keymap}
						mac={mac}
					/>
				))}
			</GroupList>
			<Group title={t("actions.composer")}>
				<GroupList>
					{composerShortcuts(send).map((s) => (
						<GroupRow
							key={s.id}
							title={t(`inputSettings.shortcuts.${s.id}`)}
							meta={t(
								`inputSettings.shortcuts.scope.${s.busy ? "composerBusy" : s.empty ? "composerEmpty" : "composer"}`,
							)}
							trailing={<Keys combos={s.combos} twice={s.twice} mac={mac} />}
						/>
					))}
				</GroupList>
			</Group>
		</Group>
	);
}
