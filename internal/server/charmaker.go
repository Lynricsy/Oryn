package server

import (
	"context"
	"errors"
	"time"

	"github.com/Lynricsy/Oryn/internal/agentcfg"
	"github.com/Lynricsy/Oryn/internal/charmaker"
	"github.com/Lynricsy/Oryn/internal/gate"
	"github.com/Lynricsy/Oryn/internal/memory/relayroute"
)

// imageRole 是全局 config.yml 里出图用的模型角色。
const imageRole = "image"

// setCharMaker 接上制作角色：出图由控制面直连，模型按全局 config.yml 的 image 角色取，凭据注入沿用守门人那套模型路由。
func (s *Server) setCharMaker(dataDir string, routes *relayroute.Router) error {
	var err error
	s.CharMaker, err = charmaker.New(charmaker.Config{
		Store: s.Store, Characters: s.Characters, DataDir: dataDir, Now: time.Now,
		Model: func(context.Context) (charmaker.Model, error) {
			b, _, err := s.Home.Get(agentcfg.ConfigFile)
			if err != nil {
				return charmaker.Model{}, err
			}
			refs, err := gate.ResolveModels(b, imageRole)
			if err != nil {
				return charmaker.Model{}, err
			}
			var errs []error
			for _, ref := range refs {
				forward, err := routes.Images(ref.Provider, ref.ID)
				if err == nil {
					return charmaker.Model{Provider: ref.Provider, ID: ref.ID, Forward: forward}, nil
				}
				errs = append(errs, err)
			}
			return charmaker.Model{}, errors.Join(errs...)
		},
		Changed: func(j charmaker.Job) {
			s.Hub.CharactersChanged(j.ID)
			if j.State == charmaker.Done {
				s.Hub.CharactersChanged("")
			}
		},
		Settled: s.Coord.CharacterSettled,
	})
	if err != nil {
		return err
	}
	s.Coord.SetCharacters(s.CharMaker, s.Characters)
	return nil
}
