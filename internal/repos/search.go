package repos

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/contentsearch"
)

// Search 在已有镜像或托管仓库的指定提交中搜索，不克隆、拉取或更新镜像记录。
func (s *Service) Search(ctx context.Context, projectID, commit string, opt contentsearch.Options) (apigen.ContentSearchResult, error) {
	ctx = browsing(ctx)
	var out apigen.ContentSearchResult
	if commit == "" {
		return out, invalid("commit 不能为空")
	}
	if err := validRepoPath(opt.Path, true); err != nil {
		return out, err
	}
	r, err := s.openSearch(ctx, projectID)
	if err != nil {
		return out, err
	}
	_, sha, err := s.resolveRef(ctx, r, commit)
	if err != nil {
		return out, err
	}
	if opt.Path != "" {
		entry, err := s.treeSelf(ctx, r.dir, sha, opt.Path)
		if err != nil {
			return out, err
		}
		if entry.Type != apigen.RepoEntryDir {
			return out, invalid("path 必须是目录")
		}
	}
	return s.searchCommit(ctx, r.dir, sha, opt)
}

// openRead 即使不触发拉取，也可能因地址变化删除镜像；这里只判断现有镜像是否仍属同一仓库。
func (s *Service) openSearch(ctx context.Context, projectID string) (repoRead, error) {
	prj, err := s.readProject(ctx, projectID)
	if err != nil {
		return repoRead{}, err
	}
	row, err := s.repoRow(ctx, projectID)
	if err != nil {
		return repoRead{}, err
	}
	_, ready, err := s.repoReadAt(prj, row)
	if err != nil {
		return repoRead{}, err
	}
	if !ready {
		return repoRead{}, errNotReady
	}
	if !prj.Hosted {
		sameURL := row.RemoteUrl != nil && repoKey(*row.RemoteUrl) == repoKey(*prj.RepoUrl)
		sameGitHub := row.GithubRepoID != nil && prj.GithubRepoID != nil && *row.GithubRepoID == *prj.GithubRepoID
		if !sameURL && !sameGitHub {
			return repoRead{}, errNotReady
		}
	}
	return repoRead{prj: prj, row: row, dir: s.dir(projectID)}, nil
}

func (s *Service) searchCommit(ctx context.Context, dir, sha string, opt contentsearch.Options) (apigen.ContentSearchResult, error) {
	// 单线程让 git 直接输出，不为并行归并缓存整份文件的命中；--max-count 只限制单个文件。
	maxCount := "--max-count=" + strconv.Itoa(opt.Limit+1)
	args := []string{"grep", maxCount, "--threads=1", "--no-color", "-n", "-I", "--column", "-z"}
	if !opt.Case {
		args = append(args, "-i")
	}
	if opt.Regex {
		args = append(args, "-E")
	} else {
		args = append(args, "-F")
	}
	args = append(args, "-e", opt.Query, sha, "--")
	if opt.Path != "" {
		args = append(args, literal(opt.Path))
	}
	var out apigen.ContentSearchResult
	for {
		p, err := s.startGit(ctx, gitRun{dir: dir, read: true}, args...)
		if err != nil {
			return out, err
		}
		c := contentsearch.New(opt.Limit)
		readErr := collectGrep(p.stdout, sha, c)
		result := c.Result()
		stop := result.Truncated || readErr != nil
		if stop {
			p.stop()
		}
		code, err := p.finish(stop, nil)
		if err != nil {
			return out, err
		}
		if err := ctx.Err(); err != nil {
			return out, err
		}
		if readErr != nil {
			return out, fmt.Errorf("git grep: %w", readErr)
		}
		if result.Truncated || code == 0 || code == 1 { // 1 表示没有命中
			return result, nil
		}
		stderr := strings.TrimSpace(p.tail.String())
		// Git 2.38 才加入 --max-count；旧版本仍按全局第 limit+1 行停止。
		if code == 129 && args[1] == maxCount && strings.Contains(stderr, "unknown option `max-count=") {
			args = slices.Delete(args, 1, 2)
			continue
		}
		if opt.Regex && strings.Contains(stderr, "-e option,") {
			return out, invalid("正则表达式不合法")
		}
		return out, fmt.Errorf("git grep: exit %d: %s", code, stderr)
	}
}

// -z 的记录是 <sha>:<路径> NUL <行> NUL <列> NUL <文本> LF；路径本身可含冒号和换行。
func collectGrep(stdout io.Reader, sha string, c *contentsearch.Collector) error {
	r := bufio.NewReaderSize(stdout, 2*pathMax)
	prefix := []byte(sha + ":")
	for {
		name, err := r.ReadSlice(0)
		if err == io.EOF && len(name) == 0 {
			return nil
		}
		if err != nil {
			return err
		}
		name, ok := bytes.CutPrefix(name[:len(name)-1], prefix)
		if !ok || len(name) == 0 {
			return errors.New("命中路径格式错误")
		}
		path := string(name)
		line, err := grepNumber(r)
		if err != nil {
			return err
		}
		col, err := grepNumber(r)
		if err != nil {
			return err
		}
		// 只保留足够截取前 MaxLineRunes 个码点的字节；超长行余下部分分段丢弃。
		text, err := r.ReadSlice('\n')
		if err != nil && err != bufio.ErrBufferFull {
			return err
		}
		if !c.Add(path, line, col, string(text[:min(len(text), contentsearch.MaxLineRunes*utf8.UTFMax)])) {
			return nil
		}
		for err == bufio.ErrBufferFull {
			_, err = r.ReadSlice('\n')
		}
		if err != nil {
			return err
		}
	}
}

func grepNumber(r *bufio.Reader) (int, error) {
	v, err := r.ReadSlice(0)
	if err != nil {
		return 0, err
	}
	n, err := strconv.Atoi(string(v[:len(v)-1]))
	if err != nil || n < 1 {
		return 0, errors.New("命中行列格式错误")
	}
	return n, nil
}
