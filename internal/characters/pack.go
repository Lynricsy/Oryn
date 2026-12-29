package characters

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"image"
	_ "image/png"
	"io"
	"math"
	"regexp"
	"strings"
	"unicode/utf8"

	_ "golang.org/x/image/webp"
)

// 大小上限。图片按「裁好、压缩过的图层」定，留了余量：实测一个角色的图片共 220–340 KB，全矢量的包 230–640 KB。
const (
	// MaxFileBytes 是一张图片的上限。
	MaxFileBytes = 1 << 20
	// MaxPackBytes 是一版角色全部图片加起来的上限。
	MaxPackBytes = 4 << 20
	// maxJSONBytes 是角色包 JSON（含矢量部件）的上限。
	maxJSONBytes = 1 << 20
	// maxSide、maxPixels 限制解码后占的内存：单张边长、一版合计。
	maxSide   = 2048
	maxPixels = 24 << 20
	// maxStillBytes 是头部特写的上限：它同时是 Bot 的 avatar_image（data URL 不超过 128 KiB）。
	maxStillBytes = 90 << 10

	maxParts      = 160
	maxNameRunes  = 40
	maxAboutRunes = 400
	// maxCoord 是画布坐标的绝对值上限（画布 340 × 216）。
	maxCoord = 2000
	maxMesh  = 24
	// maxLip 是唇线坐标的绝对值上限：再远就画到嘴的那块画布外面了。
	maxLip = 13
)

type point [2]float64

// UnmarshalJSON 要求正好两个数：标准库会把少写的补成 0。
func (p *point) UnmarshalJSON(raw []byte) error {
	var v []float64
	if err := json.Unmarshal(raw, &v); err != nil {
		return err
	}
	if len(v) != len(p) {
		return errors.New("a point needs exactly two numbers")
	}
	copy(p[:], v)
	return nil
}

type spring struct {
	Soft *float64 `json:"soft,omitempty"`
	K    *float64 `json:"k,omitempty"`
	Z    *float64 `json:"z,omitempty"`
	Idle *float64 `json:"idle,omitempty"`
}

type bend struct {
	From  point    `json:"from"`
	To    point    `json:"to"`
	Pow   *float64 `json:"pow,omitempty"`
	Drive string   `json:"drive,omitempty"`
	Gain  *float64 `json:"gain,omitempty"`
	Lift  *float64 `json:"lift,omitempty"`
	spring
}

type sheet struct {
	Y    point    `json:"y"`
	Wave *float64 `json:"wave,omitempty"`
	spring
}

// reach 让双手捧着的杯子跟着嘴走。
type reach struct {
	Near float64 `json:"near"`
	Far  float64 `json:"far"`
	Side float64 `json:"side"`
	Rim  triple  `json:"rim"`
	Cup  triple  `json:"cup"`
}

type triple [3]float64

// UnmarshalJSON 要求正好三个数，理由同 point。
func (p *triple) UnmarshalJSON(raw []byte) error {
	var v []float64
	if err := json.Unmarshal(raw, &v); err != nil {
		return err
	}
	if len(v) != len(p) {
		return errors.New("exactly three numbers are needed")
	}
	copy(p[:], v)
	return nil
}

func (r *reach) check() error {
	switch {
	case r.Near < 0 || r.Far <= r.Near:
		return errors.New("reach: far must be greater than near, and near at least 0")
	case r.Side < 0 || r.Side > 1 || r.Rim[2] < 0 || r.Rim[2] > 1:
		return errors.New("reach: side and the third number of rim go from 0 to 1")
	}
	return within(maxCoord, []float64{r.Far}, r.Rim[:], r.Cup[:])
}

// lip 是一种嘴型的唇线，每个数的含义见 format.ts 的 LipShape。
type lip struct {
	Up     []float64 `json:"up"`
	Lo     []float64 `json:"lo"`
	Mid    []float64 `json:"mid"`
	Tongue []float64 `json:"tongue"`
	W      float64   `json:"w"`
	Line   string    `json:"line"`
	Deep   string    `json:"deep"`
	Red    string    `json:"red"`
	Pink   string    `json:"pink"`
}

