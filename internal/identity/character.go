package identity

import (
	"embed"
	"encoding/base64"
	"maps"
	"slices"
	"sync"
)

// characterFiles 是自带角色的静态小头像（128×128 WebP，文件名 = 角色 id），由 web/scripts/character-stills.ts 生成。
//
//go:embed characters/*.webp
var characterFiles embed.FS

// characterImages 是角色 id → 静态小头像的 data URL。
var characterImages = sync.OnceValue(func() map[string]string {
	out := map[string]string{}
	entries, err := characterFiles.ReadDir("characters")
	if err != nil {
		panic(err) // 内嵌目录，编译时就在
	}
	for _, e := range entries {
		data, err := characterFiles.ReadFile("characters/" + e.Name())
		if err != nil {
			panic(err)
		}
		out[e.Name()[:len(e.Name())-len(".webp")]] = "data:image/webp;base64," + base64.StdEncoding.EncodeToString(data)
	}
	return out
})

// DefaultCharacter 是主 Bot 没设过头像时的样子（白狐）。
const DefaultCharacter = "fox"

// Characters 是可用的角色 id（按字母序）。
func Characters() []string { return slices.Sorted(maps.Keys(characterImages())) }
