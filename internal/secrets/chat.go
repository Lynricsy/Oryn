package secrets

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 对话密钥（chat secrets）：主人在输入框里粘贴的凭据。明文只经 REST 进控制面、以 Box 加密保存；消息里写作 @s:<id>，
// 控制面在把消息写给 agent 之前经 oryn_register_secret 把真值注册进 Core（见 threads.ChatSecrets 与 docs/protocol.md）。

// 对话密钥的作用域。
const (
	ChatScopeThread  = "thread"
	ChatScopeGlobal  = "global"
	ChatScopeProject = "project"
)

const (
	// ChatValueMax 是值的最大字符数（Unicode 码点）。
	ChatValueMax = 65536
	// ChatLabelMax 是种类名的最大字符数。
	ChatLabelMax = 64
	// chatIDTries 是生成线程级 id 时撞上已有 id 的重试次数（36^6 ≈ 21 亿，实际不会用满）。
	chatIDTries = 8
)

var (
	// ErrChatInvalid 是请求不合法（名字、作用域、缺字段、值为空或超长）；错误文本可以直接给客户端看。
	ErrChatInvalid = errors.New("对话密钥请求不合法")
	// ErrChatExists 是同名的命名密钥已存在且值不同（未要求覆盖）。
	ErrChatExists = errors.New("同名的对话密钥已存在")
	// ErrNoThread 是线程不存在。
	ErrNoThread = errors.New("线程不存在")
)

var (
	chatIDRe       = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	chatEphemeral  = regexp.MustCompile(`^e-[0-9a-z]{6}$`)
	chatIDInvalid  = regexp.MustCompile(`[^a-z0-9._-]+`)
	chatIDDashes   = regexp.MustCompile(`-{2,}`)
	chatMentionPfx = []byte("@s:")
	// chatMentionRe 对应 Core atoms/parse.ts 的 SECRET_MENTION_RE：
	//   /(^|[\s"'`(<=])@s:([a-z0-9][a-z0-9._-]{0,63})(?![a-z0-9._-])/g
	// RE2 没有否定前瞻：这里贪婪取完整段 id 字符，再丢掉超过 64 个字符的（与前瞻失败等价）。
	// 前导字符类按 JS 的 \s 展开（含 Unicode 空白）。
	chatMentionRe = regexp.MustCompile("(?:^|[\\t\\n\\v\\f\\r \\x{00a0}\\x{1680}\\x{2000}-\\x{200a}\\x{2028}\\x{2029}\\x{202f}\\x{205f}\\x{3000}\\x{feff}\"'`(<=])@s:([a-z0-9][a-z0-9._-]*)")
)

// NormalizeChatSecretID 把名字规范化为对话密钥 id，同 omp secrets/id.ts 的 normalizeSecretId：小写，`[^a-z0-9._-]+` → `-`，
// 合并连续 `-`，去首尾 `-._`，超过 64 时截断并再去尾部 `-._`；结果不合法时返回空串。
func NormalizeChatSecretID(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = chatIDInvalid.ReplaceAllString(s, "-")
	s = chatIDDashes.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-._")
	if len(s) > 64 {
		// 替换后只剩 ASCII，按字节截断即按字符截断
		s = strings.TrimRight(s[:64], "-._")
	}
	if !chatIDRe.MatchString(s) {
		return ""
	}
	return s
}

// ValidChatSecretID 判断 id 是否是合法的对话密钥 id。
func ValidChatSecretID(id string) bool { return chatIDRe.MatchString(id) }

// ChatMentions 取出文本里的 @s:<id>（去重、按首次出现的顺序）；规则同 Core 的 SECRET_MENTION_RE。
func ChatMentions(text string) []string {
	if !strings.Contains(text, string(chatMentionPfx)) {
		return nil
	}
	var out []string
	for _, m := range chatMentionRe.FindAllStringSubmatch(text, -1) {
		id := m[1]
		if len(id) > 64 {
			continue
		}
		dup := false
		for _, o := range out {
			if o == id {
				dup = true
				break
			}
		}
		if !dup {
			out = append(out, id)
		}
	}
	return out
}

// InertMentions 让文本里的 @s: 不再是密钥引用（写成 `@ s:`，读得出原意）。引用等于主人授权 agent 使用这把密钥，只有主人写的才算；
// agent 或外部写的文字拼进要发给 agent 的消息之前先经过这里。同 web 的 inert。
func InertMentions(text string) string { return strings.ReplaceAll(text, "@s:", "@ s:") }