func (l lip) check() error {
	for _, f := range []struct {
		name string
		v    []float64
		n    int
	}{{"up", l.Up, 7}, {"lo", l.Lo, 5}, {"mid", l.Mid, 3}, {"tongue", l.Tongue, 3}} {
		if len(f.v) != f.n {
			return fmt.Errorf("%s needs exactly %d numbers", f.name, f.n)
		}
		if err := within(maxLip, f.v); err != nil {
			return fmt.Errorf("%s: %w", f.name, err)
		}
	}
	if l.W <= 0 || l.W > 4 {
		return errors.New("w must be above 0 and at most 4")
	}
	for _, c := range []string{l.Line, l.Deep, l.Red, l.Pink} {
		if !hexColor.MatchString(c) {
			return fmt.Errorf("%q is not a #rrggbb colour", c)
		}
	}
	return nil
}

type part struct {
	Box   [4]float64 `json:"box"`
	Img   string     `json:"img,omitempty"`
	SVG   string     `json:"svg,omitempty"`
	On    string     `json:"on,omitempty"`
	Depth *float64   `json:"depth,omitempty"`
	Bend  *bend      `json:"bend,omitempty"`
	Sheet *sheet     `json:"sheet,omitempty"`
	Mesh  *point     `json:"mesh,omitempty"`
	Pivot *point     `json:"pivot,omitempty"`
	Tip   *point     `json:"tip,omitempty"`
	Angle *float64   `json:"angle,omitempty"`
	Front bool       `json:"front,omitempty"`
	Rise  *float64   `json:"rise,omitempty"`
	Reach *reach     `json:"reach,omitempty"`
}

type rig struct {
	Neck  point    `json:"neck"`
	Face  point    `json:"face"`
	Eyes  [2]point `json:"eyes"`
	Brows [2]point `json:"brows"`
	Mouth point    `json:"mouth"`
	Look  *point   `json:"look,omitempty"`
}

type avatar struct {
	Small string `json:"small,omitempty"`
	Head  string `json:"head"`
}

// Pack 是角色包（格式第 2 版，字段见 web/src/components/character/layered/format.ts）。图片字段在传入时是文件名，
// 存下来的是 sha256，发给网页的是取图地址。
type Pack struct {
	V      int             `json:"v"`
	Name   string          `json:"name"`
	About  string          `json:"about,omitempty"`
	Rig    rig             `json:"rig"`
	Order  []string        `json:"order"`
	Parts  map[string]part `json:"parts"`
	Mouth  map[string]lip  `json:"mouth,omitempty"`
	Avatar avatar          `json:"avatar"`
}

// images 把包里每个图片字段换成 fn 的返回值。
func (p *Pack) images(fn func(string) (string, error)) error {
	for id, q := range p.Parts {
		if q.Img == "" {
			continue
		}
		v, err := fn(q.Img)
		if err != nil {
			return err
		}
		q.Img = v
		p.Parts[id] = q
	}
	for _, f := range []*string{&p.Avatar.Small, &p.Avatar.Head} {
		if *f == "" {
			continue
		}
		v, err := fn(*f)
		if err != nil {
			return err
		}
		*f = v
	}
	return nil
}

// MapImages 把包里每个图片字段（sha256）换成 fn 的返回值。
func (p *Pack) MapImages(fn func(sha string) string) {
	_ = p.images(func(sha string) (string, error) { return fn(sha), nil })
}

