package coord

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/characters"
	"github.com/Lynricsy/Oryn/internal/charmaker"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/library"
	"github.com/Lynricsy/Oryn/internal/threads"
	"github.com/Lynricsy/Oryn/internal/transcript"
)

// 制作角色的工具组（只给全局助手与 Bot）。make_character、change_character 与视图一样，调用本身就是一张给主人看的卡片：
// 卡片按任务 id 取进度，做好了在卡上看各种样子、换上。活在 internal/charmaker 里跑，需要 Bot 接着做时送一条自动消息。

const (
	ToolDraftCharacter     = "draft_character"
	ToolMakeCharacter      = transcript.ToolMakeCharacter
	ToolChangeCharacter    = transcript.ToolChangeCharacter
	ToolCharacterJob       = "character_job"
	ToolListMadeCharacters = "list_made_characters"
	ToolImportCharacter    = "import_character"
)

// referenceMax 是参考图的上限。
const referenceMax = 20 << 20

func isCharacterTool(n string) bool {
	switch n {
	case ToolDraftCharacter, ToolMakeCharacter, ToolChangeCharacter, ToolCharacterJob, ToolListMadeCharacters, ToolImportCharacter:
		return true
	}
	return false
}

// CodeAskFirst：主人点了现成的角色或真人，要先说明做不了、由他选了原创的再画。
const CodeAskFirst = "ask_owner_first"

func characterGuide() string {
	b, err := skillDocs.ReadFile("skilldocs/character.md")
	if err != nil {
		panic(err) // 编进程序里的文件
	}
	return strings.TrimSpace(string(b))
}

func characterToolDefs() []apigen.OmpFrame {
	list := func(item obj, desc string) obj { return obj{"type": "array", "items": item, "description": desc} }
	partID := "ears, tail, cape, ribbon, glasses, or a short lowercase name of your own (headphones, hat, lamp)."
	return []apigen.OmpFrame{
		tool(ToolDraftCharacter, "Draw one to three drafts of a character for the owner to choose from. Takes about a minute and returns the pictures; the owner does not see them until you ask with ask_owner. Returns jobId for make_character, the library path of each picture and what making the whole character will roughly cost.", obj{
			"briefs": list(object("", obj{
				"label": str("Two or three words for this take, in the owner's language."),
				"look":  str("Everything to be seen, in English: what it is, body, colours, face, clothes, props. An original design; no names of existing characters, people or brands."),
			}, "label", "look"), "One to three takes that clearly differ in silhouette, clothes or props."),
			"reference": str("Optional: the path of a picture the owner gave (~/library/…). Its features are used, not its style. The copy kept for this job is deleted when the character is done."),
			"named":     str("The existing character or real person the owner asked for in this request, by name or by an unmistakable description or picture. Empty when there is none."),
			"agreed":    boolean("Only with named: true once the owner, told that it cannot be drawn, has chosen an original character instead."),
		}, "briefs", "named"),
		tool(ToolMakeCharacter, "Make the draft the owner picked into an animated character. This call is a card in the conversation: it shows the progress, then the character with a button to put it on. Starts at once and takes four to six minutes; a message arrives when it needs you. Describe what the picked picture shows, in English.", obj{
			"jobId":     str("From draft_character."),
			"draft":     obj{"type": "integer", "minimum": 1, "maximum": 3, "description": "Which draft the owner picked, counted from 1."},
			"name":      str("The character's name, in the owner's language (at most 40 characters): \"耳机水獭\"."),
			"about":     str("One short sentence about it, in the owner's language."),
			"arm":       str("One arm: surface, colour, sleeve, cuff, and the kind of hand or paw."),
			"torso":     str("The torso with its clothes, without arms, sleeves, cape or scarf."),
			"face":      str("Only when the head is not a normal face: what the bare head is."),
			"frontHair": str("Bangs and side locks. Leave out when it has no hair."),
			"backHair":  str("The hair behind head and shoulders. Leave out when it has no hair."),
			"parts": list(object("", obj{
				"id":    str(partID),
				"what":  str("What this layer shows and what must not be on it."),
				"place": enum("Only for names of your own: head (default) or desk, standing beside it.", "head", "desk"),
			}, "id", "what"), "Every other separate thing in the picture (at most 8)."),
		}, "jobId", "draft", "name", "arm", "torso"),
		tool(ToolChangeCharacter, "Change something about a character made here. Only the layers you name are painted again; the rest stays exactly as it is. This call is a card like make_character's. The result is a new version; the owner decides whether to switch to it.", obj{
			"characterId": str("chr_…, from list_made_characters."),
			"version":     obj{"type": "integer", "minimum": 1, "description": "Start from this version; default the current one."},
			"title":       str("What changes, in a few words, in the owner's language: \"围巾换成红色\"."),
			"name":        str("A new name, only when the owner wants one."),
			"changes": list(object("", obj{
				"layer":  str("A layer from list_made_characters, or a new name to add something: " + partID),
				"change": str("For an existing layer: what to do to it, in English: \"Recolour the scarf to a warm brick red.\""),
				"now":    str("What the layer shows after the change (for something new: what it is), in English."),
				"place":  enum("Only when adding something with a name of your own.", "head", "desk"),
				"remove": boolean("Take this layer away."),
			}, "layer"), "One to eight changes."),
		}, "characterId", "title", "changes"),
		tool(ToolCharacterJob, "Look after a character that is being made: look returns it in several poses on light and dark for you to check; finish keeps it; redo paints the named layers again; accept leaves the layers that kept failing as they are, only when the owner said so; cancel stops it.", obj{
			"jobId":  str("chj_…"),
			"action": enum("What to do.", "look", "finish", "redo", "accept", "cancel"),
			"layers": list(object("", obj{
				"layer": str("The layer to paint again."),
				"note":  str("What was wrong and how it should be, in English."),
			}, "layer", "note"), "For redo. Without it, the layers that failed are tried again."),
		}, "jobId", "action"),
		tool(ToolListMadeCharacters, "List the characters made here, with the layers change_character can change and what each has cost.", obj{}),
		tool(ToolImportCharacter, "Add a finished layered character from a zip to the characters here. Always a new character, never a new version of an existing one; it costs nothing. The zip holds pack.json (layered format, version 2) and the png or webp images it names. A missing head portrait is made from the layers and an icon that sticks out of its circle is shrunk; anything else wrong rejects the whole zip and the error says what. To wear it, pass the returned characterId to "+ToolUpdateProfile+" as avatarCharacter.", obj{
			"path": str("The zip: a library file at the path list_files shows (~/library/shared/… or ~/library/threads/…), or one you wrote under ~/library/out/."),
		}, "path"),
	}
}

