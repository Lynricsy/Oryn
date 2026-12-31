package charmaker

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// placeDesk 是放在台面上的东西；其余独有的部件都长在头上。
const (
	placeHead = "head"
	placeDesk = "desk"
)

// fixedLayers 是播放器和装包认得的可选图层，名字有固定的动法。
var fixedLayers = map[string]bool{"tail": true, "ears": true, "cape": true, "ribbon": true, "glasses": true}

// Part 是角色独有的一层。
type Part struct {
	// ID 是 tail、ears、cape、ribbon、glasses 之一，或自己起的名字。
	ID string `json:"id"`
	// What 是这一层画什么（英文，给图片模型）。
	What string `json:"what"`
	// Place 只对自己起名的有用：head（默认）或 desk。
	Place string `json:"place,omitempty"`
}

// Spec 是照着选中的草稿写下的角色说明，拆图层的提示词由它拼出。文字都是英文，给图片模型看；名字除外。
type Spec struct {
	Name  string `json:"name"`
	About string `json:"about,omitempty"`
	// Face 只在头不是普通的脸时给（茶壶、机器人）。
	Face string `json:"face,omitempty"`
	// FrontHair、BackHair 空 = 没有这一层。
	FrontHair string `json:"frontHair,omitempty"`
	BackHair  string `json:"backHair,omitempty"`
	Arm       string `json:"arm"`
	Torso     string `json:"torso"`
	Parts     []Part `json:"parts,omitempty"`
}

const (
	maxSpecText  = 900
	maxSpecParts = 8
	maxSpecName  = 40
)

var partRe = regexp.MustCompile(`^[a-z][a-z0-9-]{0,23}$`)

// Check 核对说明写全了没有。
func (s *Spec) Check() error {
	s.Name = strings.TrimSpace(s.Name)
	if s.Name == "" || utf8.RuneCountInString(s.Name) > maxSpecName {
		return fmt.Errorf("name is required, at most %d characters", maxSpecName)
	}
	for _, f := range []struct {
		name, v string
		need    bool
	}{{"arm", s.Arm, true}, {"torso", s.Torso, true}, {"face", s.Face, false}, {"frontHair", s.FrontHair, false}, {"backHair", s.BackHair, false}, {"about", s.About, false}} {
		if f.need && strings.TrimSpace(f.v) == "" {
			return fmt.Errorf("%s is required", f.name)
		}
		if utf8.RuneCountInString(f.v) > maxSpecText {
			return fmt.Errorf("%s is longer than %d characters", f.name, maxSpecText)
		}
	}
	if len(s.Parts) > maxSpecParts {
		return fmt.Errorf("at most %d parts", maxSpecParts)
	}
	seen := map[string]bool{}
	for i, p := range s.Parts {
		switch {
		case !partRe.MatchString(p.ID) || slices.Contains(coreLayers, p.ID):
			return fmt.Errorf("parts[%d].id must be tail, ears, cape, ribbon, glasses or a short lowercase name of its own", i)
		case seen[p.ID]:
			return fmt.Errorf("parts lists %s twice", p.ID)
		case strings.TrimSpace(p.What) == "" || utf8.RuneCountInString(p.What) > maxSpecText:
			return fmt.Errorf("parts[%d].what is required, at most %d characters", i, maxSpecText)
		case p.Place != "" && p.Place != placeHead && p.Place != placeDesk:
			return fmt.Errorf("parts[%d].place must be head or desk", i)
		}
		seen[p.ID] = true
	}
	return nil
}

// Layers 列出这个角色要画的全部图层。
func (s *Spec) Layers() []string {
	out := slices.DeleteFunc(slices.Clone(coreLayers), func(n string) bool {
		return n == "front" && s.FrontHair == "" || n == "back" && s.BackHair == ""
	})
	for _, p := range s.Parts {
		out = append(out, p.ID)
	}
	return out
}

func (s *Spec) part(id string) (Part, bool) {
	i := slices.IndexFunc(s.Parts, func(p Part) bool { return p.ID == id })
	if i < 0 {
		return Part{}, false
	}
	return s.Parts[i], true
}

// Describe 列出每一层画的是什么，给 Bot 挑要改哪一层。跟着别的图层走的（换姿势的手臂、小图标）不列。
func (s *Spec) Describe() map[string]string {
	out := map[string]string{}
	for _, n := range s.Layers() {
		if !isPose(n) && n != "small" {
			out[n] = s.what(n)
		}
	}
	return out
}