var (
	partID = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9:_-]{0,39}$`)
	// needed 是播放器离不开的部件。
	needed = []string{
		"body", "eye0:white", "eye0:iris", "eye0:lash", "eye0:closed", "eye1:white", "eye1:iris", "eye1:lash", "eye1:closed",
		"brow0", "brow1", "mouth:rest", "armL:rest", "armR:rest",
	}
	// slots 是播放器按动作放东西的位置，每个都要在 order 里出现一次。
	slots = []string{"@armsBack", "@armsFront", "@eyes", "@brows", "@mouth", "@desk"}
	// lipNames 是唇线认得的嘴型；写了 mouth 就必须有 rest。
	lipNames = set("rest open sad o yawn purse press")
	hexColor = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
	drives   = map[string]bool{"": true, "earL": true, "earR": true, "tail": true, "LR": true, "RR": true}
	hosts    = map[string]bool{"": true, "body": true, "head": true, "stage": true}
)

func invalid(format string, a ...any) error { return &Error{Message: fmt.Sprintf(format, a...)} }

// parsePack 读出并检查角色包的结构；不认识的字段一律拒绝。图片内容另由 checkImages 查。
func parsePack(raw []byte) (*Pack, error) {
	p, err := decodePack(raw)
	if err != nil {
		return nil, err
	}
	return p, p.check()
}

func decodePack(raw []byte) (*Pack, error) {
	if len(raw) > maxJSONBytes {
		return nil, invalid("the pack JSON exceeds %d bytes", maxJSONBytes)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var p Pack
	if err := dec.Decode(&p); err != nil {
		return nil, invalid("the pack is not valid: %v", err)
	}
	if dec.More() {
		return nil, invalid("the pack has trailing data")
	}
	return &p, nil
}

func (p *Pack) check() error {
	p.Name = strings.TrimSpace(p.Name)
	switch n := utf8.RuneCountInString(p.Name); {
	case p.V != 2:
		return invalid("unsupported format version %d", p.V)
	case n == 0 || n > maxNameRunes:
		return invalid("the name must have 1 to %d characters", maxNameRunes)
	case utf8.RuneCountInString(p.About) > maxAboutRunes:
		return invalid("the description is too long")
	case len(p.Parts) > maxParts:
		return invalid("too many parts (at most %d)", maxParts)
	case p.Avatar.Head == "":
		return invalid("avatar.head is required")
	}
	r := p.Rig
	for name, at := range map[string]point{"neck": r.Neck, "face": r.Face, "mouth": r.Mouth, "eyes": r.Eyes[0], "eyes ": r.Eyes[1], "brows": r.Brows[0], "brows ": r.Brows[1]} {
		if at == (point{}) {
			return invalid("rig.%s is missing", strings.TrimSpace(name))
		}
	}
	if err := within(maxCoord, r.Neck[:], r.Face[:], r.Eyes[0][:], r.Eyes[1][:], r.Brows[0][:], r.Brows[1][:], r.Mouth[:], r.Look.slice()); err != nil {
		return invalid("rig: %v", err)
	}
	for _, id := range needed {
		if _, ok := p.Parts[id]; !ok {
			return invalid("part %q is missing", id)
		}
	}
	for id, q := range p.Parts {
		if !partID.MatchString(id) {
			return invalid("bad part name %q", id)
		}
		if err := q.check(id); err != nil {
			return invalid("part %q: %v", id, err)
		}
	}
	if p.Mouth != nil {
		if _, ok := p.Mouth["rest"]; !ok {
			return invalid("mouth.rest is missing")
		}
	}
	for name, l := range p.Mouth {
		if !lipNames[name] {
			return invalid("mouth: unknown shape %q", name)
		}
		if err := l.check(); err != nil {
			return invalid("mouth.%s: %v", name, err)
		}
	}
	seen := map[string]bool{}
	for _, id := range p.Order {
		_, isPart := p.Parts[id]
		if seen[id] || !isPart && !strings.HasPrefix(id, "@") {
			return invalid("order: %q is unknown or repeated", id)
		}
		seen[id] = true
	}
	if !seen["body"] {
		return invalid("order: body is missing")
	}
	for _, s := range slots {
		if !seen[s] {
			return invalid("order: %s is missing", s)
		}
		delete(seen, s)
	}
	for id := range seen {
		if strings.HasPrefix(id, "@") {
			return invalid("order: unknown slot %q", id)
		}
	}
	return nil
}

func (q *part) check(id string) error {
	if q.Box[2] <= 0 || q.Box[3] <= 0 {
		return fmt.Errorf("the box is empty")
	}
	if (q.Img == "") == (q.SVG == "") {
		return fmt.Errorf("exactly one of img and svg is needed")
	}
	if !hosts[q.On] {
		return fmt.Errorf("unknown host %q", q.On)
	}
	if strings.HasPrefix(id, "arm") && (q.Pivot == nil || q.Tip == nil) {
		return fmt.Errorf("an arm needs pivot and tip")
	}
	if m := q.Mesh; m != nil {
		for _, v := range m {
			if v != math.Trunc(v) || v < 1 || v > maxMesh {
				return fmt.Errorf("the mesh must be 1 to %d cells", maxMesh)
			}
		}
	}
	if q.Reach != nil {
		if id != "arms:hold" {
			return errors.New("only arms:hold can have reach")
		}
		if err := q.Reach.check(); err != nil {
			return err
		}
	}
	nums := [][]float64{q.Box[:], q.Pivot.slice(), q.Tip.slice(), opt(q.Depth, q.Angle, q.Rise)}
	if b := q.Bend; b != nil {
		if !drives[b.Drive] {
			return fmt.Errorf("unknown drive %q", b.Drive)
		}
		nums = append(nums, b.From[:], b.To[:], opt(b.Pow, b.Gain, b.Lift), b.spring.values())
	}
	if s := q.Sheet; s != nil {
		nums = append(nums, s.Y[:], opt(s.Wave), s.spring.values())
	}
	if err := within(maxCoord, nums...); err != nil {
		return err
	}
	if q.SVG != "" {
		return checkSVG(q.SVG)
	}
	return nil
}

func (p *point) slice() []float64 {
	if p == nil {
		return nil
	}
	return p[:]
}

func (s spring) values() []float64 { return opt(s.Soft, s.K, s.Z, s.Idle) }

func opt(vs ...*float64) []float64 {
	var out []float64
	for _, v := range vs {
		if v != nil {
			out = append(out, *v)
		}
	}
	return out
}

func within(limit float64, lists ...[]float64) error {
	for _, l := range lists {
		for _, v := range l {
			if math.Abs(v) > limit {
				return fmt.Errorf("%v is out of range", v)
			}
		}
	}
	return nil
}

func set(s string) map[string]bool {
	out := map[string]bool{}
	for _, k := range strings.Fields(s) {
		out[k] = true
	}
	return out
}

var (
	svgTags  = set("g path ellipse circle rect line polyline polygon defs linearGradient radialGradient stop clipPath")
	svgAttrs = set(`id d fill fill-opacity fill-rule clip-rule clip-path stroke stroke-width stroke-linecap stroke-linejoin
		stroke-opacity stroke-dasharray stroke-miterlimit opacity transform cx cy r rx ry x y x1 x2 y1 y2 fx fy width height
		points offset stop-color stop-opacity gradientUnits gradientTransform spreadMethod clipPathUnits`)
	localRef = regexp.MustCompile(`^url\(#[A-Za-z_][\w-]*\)$`)
)