// SetCharacters 接上制作角色；须在服务对外可用之前调用。
func (s *Service) SetCharacters(m *charmaker.Maker, lib *characters.Service) {
	s.maker, s.characters = m, lib
}

func (s *Service) characterTool(ctx context.Context, c toolCtx) threads.HostToolResult {
	if c.Kind != threads.KindAssistant || s.maker == nil {
		return failResult(errf("unknown_tool", "no tool named %q", c.Name))
	}
	res, err := s.runCharacterTool(ctx, c)
	if c.Name != ToolListMadeCharacters {
		s.audit(ctx, c.Kind, c.ThreadID, c.OwnerTurn, c.Name, "", "", string(c.Args), err)
	}
	var e *charmaker.Error
	if errors.As(err, &e) {
		err = errf(e.Code, "%s%s", e.Message, characterHint[e.Code])
	}
	var bad *characters.Error
	if errors.As(err, &bad) {
		err = errf(CodeInvalid, "%s", bad.Message)
	}
	if err != nil {
		return failResult(err)
	}
	return res
}

// characterHint 接在错误后面，告诉 Bot 该怎么办。
var characterHint = map[string]string{
	charmaker.CodeRefused:        ". Do not reword it to get around this. Tell the owner it cannot be drawn and offer an original character instead; draw nothing until they agree.",
	charmaker.CodeNoImageService: ". Draw nothing. Tell the owner that making a character needs an image model, and where to set it: Settings → Models & roles, the \"image\" role (设置 → 模型与角色 里的 image), a model served through the OpenAI images API such as gpt-image. Until then the built-in characters can be used: the picker in this bot's settings (设置 → Bot).",
}