// ChatMentionPrefix 是 @s: 的字节形式：调用方可先用 bytes.Contains 筛掉不含提及的帧，免得解析整条消息。
func ChatMentionPrefix() []byte { return chatMentionPfx }

// chatAAD 是对话密钥密文的附加数据：chat-secret/<scope>/<projectID 或空>/<id>。
func chatAAD(scope, projectID, id string) string {
	return "chat-secret/" + scope + "/" + projectID + "/" + id
}

// newEphemeralChatID 生成线程级 id：e- + 6 位 base36（同 omp generateEphemeralSecretId）。
func newEphemeralChatID() (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[3:]); err != nil {
		return "", err
	}
	n := uint64(b[3])<<32 | uint64(b[4])<<24 | uint64(b[5])<<16 | uint64(b[6])<<8 | uint64(b[7])
	s := strconv.FormatUint(n, 36)
	if len(s) > 6 {
		s = s[len(s)-6:]
	}
	return "e-" + strings.Repeat("0", 6-len(s)) + s, nil
}

// ChatMeta 是对话密钥的元数据（不含值）。
type ChatMeta struct {
	ID        string
	Scope     string
	ProjectID string
	ThreadID  string
	Label     string
	Length    int64
	CreatedAt int64
	UpdatedAt int64
	// Unreadable 为真表示保存的密文解不开，要主人重填或删除；只由 ListNamed 填写。
	Unreadable bool
}

// ChatCreate 是创建请求；空串表示没给。
type ChatCreate struct {
	Value     string
	Scope     string
	Name      string
	ProjectID string
	ThreadID  string
	Label     string
	Overwrite bool
}

// ChatValue 是要注册给 Core 的一个对话密钥（明文；只在内存里经 agent 流发送）。
type ChatValue struct {
	ID        string
	Value     string
	Ephemeral bool
}

// ChatSecrets 是对话密钥库。
type ChatSecrets struct {
	st  *store.Store
	box *Box
	now func() time.Time
}

// NewChatSecrets 构造对话密钥库。
func NewChatSecrets(st *store.Store, box *Box) *ChatSecrets {
	return &ChatSecrets{st: st, box: box, now: time.Now}
}

