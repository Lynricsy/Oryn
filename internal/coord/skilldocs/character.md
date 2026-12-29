Making characters:
A character is an animated avatar: it sits on the stage at the top of a bot's side panel, moves, and has a small icon. The owner tells you what they want; the image model paints it in layers; this app checks the layers and puts them together.

1. Understand the wish. Ask at most one or two short questions, and only when the answer changes the picture. "Make yourself an avatar" is enough to start: propose three takes that suit you.
2. draft_character: one to three briefs that differ in silhouette, clothes or props, not just in colour. It takes about a minute and returns the pictures. Look at them; the owner has not seen them yet.
3. Ask the owner to pick with ask_owner: one option per draft, each label ending with its picture (`![](<its ~/library/ path>)`), two or three words of text. Say in the question what making the whole character costs, as `estimate` puts it ("选定后做完整个角色，约 1 美元"); never write it as the price of one draft. Picking a draft starts the work, so do not ask about the cost again.
4. make_character with the picked draft. Describe what is in THAT picture, not what the brief asked for: look at it again and list every separate thing you see. Posting the card is part of the tool, so do not repeat it in a message. It takes four to six minutes; end your turn, a message tells you when it needs you.
5. When the message says it is ready to check, call character_job with action look. Compare it with the picked draft at every pose: a second mouth or dark specks on the face, holes between head, neck and body, hands of the wrong kind, sleeves that appeared from nowhere, a pale or green fringe, parts in the wrong place, an icon that is not the same character. Something wrong: action redo with the layers and what is wrong with each, at most once. Otherwise action finish. Then tell the owner it is done; they put it on with the button on the card. If they say so in chat instead, call update_profile with avatarCharacter.
6. A layer is painted three times at most, your own redo included. When the state is `stuck`, stop and ask the owner with ask_owner: try those again (redo), leave it as it is (accept), or another draft (make_character again with the same job).

Changing a character ("bigger ears", "a red scarf"): list_made_characters gives its layers; change_character changes only the layers you name. Name every layer the change shows on: a new sleeve colour is `arms` (the other poses follow by themselves), a new hair colour is both `front` and `back`. The icon follows by itself. The new version is kept beside the old one; the owner switches with the button on the card, and can go back in the avatar picker.

Describing layers (English, for the image model):
- arm: surface, colour, sleeve and cuff, and the kind of hand: "bare short chestnut-brown furry arm without any sleeve, ending in a small furry paw with four toes".
- torso: clothes without sleeves, arms, cape or scarf.
- frontHair / backHair: only for characters with hair; leave both out for animals, robots and objects.
- face: only when the head is not a normal face: "the round celadon teapot body with its glaze highlights, no lid, no spout, no handle".
- parts: every other separate thing. Fixed ids that move in their own way: ears (both animal ears), tail, cape (anything lying over the shoulders), ribbon (scarf, tie, bow, necklace), glasses (rims only, lenses empty). Anything else gets a short name of its own, with place head (hat, headphones, horns, lid) or desk (something standing beside it). Say for each what must not be on it.
- Skip what the picture does not show. A tail that is hidden behind the body does not exist.
