/** 按 id 找角色：自带的直接有，角色库里的取一次、各处共用。 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { useCharacterPack } from "../../api/character-queries";
import { BUILTIN_IDS, characterOf } from "./builtin";
import type { Character } from "./format";

/** 角色库里的角色（自己做的）的 id。 */
const isLibraryId = (id: string) => id.startsWith("chr_");

/** 有这个角色，或可能有（角色库里的要取了才知道）。 */
export const mayHaveCharacter = (id: string) =>
	characterOf(id) !== undefined || isLibraryId(id);

/** 角色的名字；还没取到、或没有这个角色时是 undefined。 */
export function useCharacterName(id: string | undefined): string | undefined {
	const { t } = useTranslation();
	const library = id !== undefined && isLibraryId(id);
	const pack = useCharacterPack(id ?? "", library).data;
	if (library) return pack?.name;
	const builtin = BUILTIN_IDS.find((k) => k === id);
	return builtin && t(`character.${builtin}`);
}

export function WithCharacter({
	character,
	fallback,
	children,
}: {
	/** 角色 id，或一个角色包。 */
	character: string | Character;
	/** 没有这个角色、还没取到时放什么。 */
	fallback: ReactNode;
	children: (character: Character) => ReactNode;
}): ReactNode {
	const own = characterOf(character);
	if (own) return children(own);
	if (typeof character !== "string" || !isLibraryId(character)) return fallback;
	return (
		<Fetched id={character} fallback={fallback}>
			{children}
		</Fetched>
	);
}

function Fetched({
	id,
	fallback,
	children,
}: {
	id: string;
	fallback: ReactNode;
	children: (character: Character) => ReactNode;
}): ReactNode {
	const pack = useCharacterPack(id).data;
	return pack ? children(pack) : fallback;
}
