package charmaker

import (
	_ "embed"
	"fmt"
	"slices"
	"strings"
)

// 出图提示词。和图片模型说英文：试做时用的就是这一套，改动要重新试。

// stylePNG 是几个自带角色的合影，草稿照着它的画风来，新角色和它们站在一起才像一家。
//
//go:embed style.png
var stylePNG []byte

// coreLayers 是每个角色都有的图层；front、back 没有头发时不画。
var coreLayers = []string{"face", "front", "back", "body", "arms", "expr-rest", "expr-closed", "expr-happy", "expr-sad", "eyewhite", "iris", "wave", "think", "hold", "cover", "small"}

// poseLayers 是换了姿势的手臂，要照着平时的手臂（arms）画，等它画好再出。
var poseLayers = []string{"wave", "think", "hold", "cover"}

const (
	wide   = "1536x1024"
	square = "1024x1024"

	// cutout 是每张图层都带的一句。
	cutout   = " Everything that does not belong to this layer is fully transparent, with crisp clean alpha edges: no shadow, no glow, no halo, no text."
	sameSpot = " Keep the same canvas, the same position, scale, colours, line art and shading as in image 1, so the layer lines up when placed on top of image 1."
)

// shot 是一次出图：提示词、参考图和尺寸。
type shot struct {
	prompt string
	images [][]byte
	size   string
}

func draftPrompt(look string, reference bool) string {
	p := "Original chibi character, head and upper body behind a desk edge, facing the viewer. " + look +
		" Image 1 shows existing mascots of the same product: match their calm friendly proportions, desk pose and soft muted palette, but render with much finer detail. Refined chibi mascot illustration, no heavy outlines, colour-matched thin line art, layered soft shading, clear strand or fur groups, crisp folds and highlights. Face fully visible, both eyes large, open and unobstructed. Both small chubby hands or paws rest on the desk edge, one left and one right, clearly apart. Head about 55 percent of the picture height, everything fully inside the frame with a margin. The bottom of the picture cuts exactly at the desk line, nothing below it, no desk drawn. Fully transparent background with clean alpha edges, no shadow, no text. Not pixel art, not 3D."
	if reference {
		p += " Image 2 is the owner's reference: take the character's features, clothes and colours from it, not its pose, crop or drawing style."
	}
	return p
}

