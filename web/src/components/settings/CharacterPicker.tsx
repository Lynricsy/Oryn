/**
 * 选头像里的「角色」：自带的 6 个，后面跟着自己做的。选中自己做的那个时能换回它以前的样子、删掉；
 * 删掉的在「最近删除」里留 30 天。
 */
import { type ReactNode, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import {
	type CharacterInfo,
	useCharacters,
	useCharacterVersions,
	useDeleteCharacter,
	useImportCharacter,
	useRestoreCharacter,
	useUseCharacterVersion,
} from "../../api/character-queries";
import { ApiError } from "../../api/client";
import { formatRelative } from "../../lib/format";
import { showToast } from "../../state/toasts";
import { BUILTIN_IDS } from "../character/builtin";
import { CharacterAvatar } from "../character/CharacterAvatar";
import type { Avatar } from "../ui/AvatarTile";
import { Icon } from "../ui/icons";
import { Popover, PopoverLabel } from "../ui/PickerPopover";
import { Button } from "../ui/primitives";

const TILE =
	"rounded-full p-0.5 ring-1 ring-transparent transition-shadow duration-150 hover:ring-border focus-visible:outline-2 focus-visible:outline-[var(--ring)] focus-visible:outline-offset-2 disabled:opacity-50 aria-pressed:ring-2 aria-pressed:ring-accent";
const DAY_MS = 86_400_000;

export function CharacterPicker({
	value,
	onChange,
	onGone,
	onMake,
	busy,
}: {
	value: string | undefined;
	onChange: (next: Avatar) => Promise<boolean>;
	/** 选着的角色被删掉了（已经在用的 Bot 由服务端换成默认头像，还没建的由调用方清掉） */
	onGone?: (id: string) => void;
	/** 「做一个新的」：去这个 Bot 的对话里说；还没建的 Bot 没有对话，不给 */
	onMake?: () => void;
	busy: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const own = useCharacters(false).data ?? [];
	const deleted = useCharacters(true).data ?? [];
	const chosen = own.find((c) => c.id === value);
	const tile = (id: string, name: string, art: ReactNode) => (
		<button
			key={id}
			type="button"
			aria-pressed={value === id}
			aria-label={name}
			title={name}
			disabled={busy}
			onClick={() => {
				if (value !== id) void onChange({ avatarCharacter: id });
			}}
			className={TILE}
		>
			{art}
		</button>
	);
	return (
		<div className="flex flex-col gap-2">
			<fieldset
				aria-label={t("appearance.avatarCharacter")}
				className="m-0 flex max-h-40 flex-wrap gap-1.5 overflow-y-auto border-0 p-0.5"
			>
				{BUILTIN_IDS.map((id) =>
					tile(
						id,
						t(`character.${id}`),
						<CharacterAvatar character={id} size={44} />,
					),
				)}
				{own.map((c) => tile(c.id, c.name, <Face src={c.avatar.head} />))}
				{onMake && (
					<button
						type="button"
						aria-label={t("character.make")}
						title={t("character.make")}
						disabled={busy}
						onClick={onMake}
						className={`${TILE} text-muted hover:text-fg`}
					>
						<span className="grid size-11 place-items-center rounded-full border border-border border-dashed">
							<Icon name="plus" size={18} aria-hidden />
						</span>
					</button>
				)}
			</fieldset>
			<div className="flex flex-wrap items-center gap-1">
				{chosen && (
					<Chosen key={chosen.id} character={chosen} onGone={onGone} />
				)}
				<Import />
				{deleted.length > 0 && <Deleted characters={deleted} />}
			</div>
		</div>
	);
}

/** 导入现成的角色包：收进来排在后面，不替主人换上。 */
function Import(): ReactNode {
	const { t } = useTranslation();
	const add = useImportCharacter();
	const input = useRef<HTMLInputElement>(null);
	const pick = async (file: File) => {
		try {
			const { name } = await add.mutateAsync(file);
			showToast({ text: t("character.imported", { name }) });
		} catch (err) {
			const why =
				err instanceof ApiError &&
				(err.code === "bad_character" || err.code === "too_large")
					? err.message
					: undefined;
			showToast({
				text: why
					? t("character.importRejected", { why })
					: t("character.importFailed"),
				tone: "err",
			});
		}
	};
	return (
		<>
			<Button
				size="sm"
				variant="ghost"
				icon="upload"
				pending={add.isPending}
				onClick={() => input.current?.click()}
			>
				{t("character.import")}
			</Button>
			<input
				ref={input}
				type="file"
				accept=".zip,application/zip"
				hidden
				aria-label={t("character.import")}
				onChange={(e) => {
					const file = e.currentTarget.files?.[0];
					// 清掉，改好同一个文件还能再选
					e.currentTarget.value = "";
					if (file) void pick(file);
				}}
			/>
		</>
	);
}

function Face({ src }: { src: string }): ReactNode {
	return (
		<img
			src={src}
			alt=""
			draggable={false}
			className="block size-11 rounded-full bg-accent-soft object-cover"
		/>
	);
}

function Chosen({
	character,
	onGone,
}: {
	character: CharacterInfo;
	onGone?: (id: string) => void;
}): ReactNode {
	const { t } = useTranslation();
	const remove = useDeleteCharacter();
	const restore = useRestoreCharacter();
	const versions = useCharacterVersions(character.id).data ?? [];
	const change = useUseCharacterVersion();
	const [open, setOpen] = useState(false);
	const anchor = useRef<HTMLButtonElement>(null);
	const failed = () =>
		showToast({ text: t("character.changeFailed"), tone: "err" });
	// 删掉后这一栏就卸下了，挂在 mutate 上的回调不会再触发，所以等 Promise
	const drop = async () => {
		try {
			await remove.mutateAsync(character.id);
		} catch {
			return failed();
		}
		onGone?.(character.id);
		showToast({
			id: `character-${character.id}`,
			text: t("character.deleted", { name: character.name }),
			action: {
				label: t("character.undo"),
				run: () => void restore.mutateAsync(character.id).catch(failed),
			},
		});
	};
	return (
		<>
			{versions.length > 1 && (
				<div className="relative">
					<Button
						ref={anchor}
						size="sm"
						variant="ghost"
						icon="history"
						aria-expanded={open}
						onClick={() => setOpen(!open)}
					>
						{t("character.versions")}
					</Button>
					{open && (
						<Popover
							side="bottom"
							className="w-64"
							anchor={anchor}
							onClose={() => setOpen(false)}
						>
							<PopoverLabel>{character.name}</PopoverLabel>
							<div className="grid grid-cols-4 gap-1 p-1">
								{versions.map((v) => (
									<button
										key={v.version}
										type="button"
										data-option=""
										aria-pressed={v.version === character.version}
										aria-label={t("character.version", { n: v.version })}
										title={formatRelative(v.createdAt)}
										disabled={change.isPending}
										onClick={() => {
											if (v.version !== character.version)
												change.mutate(
													{ id: character.id, version: v.version },
													{ onError: failed },
												);
											setOpen(false);
										}}
										className={`${TILE} justify-self-center`}
									>
										<Face src={v.avatar.head} />
									</button>
								))}
							</div>
						</Popover>
					)}
				</div>
			)}
			<Button
				size="sm"
				variant="ghost"
				icon="trash"
				pending={remove.isPending}
				onClick={() => void drop()}
			>
				{t("character.delete")}
			</Button>
		</>
	);
}

function Deleted({
	characters,
}: {
	characters: readonly CharacterInfo[];
}): ReactNode {
	const { t } = useTranslation();
	const restore = useRestoreCharacter();
	const [open, setOpen] = useState(false);
	const anchor = useRef<HTMLButtonElement>(null);
	return (
		<div className="relative">
			<Button
				ref={anchor}
				size="sm"
				variant="ghost"
				aria-expanded={open}
				onClick={() => setOpen(!open)}
			>
				{t("character.recentlyDeleted")}
			</Button>
			{open && (
				<Popover
					side="bottom"
					className="w-64"
					anchor={anchor}
					onClose={() => setOpen(false)}
				>
					{characters.map((c) => (
						<div key={c.id} className="flex items-center gap-2 px-2 py-1.5">
							<img
								src={c.avatar.head}
								alt=""
								className="size-8 shrink-0 rounded-full bg-accent-soft object-cover"
							/>
							<span className="flex min-w-0 flex-1 flex-col">
								<span className="truncate text-fg text-sm">{c.name}</span>
								<span className="text-faint text-xs">
									{t("character.daysLeft", {
										count: Math.max(
											1,
											Math.ceil(((c.purgeAt ?? 0) - Date.now()) / DAY_MS),
										),
									})}
								</span>
							</span>
							<Button
								size="sm"
								variant="ghost"
								pending={restore.isPending && restore.variables === c.id}
								onClick={() =>
									restore.mutateAsync(c.id).then(
										() => {
											if (characters.length === 1) setOpen(false);
										},
										() =>
											showToast({
												text: t("character.changeFailed"),
												tone: "err",
											}),
									)
								}
							>
								{t("character.restore")}
							</Button>
						</div>
					))}
				</Popover>
			)}
		</div>
	);
}
