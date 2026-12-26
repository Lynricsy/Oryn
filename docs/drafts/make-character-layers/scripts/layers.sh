# 用法：. scripts/layers.sh; base 目录 [几张]; layers 目录 [只出这几层…]
# generate_image 只能在当前 shell 里调用，所以本文件要 source，不要直接执行。
MC=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
_gen(){ # 目录 名称 主题 参考图 输出
	local d=$1 n=$2 s=$3 r=$4 o=$5 size=${6:-1536x1024} ar=${7:-3:2} t0 f; t0=$(date +%s)
	generate_image "$s" --input "{\"path\":\"$r\"}" --aspect-ratio $ar --image-size $size > "$d/.$n.txt" 2>&1
	f=$(grep -aoE '/tmp/omp-image-[0-9a-f]+\.(png|webp|jpe?g)' "$d/.$n.txt" | head -1)
	if [ -n "$f" ]; then magick "$f" "$o"; rm -f "$f"; echo "$n 成功 $(( $(date +%s)-t0 ))s" >> "$d/calls.log"; else echo "$n 失败 $(( $(date +%s)-t0 ))s $(head -c 420 "$d/.$n.txt" | tr '\n' ' ')" >> "$d/calls.log"; fi
	rm -f "$d/.$n.txt"
}
base(){ local d=$(cd "$1" && pwd) c=${2:-1} i look; look=$(jq -r .look "$d/spec.json")
	for i in $(seq $c); do _gen "$d" "base$i" "Original chibi character, head and upper body behind a desk edge, facing the viewer. $look Image 1 shows three existing mascots of the same product: match their calm friendly proportions, desk pose and soft muted palette, but render with much finer detail. Refined chibi mascot illustration, no heavy outlines, colour-matched thin line art, layered soft shading, clear strand groups in the hair, crisp fabric folds. Face fully visible, bangs do not cover the eyes. Both small chubby hands rest on the desk edge, one left and one right. Head about 55 percent of the picture height, everything fully inside the frame with a margin. The bottom of the picture cuts exactly at the desk line, nothing below it, no desk drawn. Plain flat pure white background, no shadow, no text. Not pixel art, not 3D." "$MC/assets/style.png" "$d/base$i.png" & done; wait
	[ "$c" = 1 ] && mv "$d/base1.png" "$d/base.png"; ls "$d"/base*.png; }
_what(){ # 每一层要什么
	local d=$1 n=$2 S H T X; S=$(jq -r '.sleeve' "$d/spec.json"); H=$(jq -r '.hair' "$d/spec.json"); T=$(jq -r '.torso' "$d/spec.json"); X=$(jq -r --arg n "$n" '.layers[$n] // ""' "$d/spec.json")
	local F="No skin, no hair, no nose, no blush, no glasses." A="No torso, no hair, no head, no cape, nothing else." P="Same sleeve colours and same skin colour as in image 1; the arm is short, chubby and chibi."
	[ -n "$X" ] && { echo "ONLY this: $X. Complete, including parts hidden behind other things."; return; }
	case $n in
	face) echo "ONLY the bare head without any hair: face skin with the round blush and tiny nose, the whole skull as plain skin, neck excluded. NO eyes, NO eyebrows, NO mouth, no hair, no animal ears, no glasses, no accessories. The skin continues smoothly where eyes and hair were.";;
	front) echo "ONLY the front hair: the top of the head, the bangs and the side locks in front of the face and shoulders. Hair: $H. No accessories, no animal ears, no face, no skin, no back hair. The face opening is background.";;
	back) echo "ONLY the back hair behind head and body, as one complete continuous mass that also fills the area behind the face and neck. Hair: $H. No bangs, no front side locks, no face, no clothes, no accessories.";;
	body) echo "ONLY the torso with its clothes, neck included: $T. No head, no hair, no arms, no sleeves, no hands. Areas that were covered are completed.";;
	arms) echo "ONLY both arms from the shoulders down: $S, and both hands resting exactly as in image 1. $A";;
	expr-rest) echo "ONLY the facial features: both eyes complete with lashes and eyelid crease, both eyebrows, and the small mouth, exactly as in image 1. $F";;
	expr-closed) echo "ONLY the facial features redrawn as peacefully closed eyes: both eyes as soft downward-curved closed lash lines, both eyebrows, and the small mouth, exactly where they are in image 1. $F";;
	expr-happy) echo "ONLY the facial features redrawn as joyful: both eyes as upward-curved happy closed arcs with lashes, both eyebrows, and a small open smiling mouth, exactly where they are in image 1. $F";;
	expr-sad) echo "ONLY the facial features redrawn as sad and about to cry: both eyes open, looking down, glossy with a small tear at the lower lid, eyebrows raised at their inner ends, and a tiny wavy worried mouth, exactly where they are in image 1. $F";;
	eyewhite) echo "ONLY both eyes WITHOUT irises and pupils: the plain eye whites with soft top shadow, the thick upper lashes with outer flicks, the eyelid crease and the thin lower lash line. The place where iris and pupil were is plain eye white. No eyebrows, no mouth. $F";;
	iris) echo "ONLY the two irises with pupils and white highlights, each as one complete round iris, including the top part that the eyelid covered. No eye whites, no lashes, no skin, nothing else.";;
	wave) echo "ONLY one raised waving arm on the viewer's right side, in a new pose: the shoulder starts at the same place as in image 1, the sleeve ($S) covers the arm almost up to the wrist, only the wrist and a small chubby open palm with five short fingers show, palm just beside her cheek, right of the hair. $P $A";;
	hold) echo "ONLY both arms in a new pose: shoulders at the same places as in image 1, both sleeves ($S) bend towards the middle, and both small hands together hold a small cup in front of the chest just below the chin. $P $A";;
	cover) echo "ONLY both arms in a new pose: shoulders at the same places as in image 1, both forearms raised so that both hands and sleeves ($S) meet in front of the chin and mouth, fingertips just below the nose. $P $A";;
	think) echo "ONLY one arm on the viewer's right side in a new pose: the shoulder starts at the same place as in image 1, the sleeve ($S) bends up and the small hand touches the side of the chin with a curled index finger. $P $A";;
	esac; }
