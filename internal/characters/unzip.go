package characters

import (
	"archive/zip"
	"bytes"
	"errors"
	"io"
	"io/fs"
	"path"
	"strings"
)

const (
	// MaxZipBytes 是导入的 zip 的上限：全部图片、角色包 JSON，再留一点余量。
	MaxZipBytes   = MaxPackBytes + maxJSONBytes + 1<<19
	maxZipEntries = 400
	packName      = "pack.json"
)

// Unzip 读出一个现成的角色包：`pack.json`（格式第 2 版）和它用到的 png / webp，可以整个套在一层文件夹里。
// 图片字段写图片在包里的相对路径，返回的 files 以它为键；没用到的文件不读。avatar.head 可以不写，由调用方补上。
func Unzip(data []byte) (*Pack, map[string][]byte, error) {
	if len(data) > MaxZipBytes {
		return nil, nil, invalid("the zip exceeds %d bytes", MaxZipBytes)
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, nil, invalid("the file is not a readable zip")
	}
	if len(zr.File) > maxZipEntries {
		return nil, nil, invalid("the zip has more than %d entries", maxZipEntries)
	}
	entries, root := map[string]*zip.File{}, ""
	found := false
	for _, f := range zr.File {
		name := strings.TrimSuffix(f.Name, "/")
		if !fs.ValidPath(name) || strings.Contains(name, `\`) {
			return nil, nil, invalid("bad path %q in the zip", f.Name)
		}
		if f.FileInfo().IsDir() {
			continue
		}
		if !f.Mode().IsRegular() {
			return nil, nil, invalid("%q in the zip is not a regular file", f.Name)
		}
		if entries[name] != nil {
			return nil, nil, invalid("%q is in the zip twice", f.Name)
		}
		entries[name] = f
		if dir, base := path.Split(name); base == packName && strings.Count(dir, "/") < 2 {
			if found {
				return nil, nil, invalid("the zip has more than one %s", packName)
			}
			root, found = dir, true
		}
	}
	if !found {
		return nil, nil, invalid("%s is missing: it must be at the top of the zip or in its only folder", packName)
	}
	raw, err := unpack(entries[root+packName], maxJSONBytes)
	if err != nil {
		return nil, nil, err
	}
	p, err := decodePack(raw)
	if err != nil {
		return nil, nil, err
	}
	headless := p.Avatar.Head == ""
	if headless {
		p.Avatar.Head = packName // 只为通过「必须有」的检查
	}
	err = p.check()
	if headless {
		p.Avatar.Head = ""
	}
	if err != nil {
		return nil, nil, err
	}
	files, total, pixels := map[string][]byte{}, 0, 0
	err = p.images(func(name string) (string, error) {
		if files[name] != nil {
			return name, nil
		}
		if !fs.ValidPath(name) {
			return "", invalid("bad image path %q", name)
		}
		f := entries[root+name]
		if f == nil {
			return "", invalid("image %q is not in the zip", name)
		}
		b, err := unpack(f, MaxFileBytes)
		if err != nil {
			return "", err
		}
		im, err := checkImage(name, b)
		if err != nil {
			return "", err
		}
		total, pixels = total+len(b), pixels+im.Bounds().Dx()*im.Bounds().Dy()
		if total > MaxPackBytes || pixels > maxPixels {
			return "", invalid("the images add up to more than %d bytes or %d pixels", MaxPackBytes, maxPixels)
		}
		files[name] = b
		return name, nil
	})
	if err != nil {
		return nil, nil, err
	}
	return p, files, nil
}

// unpack 解出一个文件，最多 limit 字节；写在 zip 目录里的大小不可信。
func unpack(f *zip.File, limit int64) ([]byte, error) {
	r, err := f.Open()
	if err != nil {
		return nil, invalid("%q in the zip cannot be read", f.Name)
	}
	defer r.Close()
	b, err := io.ReadAll(io.LimitReader(r, limit+1))
	switch {
	case int64(len(b)) > limit:
		return nil, invalid("%q exceeds %d bytes", f.Name, limit)
	case errors.Is(err, zip.ErrChecksum), err != nil:
		return nil, invalid("%q in the zip is damaged", f.Name)
	}
	return b, nil
}