func (s *Service) runCharacterTool(ctx context.Context, c toolCtx) (threads.HostToolResult, error) {
	var none threads.HostToolResult
	bot := s.threadBotID(ctx, c.ThreadID)
	switch c.Name {
	case ToolDraftCharacter:
		return s.draftCharacter(ctx, c, bot)
	case ToolImportCharacter:
		return s.importCharacter(ctx, c)
	case ToolMakeCharacter:
		var a struct {
			JobID string `json:"jobId"`
			Draft int    `json:"draft"`
			charmaker.Spec
		}
		if err := decodeArgs(c.Args, &a); err != nil {
			return none, err
		}
		if err := s.ownJob(ctx, a.JobID, bot); err != nil {
			return none, err
		}
		j, err := s.maker.Make(ctx, a.JobID, a.Draft, a.Spec)
		if err != nil {
			return none, err
		}
		return s.characterCard(ctx, c, j, j.Name)
	case ToolChangeCharacter:
		var a struct {
			CharacterID string             `json:"characterId"`
			Version     int64              `json:"version"`
			Title       string             `json:"title"`
			Name        string             `json:"name"`
			Changes     []charmaker.Change `json:"changes"`
		}
		if err := decodeArgs(c.Args, &a); err != nil {
			return none, err
		}
		j, err := s.maker.Edit(ctx, charmaker.EditParams{BotID: bot, ThreadID: c.ThreadID, CharacterID: a.CharacterID, Version: a.Version, Name: a.Name, Changes: a.Changes})
		if err != nil {
			return none, err
		}
		title := strings.TrimSpace(a.Title)
		if title == "" {
			title = j.Name
		}
		return s.characterCard(ctx, c, j, title)
	case ToolCharacterJob:
		return s.characterJob(ctx, c, bot)
	}
	return s.listMadeCharacters(ctx)
}

// ownJob 核对这次活是这个 Bot 的。
func (s *Service) ownJob(ctx context.Context, id, bot string) error {
	j, err := s.maker.Get(ctx, id)
	if err != nil {
		return err
	}
	if j.BotID != bot {
		return errf(CodeNotFound, "character job %s not found", id)
	}
	return nil
}

func (s *Service) draftCharacter(ctx context.Context, c toolCtx, bot string) (threads.HostToolResult, error) {
	var none threads.HostToolResult
	var a struct {
		Briefs    []charmaker.Brief `json:"briefs"`
		Reference string            `json:"reference"`
		Named     string            `json:"named"`
		Agreed    bool              `json:"agreed"`
	}
	if err := decodeArgs(c.Args, &a); err != nil {
		return none, err
	}
	if named := strings.TrimSpace(a.Named); named != "" && !a.Agreed {
		return none, errf(CodeAskFirst, "nothing was drawn: %s cannot be made. Tell the owner so first and offer original characters in words with ask_owner; "+
			"draw only what they choose, then pass agreed", named)
	}
	if err := s.libraryReady(); err != nil {
		return none, err
	}
	p := charmaker.DraftParams{BotID: bot, ThreadID: c.ThreadID, Briefs: a.Briefs}
	if a.Reference != "" {
		orb, err := s.conversationOrb(ctx, c.ThreadID)
		if err != nil {
			return none, err
		}
		rc, _, err := s.libHost.Fetch(ctx, orb, strings.TrimSpace(a.Reference))
		if err != nil {
			return none, libErr(err)
		}
		p.Reference, err = io.ReadAll(io.LimitReader(rc, referenceMax+1))
		_ = rc.Close()
		if err != nil {
			return none, err
		}
		if len(p.Reference) > referenceMax {
			return none, errf(CodeInvalid, "the reference is larger than %d MiB", referenceMax>>20)
		}
	}
	j, drafts, err := s.maker.Draft(ctx, p)
	if err != nil {
		return none, err
	}
	type draft struct {
		Draft int    `json:"draft"`
		Label string `json:"label"`
		Path  string `json:"path,omitempty"`
		Error string `json:"error,omitempty"`
	}
	out := struct {
		JobID    string  `json:"jobId"`
		Drafts   []draft `json:"drafts"`
		Estimate string  `json:"estimate"`
	}{JobID: j.ID, Estimate: "unknown: the image model has no list price"}
	if usd, ok := s.maker.Estimate(ctx); ok {
		out.Estimate = fmt.Sprintf("about $%.1f for the whole character, once a draft is picked", usd)
	}
	res := threads.HostToolResult{}
	for i, d := range drafts {
		it := draft{Draft: i + 1, Label: a.Briefs[i].Label}
		if d == nil {
			it.Error = "this one could not be drawn"
			out.Drafts = append(out.Drafts, it)
			continue
		}
		f, err := s.lib.Put(ctx, library.PutParams{Name: fmt.Sprintf("draft-%s-%d.webp", strings.ToLower(j.ID[len(j.ID)-6:]), i+1), ThreadID: c.ThreadID, Scope: library.ScopeConversation, Source: library.SourceAssistant, R: bytes.NewReader(d)})
		if err != nil {
			return none, libErr(err)
		}
		it.Path = library.SandboxPath(f)
		out.Drafts = append(out.Drafts, it)
		res.Images = append(res.Images, threads.HostToolImage{MimeType: "image/webp", Data: base64.StdEncoding.EncodeToString(d)})
	}
	res.Text, res.Details = jsonText(out), out
	return res, nil
}