_list(){ jq -r '(["face","front","back","body","arms","expr-rest","expr-closed","expr-happy","expr-sad","eyewhite","iris","wave","hold","cover","think","small"] - (.skip // [])) + ((.layers // {}) | keys) | unique[]' "$1/spec.json"; }
_run(){ local d=$1 i=0 n; shift; for n in "$@"; do
	if [ "$n" = small ]; then _gen "$d" small "A brand-new tiny app icon of the SAME character as in image 1, head only, designed to stay readable at 24 pixels: front view, centred, filling the frame, big simple flat shapes, no thin lines, no small details, strong contrast, two very large dark eyes with one white dot each, simple hair that leaves the face open, keep only the one or two most recognisable features, a hint of the collar at the bottom. Flat pure green #00FF00 background, no text." "$d/base.png" "$d/layers/small.png" 1024x1024 1:1 &
	else _gen "$d" "$n" "Image 1 is a finished character illustration. Output ONE separated paint layer from it, exactly like an artist's layered source file: $(_what "$d" "$n") Keep the same canvas, the same position, scale, colours, line art and shading as in image 1, so the layer lines up when placed on top of image 1. Everything that does not belong to this layer is flat pure green #00FF00, with crisp clean edges, no shadow, no glow, no text." "$d/base.png" "$d/layers/$n.png" & fi
	i=$((i+1)); [ $((i%8)) = 0 ] && wait; done; wait; }
layers(){ local d=$(cd "$1" && pwd) bad; shift; mkdir -p "$d/layers"; local want=("$@"); [ ${#want[@]} = 0 ] && for n in $(_list "$d"); do [ -s "$d/layers/$n.png" ] || want+=("$n"); done
	_run "$d" "${want[@]}"; python3 "$MC/scripts/check.py" "$d" > "$d/check.txt"; bad=$(awk '$1=="重出"{print $2}' "$d/check.txt")
	if [ -n "$bad" ]; then mkdir -p "$d/failed"; for n in $bad; do [ -f "$d/layers/$n.png" ] && mv "$d/layers/$n.png" "$d/failed/$n.$(date +%s).png"; done; echo "重出 $bad" >> "$d/calls.log"; _run "$d" $bad; python3 "$MC/scripts/check.py" "$d" > "$d/check.txt"; fi
	cat "$d/check.txt"; echo "一共调用 $(grep -cE '成功|失败' "$d/calls.log") 次"; }