// layerPrompt 是从定稿里拆出一层的提示词。
func layerPrompt(s *Spec, n string) string {
	const only = "No skin, no hair, no nose, no blush, no glasses."
	const armsOnly = "No torso, no head, no hair, no cape, nothing else."
	arms := fmt.Sprintf(" The arms are exactly those of image 2 (%s): same surface, same colours, same hands, all the way up to the shoulder. No sleeve or skin that image 2 does not show.", s.Arm)
	layer := func(what string) string {
		return "Image 1 is a finished character illustration. Output ONE separated paint layer from it, exactly like an artist's layered source file: ONLY " + what + sameSpot + cutout
	}
	pose := func(what string) string {
		return "Image 1 is a finished character, image 2 is its resting arms layer. Output ONE separated paint layer: ONLY " + what + arms + " " + armsOnly + sameSpot + cutout
	}
	if p, ok := s.part(n); ok {
		return layer("this: " + p.What + ". Complete, including parts hidden behind other things.")
	}
	switch n {
	case "face":
		what := "the bare head without any hair: face with its blush and tiny nose, the whole skull as plain skin or fur, neck excluded. No hair, no ears, no glasses, no accessories."
		if s.Face != "" {
			what = s.Face + "."
		}
		return layer(what + " NO eyes, NO eyebrows (nor pale fur patches in their place), NO mouth: the surface continues smoothly where they were, and where hair, ears and accessories covered it.")
	case "front":
		return layer("the front hair: " + s.FrontHair + ". The top of the head, the bangs and the side locks in front of the face and shoulders. No accessories, no animal ears, no face, no skin, no back hair. The face opening is transparent.")
	case "back":
		return layer("the back hair behind head and body, as one complete continuous mass that also fills the area behind the face and neck: " + s.BackHair + ". No bangs, no front side locks, no face, no clothes, no accessories.")
	case "body":
		return "Image 1 is a finished character whose body is cut off in a straight line, with empty space below. Output ONE separated paint layer: ONLY the torso, " + s.Torso +
			". No head, no hair, no arms, no sleeves, no hands, no props. Areas hidden behind arms, chin, hair and accessories are completed, including the neck and chest right up behind the chin. IMPORTANT: continue the torso and its clothes naturally further DOWN past the old cut line, straight to the very bottom edge of the canvas, with real drawn folds or fur, the same width as at the cut line." + sameSpot + cutout
	case "arms":
		return layer("both arms from the shoulders down: " + s.Arm + ", and both hands resting exactly as in image 1. " + armsOnly)
	case "expr-rest":
		return layer("the facial features: both eyes complete with lashes and eyelid crease, both eyebrows, and the small mouth, exactly as in image 1. " + only)
	case "expr-closed":
		return layer("the facial features redrawn as peacefully closed eyes: both eyes as soft downward-curved closed lash lines, both eyebrows, and the small mouth, exactly where they are in image 1. " + only)
	case "expr-happy":
		return layer("the facial features redrawn as joyful: both eyes as upward-curved happy closed arcs with lashes, both eyebrows, and a small open smiling mouth, exactly where they are in image 1. " + only)
	case "expr-sad":
		return layer("the facial features redrawn as sad and about to cry: both eyes open, looking down, glossy with a small tear at the lower lid, eyebrows raised at their inner ends, and a tiny wavy worried mouth, exactly where they are in image 1. " + only)
	case "eyewhite":
		return layer("both eyes WITHOUT irises and pupils: the plain eye whites with soft top shadow, the thick upper lashes with outer flicks, the eyelid crease and the thin lower lash line. The place where iris and pupil were is plain eye white. No eyebrows, no mouth. " + only)
	case "iris":
		return layer("the two irises with pupils and white highlights, each as one complete round iris, including the top part that the eyelid covered. No eye whites, no lashes, no skin, nothing else.")
	case "wave":
		return pose("one raised waving arm on the viewer's right side, in a new pose: the shoulder starts at the same place as in image 1, the arm bends up and ends in the open hand or paw just beside the cheek, palm to the viewer.")
	case "think":
		return pose("one arm on the viewer's right side in a new pose: the shoulder starts at the same place as in image 1, the arm bends up and the hand or paw touches the cheek right next to the mouth.")
	case "hold":
		return pose("both arms in a new pose: shoulders at the same places as in image 1, both arms bend towards the middle, and both hands or paws together hold a small plain cup in front of the chest just below the chin.")
	case "cover":
		return pose("both arms in a new pose: shoulders at the same places as in image 1, both arms raised so that both hands or paws meet in front of the chin and mouth, fingertips just below the nose.")
	case "small":
		return "A brand-new tiny app icon of the SAME character as in image 1, head only, designed to stay readable at 24 pixels: front view, centred, filling the frame, big simple flat shapes, no thin lines, no small details, strong contrast, two very large dark eyes with one white dot each, keep only the one or two most recognisable features, a hint of the collar at the bottom. The whole head with ears, hat or lid stays inside the frame. Fully transparent background, no shadow, no text."
	}
	return ""
}

// editPrompt 是改一层的提示词：只看这一层，别处都不会变。
func editPrompt(what, change string) string {
	return "Image 1 is one paint layer of a character: " + what + ". " + change + " Change nothing else. Keep the same canvas, position, scale, line art and shading." + cutout
}

// addPrompt 是给做好的角色添一样东西。
func addPrompt(what string) string {
	return "Image 1 is a finished character illustration. Draw ONE new item for it: " + what + ". Output ONLY the new item as a separated paint layer, at the size and place where it fits this character, in the same drawing style and light. Nothing of the character itself." + " Keep the same canvas." + cutout
}

// iconEditPrompt 让小图标跟上改过的样子。
const iconEditPrompt = "Image 1 is a finished character. Image 2 is its current tiny app icon. Redraw the icon to match image 1. Keep everything that did not change, the flat simple style, the framing and the size of the head. Fully transparent background, no shadow, no text."

// what 用一句话说图层是什么，改图时告诉图片模型。
func (s *Spec) what(n string) string {
	if p, ok := s.part(n); ok {
		return p.What
	}
	switch n {
	case "face":
		return "the bare head without eyes, eyebrows and mouth"
	case "front":
		return "the front hair, " + s.FrontHair
	case "back":
		return "the back hair, " + s.BackHair
	case "body":
		return "the torso, " + s.Torso
	case "arms":
		return "both resting arms, " + s.Arm
	case "eyewhite":
		return "both eyes without irises"
	case "iris":
		return "the two irises"
	}
	return "the facial features, " + strings.TrimPrefix(n, "expr-")
}

func isPose(n string) bool { return slices.Contains(poseLayers, n) }