// checkSVG 只放行静态图形：白名单里的元素与属性，引用只能指向同一段里的 id。
func checkSVG(s string) error {
	dec := xml.NewDecoder(strings.NewReader("<svg>" + s + "</svg>"))
	depth := 0
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("the svg is not well formed: %w", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if depth++; depth == 1 {
				continue
			}
			if t.Name.Space != "" || !svgTags[t.Name.Local] {
				return fmt.Errorf("svg element <%s> is not allowed", t.Name.Local)
			}
			for _, a := range t.Attr {
				if a.Name.Space != "" || !svgAttrs[a.Name.Local] {
					return fmt.Errorf("svg attribute %q is not allowed", a.Name.Local)
				}
				if v := strings.TrimSpace(a.Value); strings.Contains(strings.ToLower(v), "url") && !localRef.MatchString(v) {
					return fmt.Errorf("svg attribute %q points outside the part", a.Name.Local)
				}
			}
		case xml.EndElement:
			if depth--; depth == 0 {
				// 外层 <svg> 只能在末尾关上：中途关上说明内容里有多出来的 </svg>
				if _, err := dec.Token(); err != io.EOF {
					return fmt.Errorf("the svg has content after its end")
				}
				return nil
			}
		case xml.CharData:
			if len(bytes.TrimSpace(t)) > 0 {
				return fmt.Errorf("text is not allowed in svg")
			}
		default:
			return fmt.Errorf("comments, directives and processing instructions are not allowed in svg")
		}
	}
}

// checkImage 完整解码一张图片。
func checkImage(name string, data []byte) (image.Image, error) {
	if len(data) > MaxFileBytes {
		return nil, invalid("image %q exceeds %d bytes", name, MaxFileBytes)
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || format != "png" && format != "webp" {
		return nil, invalid("image %q is not a png or webp", name)
	}
	if cfg.Width < 1 || cfg.Height < 1 || cfg.Width > maxSide || cfg.Height > maxSide {
		return nil, invalid("image %q is %d × %d; at most %d per side", name, cfg.Width, cfg.Height, maxSide)
	}
	im, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, invalid("image %q cannot be decoded", name)
	}
	return im, nil
}

// CheckPortrait 检查小头像：正方形，头完整地落在圆里（多数地方裁成圆形）。只看上面七成，肩膀和围巾本来就从下边出去。
func CheckPortrait(name string, im image.Image) error {
	b := im.Bounds()
	side := b.Dx()
	if side != b.Dy() {
		return invalid("%s must be square", name)
	}
	r := float64(side) / 2
	cut := 0
	for y := range side * 7 / 10 {
		for x := range side {
			dx, dy := float64(x)+.5-r, float64(y)+.5-r
			if dx*dx+dy*dy > r*r {
				if _, _, _, a := im.At(b.Min.X+x, b.Min.Y+y).RGBA(); a > 0x7fff {
					cut++
				}
			}
		}
	}
	// 边上的毛刺不算
	if cut*500 > side*side {
		return invalid("%s cuts off the ears, hat or hair: fit the whole head inside the circle", name)
	}
	return nil
}
