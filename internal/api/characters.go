package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/characters"
	"github.com/Lynricsy/Oryn/internal/charmaker"
)

// CharactersDeps 是角色库的依赖。
type CharactersDeps struct {
	Service *characters.Service
	Maker   *charmaker.Maker
}

func (s *Server) charactersSvc(w http.ResponseWriter) (*characters.Service, bool) {
	if s.Characters == nil {
		WriteError(w, http.StatusNotImplemented, "not_implemented", "角色库未启用")
		return nil, false
	}
	return s.Characters.Service, true
}

func writeCharacterErr(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, characters.ErrNotFound) {
		WriteError(w, http.StatusNotFound, "not_found", "没有这个角色")
		return
	}
	writeErr(w, r, err)
}

func characterFileURL(id, sha string) string {
	return "/api/v1/characters/" + id + "/files/" + sha
}

func characterAvatarJSON(id string, p characters.Pack) apigen.CharacterAvatar {
	out := apigen.CharacterAvatar{Head: characterFileURL(id, p.Avatar.Head)}
	if p.Avatar.Small != "" {
		small := characterFileURL(id, p.Avatar.Small)
		out.Small = &small
	}
	return out
}

func characterJSON(c characters.Character) apigen.CharacterInfo {
	out := apigen.CharacterInfo{
		ID: c.ID, Name: c.Pack.Name, About: nonEmpty(&c.Pack.About), Avatar: characterAvatarJSON(c.ID, c.Pack), Version: c.Current,
		WornBy: c.Wearers, CreatedAt: c.CreatedAt, UpdatedAt: c.UpdatedAt, DeletedAt: c.DeletedAt,
	}
	if c.Cost != nil {
		cost := characterCostJSON(charmaker.Cost(*c.Cost))
		out.Cost = &cost
	}
	if c.DeletedAt != nil {
		purge := *c.DeletedAt + characters.KeepDeleted.Milliseconds()
		out.PurgeAt = &purge
	}
	return out
}

// ListCharacters 对应 `GET characters`。
func (s *Server) ListCharacters(w http.ResponseWriter, r *http.Request, params apigen.ListCharactersParams) {
	svc, ok := s.charactersSvc(w)
	if !ok {
		return
	}
	list, err := svc.List(r.Context(), params.Deleted != nil && *params.Deleted)
	if err != nil {
		writeCharacterErr(w, r, err)
		return
	}
	out := apigen.CharacterList{Characters: make([]apigen.CharacterInfo, len(list))}
	for i, c := range list {
		out.Characters[i] = characterJSON(c)
	}
	WriteJSON(w, http.StatusOK, out)
}

// ImportCharacter 对应 `POST characters/import`：请求体就是角色包的 zip。
func (s *Server) ImportCharacter(w http.ResponseWriter, r *http.Request) {
	if s.Characters == nil || s.Characters.Maker == nil {
		WriteError(w, http.StatusNotImplemented, "not_implemented", "角色库未启用")
		return
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, characters.MaxZipBytes))
	var tooBig *http.MaxBytesError
	if errors.As(err, &tooBig) {
		WriteError(w, http.StatusRequestEntityTooLarge, "too_large", fmt.Sprintf("角色包超过 %.1f MiB", float64(characters.MaxZipBytes)/(1<<20)))
		return
	}
	if err != nil {
		WriteError(w, http.StatusBadRequest, "invalid_request", "读取请求体失败: "+err.Error())
		return
	}
	c, err := s.Characters.Maker.Import(r.Context(), data)
	var bad *characters.Error
	if errors.As(err, &bad) {
		WriteError(w, http.StatusBadRequest, "bad_character", bad.Message)
		return
	}
	if err != nil {
		writeCharacterErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, characterJSON(c))
}

// GetCharacter 对应 `GET characters/{id}`。
func (s *Server) GetCharacter(w http.ResponseWriter, r *http.Request, id apigen.CharacterIDPath, params apigen.GetCharacterParams) {
	svc, ok := s.charactersSvc(w)
	if !ok {
		return
	}
	c, err := svc.Get(r.Context(), id)
	if err != nil {
		writeCharacterErr(w, r, err)
		return
	}
	info := characterJSON(c)
	if params.Version != nil && *params.Version != c.Current {
		if c.Pack, err = svc.PackOf(r.Context(), id, *params.Version); err != nil {
			writeCharacterErr(w, r, err)
			return
		}
	}
	c.Pack.MapImages(func(sha string) string { return characterFileURL(id, sha) })
	pack, err := json.Marshal(c.Pack)
	if err != nil {
		writeCharacterErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, struct {
		Character apigen.CharacterInfo `json:"character"`
		Pack      json.RawMessage      `json:"pack"`
	}{info, pack})
}

// ListCharacterVersions 对应 `GET characters/{id}/versions`。
func (s *Server) ListCharacterVersions(w http.ResponseWriter, r *http.Request, id apigen.CharacterIDPath) {
	svc, ok := s.charactersSvc(w)
	if !ok {
		return
	}
	list, err := svc.Versions(r.Context(), id)
	if err != nil {
		writeCharacterErr(w, r, err)
		return
	}
	out := apigen.CharacterVersionList{Versions: make([]apigen.CharacterVersion, len(list))}
	for i, v := range list {
		out.Versions[i] = apigen.CharacterVersion{Version: v.Version, Avatar: characterAvatarJSON(id, v.Pack), CreatedAt: v.CreatedAt}
	}
	WriteJSON(w, http.StatusOK, out)
}