// importCharacter 把资料库里一个现成的角色包存成新角色；换上走 Bot 改自己头像的工具。
func (s *Service) importCharacter(ctx context.Context, c toolCtx) (threads.HostToolResult, error) {
	var none threads.HostToolResult
	var a struct {
		Path string `json:"path"`
	}
	if err := decodeArgs(c.Args, &a); err != nil {
		return none, err
	}
	if err := s.libraryReady(); err != nil {
		return none, err
	}
	rc, err := s.openReadable(ctx, c.ThreadID, strings.TrimSpace(a.Path))
	if err != nil {
		return none, err
	}
	data, err := io.ReadAll(io.LimitReader(rc, characters.MaxZipBytes+1))
	_ = rc.Close()
	if err != nil {
		return none, err
	}
	made, err := s.maker.Import(ctx, data)
	if err != nil {
		return none, err
	}
	out := struct {
		CharacterID string `json:"characterId"`
		Name        string `json:"name"`
		Version     int64  `json:"version"`
	}{made.ID, made.Pack.Name, made.Current}
	return threads.HostToolResult{Text: jsonText(out), Details: out}, nil
}

// characterCard 把开工的这次调用变成一张卡片。
func (s *Service) characterCard(ctx context.Context, c toolCtx, j charmaker.Job, title string) (threads.HostToolResult, error) {
	details := map[string]any{"characterJob": j.ID}
	if s.isMain(ctx, c.ThreadID) {
		id, delivery, err := s.deliverCard(ctx, c, title)
		if err != nil {
			slog.Warn("coord: 制作角色的卡片没有送达", "job", j.ID, "err", err)
		}
		details["messageId"], details["delivery"] = id, delivery
	}
	return threads.HostToolResult{
		Text:    fmt.Sprintf("Started %s; its card is in the conversation and shows the progress. End your turn: a message arrives when it is ready to check or needs a decision.", j.ID),
		Details: details,
	}, nil
}

func (s *Service) characterJob(ctx context.Context, c toolCtx, bot string) (threads.HostToolResult, error) {
	var none threads.HostToolResult
	var a struct {
		JobID  string           `json:"jobId"`
		Action string           `json:"action"`
		Layers []charmaker.Note `json:"layers"`
	}
	if err := decodeArgs(c.Args, &a); err != nil {
		return none, err
	}
	if err := s.ownJob(ctx, a.JobID, bot); err != nil {
		return none, err
	}
	var j charmaker.Job
	var err error
	switch a.Action {
	case "look":
		im, err := s.maker.Look(ctx, a.JobID)
		if err != nil {
			return none, err
		}
		return threads.HostToolResult{
			Text:   "Top row: resting, happy and waving, sad. Bottom row: eyes closed holding a cup, hand at the cheek, then the head and the icon at 48 and 24 pixels on light and on dark. Nothing below the desk line is ever seen.",
			Images: []threads.HostToolImage{{MimeType: "image/webp", Data: base64.StdEncoding.EncodeToString(im)}},
		}, nil
	case "finish":
		j, err = s.maker.Finish(ctx, a.JobID)
	case "redo":
		j, err = s.maker.Redo(ctx, a.JobID, a.Layers)
	case "accept":
		j, err = s.maker.Accept(ctx, a.JobID)
	case "cancel":
		j, err = s.maker.Cancel(ctx, a.JobID)
	default:
		return none, errf(CodeInvalid, "unknown action %q", a.Action)
	}
	if err != nil {
		return none, err
	}
	out := characterJobView(j)
	return threads.HostToolResult{Text: jsonText(out), Details: out}, nil
}