func strOf(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func ptrOf(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func chatMetaOf(r db.ChatSecret) ChatMeta {
	return ChatMeta{
		ID: r.ID, Scope: r.Scope, ProjectID: strOf(r.ProjectID), ThreadID: strOf(r.ThreadID), Label: strOf(r.Label),
		Length: r.Length, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}

func (c *ChatSecrets) open(scope string, projectID *string, id string, sealed []byte) (string, error) {
	b, err := c.box.Open(chatAAD(scope, strOf(projectID), id), sealed)
	if err != nil {
		return "", fmt.Errorf("解密对话密钥 %s/%s: %w", scope, id, err)
	}
	return string(b), nil
}

func invalid(msg string) error { return fmt.Errorf("%w: %s", ErrChatInvalid, msg) }

// Create 保存一个对话密钥，或返回同值的已有密钥（reused = true）。
// 复用：同值的命名密钥（项目的先于全局；项目取 ProjectID，没给时取线程的项目）；作用域是 thread 时还有同线程、同值的线程级密钥。
// 给出的线程不可信时只复用在该线程里粘贴的线程级密钥（不可信线程解析不到别的，见 ThreadSecrets）。
// 命名密钥同名不同值：Overwrite 时覆盖值（保留 id），否则 ErrChatExists。
// 密文的附加数据一律按落库的行（作用域、行的 project_id、id）构造：请求里的 ProjectID 对 thread / global 作用域只用于复用查找。
func (c *ChatSecrets) Create(ctx context.Context, req ChatCreate) (ChatMeta, bool, error) {
	scope := req.Scope
	if scope == "" {
		scope = ChatScopeThread
	}
	if req.Value == "" {
		return ChatMeta{}, false, invalid("值不能为空")
	}
	length := utf8.RuneCountInString(req.Value)
	if length > ChatValueMax {
		return ChatMeta{}, false, invalid(fmt.Sprintf("值不能超过 %d 个字符", ChatValueMax))
	}
	label := strings.TrimSpace(req.Label)
	if utf8.RuneCountInString(label) > ChatLabelMax {
		return ChatMeta{}, false, invalid(fmt.Sprintf("label 不能超过 %d 个字符", ChatLabelMax))
	}
	var id string
	switch scope {
	case ChatScopeThread:
	case ChatScopeGlobal, ChatScopeProject:
		if strings.TrimSpace(req.Name) == "" {
			return ChatMeta{}, false, invalid("global / project 作用域必须给 name")
		}
		if id = NormalizeChatSecretID(req.Name); id == "" {
			return ChatMeta{}, false, invalid("name 规范化后为空或不合法（只能含 a-z、0-9、.、_、-，最长 64）")
		}
		if chatEphemeral.MatchString(id) {
			return ChatMeta{}, false, invalid("name 不能形如 e-xxxxxx（保留给线程级密钥）")
		}
		if scope == ChatScopeProject && req.ProjectID == "" {
			return ChatMeta{}, false, invalid("project 作用域必须给 projectId")
		}
	default:
		return ChatMeta{}, false, invalid("scope 必须是 thread、global 或 project")
	}
	var (
		out    db.ChatSecret
		reused bool
	)
	now := c.now().UnixMilli()
	err := c.st.Tx(ctx, func(q *db.Queries) error {
		if req.ProjectID != "" {
			if _, err := q.GetProject(ctx, req.ProjectID); errors.Is(err, sql.ErrNoRows) {
				return ErrNoProject
			} else if err != nil {
				return err
			}
		}
		reuseProject, untrusted := req.ProjectID, false
		if req.ThreadID != "" {
			th, err := q.GetThreadForChatSecret(ctx, req.ThreadID)
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNoThread
			} else if err != nil {
				return err
			}
			if reuseProject == "" {
				reuseProject = strOf(cmp.Or(th.ProjectID, th.SpaceProjectID))
			}
			untrusted = th.Untrusted
		}
		found, ok, err := c.findSame(ctx, q, req.Value, int64(length), reuseProject, req.ThreadID, scope == ChatScopeThread, untrusted)
		if err != nil {
			return err
		}
		if ok {
			out, reused = found, true
			return nil
		}
		var projectID *string
		if scope == ChatScopeProject {
			projectID = &req.ProjectID
		}
		if scope != ChatScopeThread {
			old, err := q.GetChatSecret(ctx, db.GetChatSecretParams{Scope: scope, ProjectID: projectID, ID: id})
			switch {
			case err == nil:
				if !req.Overwrite {
					return ErrChatExists
				}
				sealed, err := c.box.Seal(chatAAD(old.Scope, strOf(old.ProjectID), old.ID), []byte(req.Value))
				if err != nil {
					return err
				}
				if err := q.UpdateChatSecretValue(ctx, db.UpdateChatSecretValueParams{
					ValueEnc: sealed, Length: int64(length), Label: ptrOf(label), UpdatedAt: now,
					Scope: scope, ProjectID: projectID, ID: id,
				}); err != nil {
					return err
				}
				old.ValueEnc, old.Length, old.Label, old.UpdatedAt = nil, int64(length), ptrOf(label), now
				out = old
				return nil
			case !errors.Is(err, sql.ErrNoRows):
				return err
			}
		} else {
			if id, err = c.freeEphemeralID(ctx, q); err != nil {
				return err
			}
		}
		sealed, err := c.box.Seal(chatAAD(scope, strOf(projectID), id), []byte(req.Value))
		if err != nil {
			return err
		}
		var threadID *string
		if scope == ChatScopeThread {
			threadID = ptrOf(req.ThreadID)
		}
		row := db.InsertChatSecretParams{
			ID: id, Scope: scope, ProjectID: projectID, ThreadID: threadID, Label: ptrOf(label),
			Pasted: threadID != nil, ValueEnc: sealed, Length: int64(length), CreatedAt: now, UpdatedAt: now,
		}
		if err := q.InsertChatSecret(ctx, row); err != nil {
			return err
		}
		out = db.ChatSecret{
			ID: id, Scope: scope, ProjectID: projectID, ThreadID: threadID, Label: row.Label, Pasted: row.Pasted,
			Length: row.Length, CreatedAt: now, UpdatedAt: now,
		}
		return nil
	})
	c.st.SecretsRev.Add(1)
	if err != nil {
		return ChatMeta{}, false, err
	}
	return chatMetaOf(out), reused, nil
}

// findSame 找同值的已有密钥：项目的命名密钥 → 全局 → （allowThread 时）同线程的线程级密钥。先按长度筛候选再逐个解密比较。
// untrusted（线程不可信）时只看在该线程里粘贴的线程级密钥。
func (c *ChatSecrets) findSame(ctx context.Context, q *db.Queries, value string, length int64, projectID, threadID string, allowThread, untrusted bool) (db.ChatSecret, bool, error) {
	var tid *string
	if allowThread {
		tid = ptrOf(threadID)
	}
	rows, err := q.ListChatSecretsOfLength(ctx, db.ListChatSecretsOfLengthParams{Length: length, ProjectID: ptrOf(projectID), ThreadID: tid})
	if err != nil {
		return db.ChatSecret{}, false, err
	}
	best, bestRank := db.ChatSecret{}, -1
	for _, r := range rows {
		if untrusted && (r.Scope != ChatScopeThread || !r.Pasted) {
			continue
		}
		rank := chatRankCreate(r.Scope)
		if bestRank >= 0 && rank >= bestRank {
			continue
		}
		v, err := c.open(r.Scope, r.ProjectID, r.ID, r.ValueEnc)
		if err != nil {
			slog.Warn("secrets: 解密对话密钥失败", "scope", r.Scope, "id", r.ID, "err", err)
			continue
		}
		if subtle.ConstantTimeCompare([]byte(v), []byte(value)) == 1 {
			best, bestRank = r, rank
		}
	}
	if bestRank < 0 {
		return db.ChatSecret{}, false, nil
	}
	best.ValueEnc = nil
	return best, true, nil
}

// chatRankCreate 是复用时的优先级（小者优先）：项目 → 全局 → 线程级。
func chatRankCreate(scope string) int {
	switch scope {
	case ChatScopeProject:
		return 0
	case ChatScopeGlobal:
		return 1
	default:
		return 2
	}
}

// chatRankResolve 是解析 @s:<id> 时的优先级（小者优先）：线程级 → 项目 → 全局（同 docs/protocol.md「对话密钥」）。
func chatRankResolve(scope string) int {
	switch scope {
	case ChatScopeThread:
		return 0
	case ChatScopeProject:
		return 1
	default:
		return 2
	}
}

// freeEphemeralID 生成一个尚未被占用的线程级 id。
func (c *ChatSecrets) freeEphemeralID(ctx context.Context, q *db.Queries) (string, error) {
	for range chatIDTries {
		id, err := newEphemeralChatID()
		if err != nil {
			return "", err
		}
		_, err = q.GetChatSecret(ctx, db.GetChatSecretParams{Scope: ChatScopeThread, ID: id})
		if errors.Is(err, sql.ErrNoRows) {
			return id, nil
		} else if err != nil {
			return "", err
		}
	}
	return "", errors.New("生成对话密钥 id 失败：多次撞上已有 id")
}

// ListNamed 返回命名密钥（全局，加上 projectID 的项目密钥），按更新时间降序；逐条试解密，解不开的标为 Unreadable。
func (c *ChatSecrets) ListNamed(ctx context.Context, projectID string) ([]ChatMeta, error) {
	rows, err := c.st.Reader().ListNamedChatSecrets(ctx, ptrOf(projectID))
	if err != nil {
		return nil, err
	}
	out := make([]ChatMeta, 0, len(rows))
	for _, r := range rows {
		out = append(out, ChatMeta{
			ID: r.ID, Scope: r.Scope, ProjectID: strOf(r.ProjectID), ThreadID: strOf(r.ThreadID), Label: strOf(r.Label),
			Length: r.Length, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
			Unreadable: !c.box.Readable(chatAAD(r.Scope, strOf(r.ProjectID), r.ID), r.ValueEnc),
		})
	}
	return out, nil
}

// ChatRevoked 是删除一个对话密钥后受影响的线程：它对该 id 的引用原先解析到被删的那一行。
type ChatRevoked struct {
	ThreadID string
	// Fallback 为真：同 id 在该线程仍能解析到别的行（如删了项目密钥、还有同 id 的全局密钥），引用保留，应注册新值；
	// 为假：引用已删除，之后不再注册。
	Fallback bool
}

// chatRefThread 是引用某个 id 的线程。
type chatRefThread struct {
	threadID, projectID string
	untrusted           bool
}

// resolveRow 按解析规则（线程级 → 项目 → 全局）在 rows 里给线程选一行，返回下标；没有时 -1。
// checkTrust 为真时不可信线程只认在该线程里粘贴的线程级密钥（同 ListThreadChatSecrets）。
func resolveRow(rows []db.ListChatSecretsByIDRow, th chatRefThread, checkTrust bool) int {
	best := -1
	for i, r := range rows {
		ok := false
		switch r.Scope {
		case ChatScopeThread:
			ok = strOf(r.ThreadID) == th.threadID && (!checkTrust || !th.untrusted || r.Pasted)
		case ChatScopeProject:
			ok = th.projectID != "" && strOf(r.ProjectID) == th.projectID && (!checkTrust || !th.untrusted)
		case ChatScopeGlobal:
			ok = !checkTrust || !th.untrusted
		}
		if ok && (best < 0 || chatRankResolve(r.Scope) < chatRankResolve(rows[best].Scope)) {
			best = i
		}
	}
	return best
}

// Delete 删除一个对话密钥；不存在时 ok = false。scope 为 project 时 projectID 必填（调用方校验）。
// 同一事务里找出引用曾解析到这一行的线程（不论信任，可能注册过的都算）：删除后同 id 解析不到别的行的，删掉引用。
// 返回这些线程，调用方据此让在线的 agent 注销（threads.Service.RevokeChatSecret）。
func (c *ChatSecrets) Delete(ctx context.Context, scope, projectID, id string) (bool, []ChatRevoked, error) {
	if scope != ChatScopeProject {
		projectID = ""
	}
	var (
		found   bool
		revoked []ChatRevoked
	)
	err := c.st.Tx(ctx, func(q *db.Queries) error {
		rows, err := q.ListChatSecretsByID(ctx, id)
		if err != nil {
			return err
		}
		target := -1
		for i, r := range rows {
			if r.Scope == scope && strOf(r.ProjectID) == projectID {
				target = i
			}
		}
		if target < 0 {
			return nil
		}
		found = true
		refs, err := q.ListChatSecretRefThreads(ctx, id)
		if err != nil {
			return err
		}
		rest := append(append([]db.ListChatSecretsByIDRow(nil), rows[:target]...), rows[target+1:]...)
		for _, ref := range refs {
			th := chatRefThread{threadID: ref.ThreadID, projectID: strOf(cmp.Or(ref.ProjectID, ref.SpaceProjectID)), untrusted: ref.Untrusted}
			if resolveRow(rows, th, false) != target {
				continue
			}
			fallback := resolveRow(rest, th, true) >= 0
			if !fallback {
				if err := q.DeleteThreadChatSecretRef(ctx, db.DeleteThreadChatSecretRefParams{ThreadID: ref.ThreadID, SecretID: id}); err != nil {
					return err
				}
			}
			revoked = append(revoked, ChatRevoked{ThreadID: ref.ThreadID, Fallback: fallback})
		}
		_, err = q.DeleteChatSecret(ctx, db.DeleteChatSecretParams{Scope: scope, ProjectID: ptrOf(projectID), ID: id})
		return err
	})
	if err != nil {
		return false, nil, err
	}
	return found, revoked, nil
}

// ThreadSecrets 先把 mentions（消息里的 @s:<id>）里能解析的记入线程的引用，再返回线程全部引用的明文（按引用时间，同一时刻按 id）。
// 解析顺序：本线程的线程级密钥（未绑定的绑定到本线程；属于别的线程的忽略）→ 线程项目的项目密钥 → 全局密钥。
// Space 的协调线程自己没有项目，取 spaces.project_id。
// 信任检查在 SQL 里（ListChatSecretCandidates / ListThreadChatSecrets）：线程不可信（threads.untrusted 或所在 orb 的
// orbs.untrusted）时只解析创建时就绑定本线程的线程级密钥（pasted），命名密钥与未绑定的不解析、不绑定、不返回。
// 稳态（提到的都已引用过）只读不写；解密失败的跳过并记日志（日志里没有值）。
func (c *ChatSecrets) ThreadSecrets(ctx context.Context, threadID string, mentions []string) ([]ChatValue, error) {
	rows, err := c.st.Reader().ListThreadChatSecrets(ctx, threadID)
	if err != nil {
		return nil, err
	}
	var fresh []string
	for _, id := range mentions {
		if !chatIDRe.MatchString(id) || refHas(rows, id) {
			continue
		}
		fresh = append(fresh, id)
	}
	if len(fresh) > 0 {
		added, err := c.addRefs(ctx, threadID, fresh)
		if err != nil {
			return nil, err
		}
		if added {
			if rows, err = c.st.Reader().ListThreadChatSecrets(ctx, threadID); err != nil {
				return nil, err
			}
		}
	}
	vals, _ := c.pickValues(threadID, rows)
	return vals, nil
}

// ThreadSecretsStrict 返回线程已引用的全部对话密钥的明文，只读；任一条解密失败就返回错误（错误里只有 id）。供漏掉一个值
// 就会泄露明文的调用方使用。
func (c *ChatSecrets) ThreadSecretsStrict(ctx context.Context, threadID string) ([]ChatValue, error) {
	rows, err := c.st.Reader().ListThreadChatSecrets(ctx, threadID)
	if err != nil {
		return nil, err
	}
	return c.pickValues(threadID, rows)
}

// NamedStrict 返回全部命名密钥（全局与每个项目的）的明文，只读，不记引用；任一条解密失败就返回错误（错误里只有 id）。只供
// 遮盖文本里的明文使用：不按项目筛，不能拿来注册给线程。
func (c *ChatSecrets) NamedStrict(ctx context.Context) ([]ChatValue, error) {
	rows, err := c.st.Reader().ListNamedChatSecretValues(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]ChatValue, 0, len(rows))
	var failed error
	for _, r := range rows {
		v, err := c.open(r.Scope, r.ProjectID, r.ID, r.ValueEnc)
		if err != nil {
			slog.Warn("secrets: 解密对话密钥失败", "scope", r.Scope, "project", strOf(r.ProjectID), "id", r.ID, "err", err)
			failed = errors.Join(failed, err)
			continue
		}
		out = append(out, ChatValue{ID: r.ID, Value: v})
	}
	return out, failed
}

func refHas(rows []db.ListThreadChatSecretsRow, id string) bool {
	for _, r := range rows {
		if r.ID == id {
			return true
		}
	}
	return false
}

// addRefs 解析 ids 并记入线程引用（未绑定的线程级密钥绑定到本线程）；返回是否记入了任何一条。
func (c *ChatSecrets) addRefs(ctx context.Context, threadID string, ids []string) (bool, error) {
	cands, err := c.st.Reader().ListChatSecretCandidates(ctx, db.ListChatSecretCandidatesParams{Ids: ids, ThreadID: &threadID})
	if err != nil {
		return false, err
	}
	if len(cands) == 0 {
		return false, nil
	}
	best := make(map[string]db.ChatSecret, len(ids))
	for _, r := range cands {
		if b, ok := best[r.ID]; !ok || chatRankResolve(r.Scope) < chatRankResolve(b.Scope) {
			best[r.ID] = r
		}
	}
	added := false
	now := c.now().UnixMilli()
	err = c.st.Tx(ctx, func(q *db.Queries) error {
		for _, id := range ids {
			r, ok := best[id]
			if !ok {
				continue
			}
			if r.Scope == ChatScopeThread && r.ThreadID == nil {
				n, err := q.BindChatSecret(ctx, db.BindChatSecretParams{ThreadID: &threadID, ID: id})
				if err != nil {
					return err
				}
				if n == 0 {
					// 读候选之后被别的线程抢先绑定：不属于本线程，忽略
					continue
				}
			}
			if err := q.InsertThreadChatSecretRef(ctx, db.InsertThreadChatSecretRefParams{ThreadID: threadID, SecretID: id, CreatedAt: now}); err != nil {
				return err
			}
			added = true
		}
		return nil
	})
	return added, err
}

// pickValues 对每个引用取优先级最高的候选并解密（保持 rows 的引用顺序）。解密失败的记日志并跳过，其余照常返回，同时返回
// 遇到的错误；能容忍缺失的调用方忽略它。
func (c *ChatSecrets) pickValues(threadID string, rows []db.ListThreadChatSecretsRow) ([]ChatValue, error) {
	if len(rows) == 0 {
		return nil, nil
	}
	pick := make(map[string]db.ListThreadChatSecretsRow, len(rows))
	order := make([]string, 0, len(rows))
	for _, r := range rows {
		b, ok := pick[r.ID]
		if !ok {
			order = append(order, r.ID)
		}
		if !ok || chatRankResolve(r.Scope) < chatRankResolve(b.Scope) {
			pick[r.ID] = r
		}
	}
	out := make([]ChatValue, 0, len(order))
	var failed error
	for _, id := range order {
		r := pick[id]
		v, err := c.open(r.Scope, r.ProjectID, r.ID, r.ValueEnc)
		if err != nil {
			slog.Warn("secrets: 解密对话密钥失败", "thread", threadID, "scope", r.Scope, "id", r.ID, "err", err)
			failed = errors.Join(failed, err)
			continue
		}
		out = append(out, ChatValue{ID: r.ID, Value: v, Ephemeral: r.Scope == ChatScopeThread})
	}
	return out, failed
}