// DeleteCharacter 对应 `DELETE characters/{id}`。
func (s *Server) DeleteCharacter(w http.ResponseWriter, r *http.Request, id apigen.CharacterIDPath) {
	s.changeCharacter(w, r, func(svc *characters.Service) (characters.Character, error) { return svc.Delete(r.Context(), id) })
}

// RestoreCharacter 对应 `POST characters/{id}/restore`。
func (s *Server) RestoreCharacter(w http.ResponseWriter, r *http.Request, id apigen.CharacterIDPath) {
	s.changeCharacter(w, r, func(svc *characters.Service) (characters.Character, error) { return svc.Restore(r.Context(), id) })
}

// UseCharacterVersion 对应 `POST characters/{id}/versions/{version}/use`。
func (s *Server) UseCharacterVersion(w http.ResponseWriter, r *http.Request, id apigen.CharacterIDPath, version int64) {
	s.changeCharacter(w, r, func(svc *characters.Service) (characters.Character, error) {
		return svc.Use(r.Context(), id, version)
	})
}

func (s *Server) changeCharacter(w http.ResponseWriter, r *http.Request, op func(*characters.Service) (characters.Character, error)) {
	svc, ok := s.charactersSvc(w)
	if !ok {
		return
	}
	c, err := op(svc)
	if err != nil {
		writeCharacterErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, characterJSON(c))
}

// GetCharacterFile 对应 `GET characters/{id}/files/{sha256}`。存进来的只有完整解码过的 png / webp。
func (s *Server) GetCharacterFile(w http.ResponseWriter, r *http.Request, id apigen.CharacterIDPath, sha256 apigen.Sha256) {
	svc, ok := s.charactersSvc(w)
	if !ok {
		return
	}
	data, err := svc.File(id, sha256)
	if err != nil {
		writeCharacterErr(w, r, err)
		return
	}
	writePicture(w, data)
}

// writePicture 回一张内容不会变的图片。
func writePicture(w http.ResponseWriter, data []byte) {
	h := w.Header()
	h.Set("Content-Type", http.DetectContentType(data))
	h.Set("Content-Disposition", "inline")
	h.Set("Cache-Control", "private, max-age=31536000, immutable")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "sandbox")
	_, _ = w.Write(data)
}

func characterCostJSON(c charmaker.Cost) apigen.CharacterCost {
	out := apigen.CharacterCost{Usd: c.USD, Pictures: c.Images}
	if c.Unpriced > 0 {
		out.Unpriced = &c.Unpriced
	}
	if c.Unknown > 0 {
		out.Unknown = &c.Unknown
	}
	return out
}

func (s *Server) characterJob(w http.ResponseWriter, r *http.Request, fn func(*charmaker.Maker) (charmaker.Job, error)) {
	if s.Characters == nil || s.Characters.Maker == nil {
		WriteError(w, http.StatusNotImplemented, "not_implemented", "制作角色未启用")
		return
	}
	j, err := fn(s.Characters.Maker)
	if err != nil {
		writeMakerErr(w, r, err)
		return
	}
	out := apigen.CharacterJob{
		ID: j.ID, BotID: j.BotID, Name: j.Name, State: apigen.CharacterJobState(j.State), Edit: j.Edit, Done: j.Done, Total: j.Total,
		CharacterID: j.CharacterID, Version: j.Version, Cost: characterCostJSON(j.Cost), Error: nonEmpty(&j.Error), CreatedAt: j.CreatedAt, UpdatedAt: j.UpdatedAt,
	}
	if j.Waiting {
		out.Waiting = &j.Waiting
	}
	if j.Picture != "" {
		at := "/api/v1/character-jobs/" + j.ID + "/picture?v=" + j.Picture
		out.Picture = &at
	}
	if len(j.Problems) > 0 {
		var names []string
		for _, p := range j.Problems {
			if !slices.Contains(names, p.Layer) {
				names = append(names, p.Layer)
			}
		}
		out.Problems = names
	}
	WriteJSON(w, http.StatusOK, out)
}

// GetCharacterJob 对应 `GET character-jobs/{jobId}`。
func (s *Server) GetCharacterJob(w http.ResponseWriter, r *http.Request, id apigen.CharacterJobIDPath) {
	s.characterJob(w, r, func(m *charmaker.Maker) (charmaker.Job, error) { return m.Get(r.Context(), id) })
}

func writeMakerErr(w http.ResponseWriter, r *http.Request, err error) {
	var e *charmaker.Error
	if !errors.As(err, &e) {
		writeErr(w, r, err)
		return
	}
	status := http.StatusConflict
	if e.Code == charmaker.CodeNotFound {
		status = http.StatusNotFound
	}
	WriteError(w, status, e.Code, e.Message)
}

// GetCharacterJobPicture 对应 `GET character-jobs/{jobId}/picture`。
func (s *Server) GetCharacterJobPicture(w http.ResponseWriter, r *http.Request, id apigen.CharacterJobIDPath, _ apigen.GetCharacterJobPictureParams) {
	if s.Characters == nil || s.Characters.Maker == nil {
		WriteError(w, http.StatusNotImplemented, "not_implemented", "制作角色未启用")
		return
	}
	data, err := s.Characters.Maker.Picture(r.Context(), id)
	if err != nil {
		writeMakerErr(w, r, err)
		return
	}
	writePicture(w, data)
}

// CancelCharacterJob 对应 `POST character-jobs/{jobId}/cancel`。
func (s *Server) CancelCharacterJob(w http.ResponseWriter, r *http.Request, id apigen.CharacterJobIDPath) {
	s.characterJob(w, r, func(m *charmaker.Maker) (charmaker.Job, error) { return m.Cancel(r.Context(), id) })
}