// madeCost 是一个角色的花费，给 Bot 看。
type madeCost struct {
	USD      float64 `json:"usd"`
	Pictures int64   `json:"pictures"`
	// Unpriced、Unknown 非零时 usd 不全。
	Unpriced int64 `json:"withoutPrice,omitempty"`
	Unknown  int64 `json:"unknownIfCharged,omitempty"`
}

type jobView struct {
	JobID       string   `json:"jobId"`
	State       string   `json:"state"`
	CharacterID *string  `json:"characterId,omitempty"`
	Version     *int64   `json:"version,omitempty"`
	Cost        madeCost `json:"cost"`
}

func characterJobView(j charmaker.Job) jobView {
	return jobView{JobID: j.ID, State: j.State, CharacterID: j.CharacterID, Version: j.Version, Cost: madeCost{j.Cost.USD, j.Cost.Images, j.Cost.Unpriced, j.Cost.Unknown}}
}

func (s *Service) listMadeCharacters(ctx context.Context) (threads.HostToolResult, error) {
	list, err := s.characters.List(ctx, false)
	if err != nil {
		return threads.HostToolResult{}, err
	}
	type made struct {
		ID      string            `json:"id"`
		Name    string            `json:"name"`
		Version int64             `json:"version"`
		WornBy  []string          `json:"wornByBots,omitempty"`
		Layers  map[string]string `json:"layers,omitempty"`
		Cost    *madeCost         `json:"cost,omitempty"`
	}
	out := struct {
		Characters []made `json:"characters"`
	}{Characters: []made{}}
	for _, c := range list {
		m := made{ID: c.ID, Name: c.Pack.Name, Version: c.Current, WornBy: c.Wearers}
		if src, err := s.characters.Source(ctx, c.ID, c.Current); err != nil {
			return threads.HostToolResult{}, err
		} else if src != nil {
			var spec charmaker.Spec
			if err := json.Unmarshal(src.Spec, &spec); err != nil {
				return threads.HostToolResult{}, err
			}
			m.Layers = spec.Describe()
		}
		if c.Cost != nil {
			m.Cost = &madeCost{c.Cost.USD, c.Cost.Images, c.Cost.Unpriced, c.Cost.Unknown}
		}
		out.Characters = append(out.Characters, m)
	}
	return threads.HostToolResult{Text: jsonText(out), Details: out}, nil
}

// CharacterSettled 在一次活需要 Bot 接着做时送消息到要求做它的对话。
func (s *Service) CharacterSettled(j charmaker.Job) {
	ctx := context.Background()
	what := "is ready to check"
	next := "Call character_job with action look and compare it with the draft the owner picked, then finish or redo. Not checked within ten minutes, it is kept as it is."
	switch j.State {
	case charmaker.Stuck:
		what = "needs the owner's decision"
		var why []string
		for _, p := range j.Problems {
			why = append(why, p.Layer+": "+p.Why)
		}
		next = "These layers failed three times:\n- " + strings.Join(why, "\n- ") + "\nAsk the owner with ask_owner: try them again (redo), leave it as it is (accept), or something else. Say in plain words what looks wrong."
	case charmaker.Failed:
		what = "could not be made"
		next = "Reason: " + j.Error + "\nTell the owner. If the image service refused the picture, say so and offer an original alternative; do not try to get around it."
	case charmaker.Done:
		what = "is done"
		next = "It was kept without your check. Tell the owner it is ready; they put it on with the button on the card."
	}
	text := fmt.Sprintf("[Oryn character %s · automatic] %s %s.\n%s", j.ID, jsonText(j.Name), what, next)
	kept := fmt.Sprintf("角色「%s」有进展，没有确认送到 Bot：可以直接问它做得怎么样了", j.Name)
	if s.st.OwnerEnglish(ctx) {
		kept = fmt.Sprintf("News about the character \"%s\" was not confirmed as delivered to the bot. Ask it how the character is coming along.", j.Name)
	}
	if _, err := s.autoDeliverFn(ctx, j.ThreadID, threads.AutoMessage{Text: text, Tag: ids.New("chn"), Key: fmt.Sprintf("character_%s_%d", j.ID, j.UpdatedAt), Kept: kept}, nil); err != nil {
		slog.Warn("coord: 制作角色的消息没有送达", "job", j.ID, "thread", j.ThreadID, "err", err)
	}
}
