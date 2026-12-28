// 分享进来（M52）：iOS 分享扩展（web/src-tauri/ios/ShareExtension）与主 App 插件共用的纯逻辑。
// - 组容器（App Group `group.com.lynricsy.oryn`）里的偏好 `server` / `lang` / `targets` 与待处理分享 `intake/<id>/manifest.json`；
// - 落点快照（`listIntakeTargets` 的应答）、消息合成、扩展里三条出路的判定、请求的构造与应答的解析。
// 契约见 docs/protocol.md「M52：系统分享」的「iOS 分享扩展」节。
// 只依赖 Foundation（不引 UIKit / Security / Tauri）：Linux 上的 swift 也能编译、跑单测；取组容器与钥匙串在 IntakeGroup.swift。
// 本文件跟着 Shared/ 一起编进主 App、Notification Service Extension、分享扩展与 ci/ios-push-unit 的测试宿主。
import Foundation

#if canImport(FoundationNetworking)
  import FoundationNetworking
#endif

/// 组容器里的常量与通用规则。
enum Intake {
  static let appGroup = "group.com.lynricsy.oryn"
  /// 待处理分享：`<组容器>/intake/<id>/`。
  static let pendingDir = "intake"
  /// 扩展正在整理、还没决定出路的分享：`<组容器>/intake-staging/<id>/`（主 App 不扫描这里，决定出路后整个目录挪进 intake/）。
  static let stagingDir = "intake-staging"
  static let manifestName = "manifest.json"
  /// 一次分享至多几个文件（与服务端 `limits.maxFiles`、扩展的激活规则一致）。
  static let maxFiles = 20
  /// 扩展里直接发出的合计上限；超过就存成待处理，由主 App 上传。
  static let sendLimitBytes: Int64 = 50 << 20
  /// 待处理分享保留 7 天。
  static let keepMillis: Int64 = 7 * 24 * 60 * 60 * 1000
  /// 文件名（UTF-8）上限，与服务端净化后的上限一致。
  static let maxNameBytes = 200

  /// 新分享 id：`ios_` + 32 位十六进制，同时用作 `postThreadMessage` 的幂等键（`^[A-Za-z0-9_-]{8,64}$`）。
  static func newId() -> String {
    "ios_" + UUID().uuidString.replacingOccurrences(of: "-", with: "").lowercased()
  }

  static func validId(_ id: String) -> Bool {
    (8...64).contains(id.utf8.count)
      && id.utf8.allSatisfy { isAlnum($0) || $0 == UInt8(ascii: "-") || $0 == UInt8(ascii: "_") }
  }

  /// 与壳的 `deeplink::valid_thread_id` 同规则：`T-` + 36 个十六进制数字或 `-`。
  static func validThreadId(_ id: String) -> Bool {
    guard id.hasPrefix("T-") else { return false }
    let rest = id.utf8.dropFirst(2)
    return rest.count == 36 && rest.allSatisfy { isHex($0) || $0 == UInt8(ascii: "-") }
  }

  static func nowMillis() -> Int64 {
    Int64((Date().timeIntervalSince1970 * 1000).rounded())
  }

  /// 净化文件名：只取最后一段路径，去掉控制字符与 `/ \ :`，去掉首尾空白与开头的点；按字符边界截到 200 字节；
  /// 什么都不剩时为 `file`。
  static func safeFileName(_ raw: String) -> String {
    let last = raw.split(whereSeparator: { $0 == "/" || $0 == "\\" }).last.map(String.init) ?? ""
    var cleaned = String(
      String.UnicodeScalarView(
        last.unicodeScalars.filter { s in
          !(s.value < 0x20 || s.value == 0x7F || s == ":" || (0x80..<0xA0).contains(s.value))
        }))
    cleaned = cleaned.trimmingCharacters(in: .whitespacesAndNewlines)
    while cleaned.hasPrefix(".") { cleaned.removeFirst() }
    cleaned = cleaned.trimmingCharacters(in: .whitespacesAndNewlines)
    var out = ""
    var bytes = 0
    for ch in cleaned {
      let n = String(ch).utf8.count
      if bytes + n > maxNameBytes { break }
      out.append(ch)
      bytes += n
    }
    return out.isEmpty ? "file" : out
  }

  /// 同一目录里不重名：已有同名时改成「名字 (1).扩展名」「名字 (2).扩展名」……（大小写不敏感，文件系统通常如此）。
  static func uniqueName(_ name: String, taken: Set<String>) -> String {
    let lowered = Set(taken.map { $0.lowercased() })
    guard lowered.contains(name.lowercased()) else { return name }
    let dot = name.lastIndex(of: ".").flatMap { $0 == name.startIndex ? nil : $0 }
    let base = dot.map { String(name[..<$0]) } ?? name
    let ext = dot.map { String(name[$0...]) } ?? ""
    var n = 1
    while true {
      let candidate = "\(base) (\(n))\(ext)"
      if !lowered.contains(candidate.lowercased()) { return candidate }
      n += 1
    }
  }

  private static func isAlnum(_ b: UInt8) -> Bool {
    (b >= 0x30 && b <= 0x39) || (b >= 0x41 && b <= 0x5A) || (b >= 0x61 && b <= 0x7A)
  }

  private static func isHex(_ b: UInt8) -> Bool {
    (b >= 0x30 && b <= 0x39) || (b >= 0x41 && b <= 0x46) || (b >= 0x61 && b <= 0x66)
  }
}

// MARK: - 待处理分享

/// `intake/<id>/manifest.json`：`{id, createdAt, text, note, target?: {threadId}, files: [{name, mime, size, file}], maybeSentAt?}`，
/// `file` 是同目录里的文件名；`maybeSentAt`（Unix 毫秒）是扩展开始投递的时刻，有它表示服务端可能已经收到。
struct IntakeManifest: Codable, Equatable {
  struct Target: Codable, Equatable {
    let threadId: String
  }

  struct File: Codable, Equatable {
    let name: String
    let mime: String
    let size: Int64
    let file: String
  }

  let id: String
  /// Unix 毫秒。
  let createdAt: Int64
  var text: String?
  var note: String?
  var target: Target?
  var files: [File]
  var maybeSentAt: Int64?

  /// 字段合法：id 合法、至多 20 个文件、`file` 是本目录里的普通文件名（不含路径、不是 `.` / `..`）、落点线程 id 合法。
  var isValid: Bool {
    guard Intake.validId(id), createdAt > 0, files.count <= Intake.maxFiles else { return false }
    if let target, !Intake.validThreadId(target.threadId) { return false }
    return files.allSatisfy { f in
      !f.file.isEmpty && f.file != "." && f.file != ".." && f.file != Intake.manifestName
        && !f.file.contains("/") && !f.file.contains("\\") && f.size >= 0 && !f.name.isEmpty
    }
  }

  func encoded() throws -> Data {
    let encoder = JSONEncoder()
    encoder.outputFormatting = [.sortedKeys]
    return try encoder.encode(self)
  }

  static func decode(_ data: Data) -> IntakeManifest? {
    guard let m = try? JSONDecoder().decode(IntakeManifest.self, from: data), m.isValid else { return nil }
    return m
  }
}

/// 插件事件 `{type: "share", share}`（壳的 `Event::Share`，载荷同 Android 的 `ShareIntake`，`source = extension`）。
/// 空的 `text` / `note` 与没有的 `target` 不写出，Rust 按缺省（None）读。
struct IntakeShareEvent: Encodable, Equatable {
  struct File: Encodable, Equatable {
    let path: String
    let name: String
    let mime: String
    let size: Int64
  }

  struct Rejected: Encodable, Equatable {
    let name: String
    let reason: String
  }

  struct Share: Encodable, Equatable {
    let id: String
    let source: String
    let text: String?
    let files: [File]
    let rejected: [Rejected]
    let target: IntakeManifest.Target?
    let note: String?
    let maybeSentAt: Int64?
  }

  var type = "share"
  let share: Share
}

/// 一份待处理分享（目录 + 清单）。
struct IntakePending: Equatable {
  let dir: URL
  let manifest: IntakeManifest

  /// 下发给壳的事件：文件给组容器里的绝对路径，大小取磁盘上的实际值；清单里有、磁盘上没有的文件进 `rejected`（`unreadable`）。
  func event() -> IntakeShareEvent {
    var files: [IntakeShareEvent.File] = []
    var rejected: [IntakeShareEvent.Rejected] = []
    for f in manifest.files {
      let url = dir.appendingPathComponent(f.file, isDirectory: false)
      let values = try? url.resourceValues(forKeys: [.fileSizeKey, .isRegularFileKey])
      if values?.isRegularFile == true, let size = values?.fileSize {
        files.append(.init(path: url.path, name: f.name, mime: f.mime, size: Int64(size)))
      } else {
        rejected.append(.init(name: f.name, reason: "unreadable"))
      }
    }
    let text = manifest.text.flatMap { $0.isEmpty ? nil : $0 }
    let note = manifest.note.flatMap { $0.isEmpty ? nil : $0 }
    return IntakeShareEvent(
      share: .init(
        id: manifest.id, source: "extension", text: text, files: files, rejected: rejected,
        target: manifest.target, note: note, maybeSentAt: manifest.maybeSentAt))
  }
}

/// 组容器里待处理分享的读写。`root` 是组容器（单测里是临时目录）。
struct IntakeStore {
  let root: URL
  private var fm: FileManager { FileManager.default }

  var pendingRoot: URL { root.appendingPathComponent(Intake.pendingDir, isDirectory: true) }
  var stagingRoot: URL { root.appendingPathComponent(Intake.stagingDir, isDirectory: true) }

  /// 新建（清空）`intake-staging/<id>/`，扩展把系统给的文件拷到这里。
  func stage(_ id: String) throws -> URL {
    let dir = stagingRoot.appendingPathComponent(id, isDirectory: true)
    try? fm.removeItem(at: dir)
    try fm.createDirectory(at: dir, withIntermediateDirectories: true)
    return dir
  }

  /// 写清单并把 `intake-staging/<id>/` 整个挪成 `intake/<id>/`（同一卷上的改名，主 App 看到的目录一定带着完整清单）。
  @discardableResult
  func commit(_ manifest: IntakeManifest) throws -> URL {
    let from = stagingRoot.appendingPathComponent(manifest.id, isDirectory: true)
    try fm.createDirectory(at: from, withIntermediateDirectories: true)
    try manifest.encoded().write(to: from.appendingPathComponent(Intake.manifestName), options: .atomic)
    try fm.createDirectory(at: pendingRoot, withIntermediateDirectories: true)
    let to = pendingRoot.appendingPathComponent(manifest.id, isDirectory: true)
    try? fm.removeItem(at: to)
    try fm.moveItem(at: from, to: to)
    return to
  }

  /// 改写已提交分享的清单（扩展里发送失败、转成待处理时补上主人写的话）。
  func update(_ manifest: IntakeManifest) throws {
    let dir = pendingRoot.appendingPathComponent(manifest.id, isDirectory: true)
    try manifest.encoded().write(to: dir.appendingPathComponent(Intake.manifestName), options: .atomic)
  }

  /// 删掉一份分享（待处理与整理中的都删）；不存在时什么也不做。id 不合法时不碰文件系统。
  func remove(_ id: String) {
    guard Intake.validId(id) else { return }
    try? fm.removeItem(at: pendingRoot.appendingPathComponent(id, isDirectory: true))
    try? fm.removeItem(at: stagingRoot.appendingPathComponent(id, isDirectory: true))
  }

  /// 清掉整理中的残留（扩展上次被系统结束时留下的）。
  func clearStaging() {
    try? fm.removeItem(at: stagingRoot)
  }

  /// 注销 / 吊销 / 换服务器：删掉全部待处理与整理中的分享。
  func clearAll() {
    try? fm.removeItem(at: pendingRoot)
    try? fm.removeItem(at: stagingRoot)
  }

  /// 扫描待处理分享：删掉没有合法清单的、目录名与清单 id 不符的、`createdAt` 早于 7 天的；其余按 `createdAt` 从早到晚返回。
  func scan(now: Int64) -> [IntakePending] {
    guard
      let dirs = try? fm.contentsOfDirectory(
        at: pendingRoot, includingPropertiesForKeys: [.isDirectoryKey], options: [.skipsHiddenFiles])
    else { return [] }
    var out: [IntakePending] = []
    for dir in dirs {
      let isDir = (try? dir.resourceValues(forKeys: [.isDirectoryKey]))?.isDirectory == true
      guard isDir,
        let data = try? Data(contentsOf: dir.appendingPathComponent(Intake.manifestName)),
        let manifest = IntakeManifest.decode(data),
        manifest.id == dir.lastPathComponent,
        now - manifest.createdAt <= Intake.keepMillis
      else {
        try? fm.removeItem(at: dir)
        continue
      }
      out.append(IntakePending(dir: dir, manifest: manifest))
    }
    return out.sorted { ($0.manifest.createdAt, $0.manifest.id) < ($1.manifest.createdAt, $1.manifest.id) }
  }
}

// MARK: - 落点

/// 落点头像（`NotificationAvatar`）。
struct IntakeAvatar: Codable, Equatable {
  let kind: String
  var icon: String?
  var color: String?
  var hash: String?
}

/// `IntakeTarget`：`kind` = thread / assistant / bot / space，`pool` = attachments / library。
struct IntakeTargetItem: Codable, Equatable {
  let kind: String
  var threadId: String?
  var botId: String?
  var spaceId: String?
  let title: String
  var avatar: IntakeAvatar?
  let pool: String

  init(
    kind: String, threadId: String? = nil, botId: String? = nil, spaceId: String? = nil, title: String,
    avatar: IntakeAvatar? = nil, pool: String
  ) {
    self.kind = kind
    self.threadId = threadId
    self.botId = botId
    self.spaceId = spaceId
    self.title = title
    self.avatar = avatar
    self.pool = pool
  }

  private enum CodingKeys: String, CodingKey {
    case kind, threadId, botId, spaceId, title, avatar, pool
  }

  /// 头像形状不对时当作没有，不让整份列表解析失败。
  init(from decoder: Decoder) throws {
    let c = try decoder.container(keyedBy: CodingKeys.self)
    kind = try c.decode(String.self, forKey: .kind)
    threadId = try c.decodeIfPresent(String.self, forKey: .threadId)
    botId = try c.decodeIfPresent(String.self, forKey: .botId)
    spaceId = try c.decodeIfPresent(String.self, forKey: .spaceId)
    title = try c.decodeIfPresent(String.self, forKey: .title) ?? ""
    avatar = try? c.decodeIfPresent(IntakeAvatar.self, forKey: .avatar)
    pool = try c.decodeIfPresent(String.self, forKey: .pool) ?? IntakeTargetItem.pool(forKind: kind)
  }

  /// 工作线程进附件池，助手、Bot、Space 进助手文件库。
  static func pool(forKind kind: String) -> String {
    kind == "thread" ? "attachments" : "library"
  }

  /// 列表里的稳定键（同一落点在快照与刷新之后是同一个）。
  var key: String {
    switch kind {
    case "assistant": return "assistant"
    case "bot": return "bot:" + (botId ?? threadId ?? title)
    case "space": return "space:" + (spaceId ?? threadId ?? title)
    default: return "thread:" + (threadId ?? title)
    }
  }
}

struct IntakeProject: Codable, Equatable {
  let id: String
  let name: String
}

struct IntakeLimits: Codable, Equatable {
  let attachmentBytes: Int64
  let libraryBytes: Int64
  let maxFiles: Int
}

/// `listIntakeTargets` 的应答。主 App 只拿到直达目标时 `projects` / `limits` 缺省。
struct IntakeTargets: Codable, Equatable {
  var targets: [IntakeTargetItem]
  var projects: [IntakeProject]?
  var limits: IntakeLimits?

  /// 选中的落点上传到哪个池时单个文件的上限（不知道时为 nil，交给服务端判断）。
  func fileLimit(pool: String) -> Int64? {
    guard let limits else { return nil }
    return pool == "library" ? limits.libraryBytes : limits.attachmentBytes
  }

  /// 系统建议行对应的落点下标：`conversationIdentifier` 是本 App donate 的线程 id（分享建议），或通知 donate 的会话 tag
  /// （`oryn-` + 线程 id 末 12 位，见 PushContent.tagFor）；没有对应的为 nil。
  func index(forConversation id: String?) -> Int? {
    guard let id, !id.isEmpty else { return nil }
    if Intake.validThreadId(id) { return targets.firstIndex { $0.threadId == id } }
    guard id.hasPrefix("oryn-"), id.count == 17 else { return nil }
    let suffix = String(id.dropFirst(5))
    return targets.firstIndex { $0.threadId.map { String($0.suffix(12)) == suffix } ?? false }
  }

  /// 主 App 的 `intakeTargetsSet` 只给带线程 id 的落点（壳的直达目标列表）；扩展上次刷新到的完整列表里，主线还没建的全局助手
  /// 与 Bot 不在其中，按原来的位置补回（助手在最前，Bot 接在后面），项目与上限沿用上次的。
  static func fromShortcuts(_ shortcuts: [IntakeShortcut], previous: IntakeTargets?) -> IntakeTargets {
    let items = shortcuts.filter { Intake.validThreadId($0.threadId) }.map(\.item)
    let keys = Set(items.map(\.key))
    let orphans = previous?.targets.filter { $0.threadId == nil && !keys.contains($0.key) } ?? []
    return IntakeTargets(
      targets: orphans.filter { $0.kind == "assistant" } + items + orphans.filter { $0.kind != "assistant" },
      projects: previous?.projects, limits: previous?.limits)
  }
}

/// 壳的 `IntakeShortcut`（主 App 的 `intakeTargetsSet` 的一项，Rust 已校验线程 id 与标题）。
struct IntakeShortcut: Decodable, Equatable {
  let kind: String
  let threadId: String
  let title: String
  var avatar: IntakeAvatar?

  private enum CodingKeys: String, CodingKey { case kind, threadId, title, avatar }

  init(kind: String, threadId: String, title: String, avatar: IntakeAvatar?) {
    self.kind = kind
    self.threadId = threadId
    self.title = title
    self.avatar = avatar
  }

  init(from decoder: Decoder) throws {
    let c = try decoder.container(keyedBy: CodingKeys.self)
    kind = try c.decode(String.self, forKey: .kind)
    threadId = try c.decode(String.self, forKey: .threadId)
    title = try c.decode(String.self, forKey: .title)
    avatar = try? c.decodeIfPresent(IntakeAvatar.self, forKey: .avatar)
  }

  var item: IntakeTargetItem {
    IntakeTargetItem(
      kind: kind, threadId: threadId, title: title, avatar: avatar, pool: IntakeTargetItem.pool(forKind: kind))
  }
}

/// 组内偏好 `targets` 的值：`{fetchedAt: <Unix 毫秒>, data: <IntakeTargets>}`（JSON，存成 Data）。
struct IntakeTargetsSnapshot: Codable, Equatable {
  let fetchedAt: Int64
  let data: IntakeTargets
}

// MARK: - 组内偏好

/// 组内偏好（`UserDefaults(suiteName: group.com.lynricsy.oryn)`）：`server`（已配对服务器，与钥匙串里令牌的 account 相同）、
/// `lang`（Oryn 的界面语言）、`targets`（落点快照）。单测传入独立的 UserDefaults。
struct IntakePrefs {
  static let serverKey = "server"
  static let langKey = "lang"
  static let targetsKey = "targets"

  let defaults: UserDefaults

  var server: String? { defaults.string(forKey: Self.serverKey).flatMap { $0.isEmpty ? nil : $0 } }
  var lang: String? { defaults.string(forKey: Self.langKey).flatMap { $0.isEmpty ? nil : $0 } }

  /// 写 `server` 与 `lang`。返回是否换了服务器（`server` 为 nil，或与之前的不同）：调用方随之删掉全部待处理分享，
  /// 旧服务器的落点快照这里一并清掉。
  @discardableResult
  func set(server: String?, lang: String?) -> Bool {
    let previous = self.server
    guard let server, !server.isEmpty else {
      clear()
      return true
    }
    let changed = previous != nil && previous != server
    if changed { defaults.removeObject(forKey: Self.targetsKey) }
    defaults.set(server, forKey: Self.serverKey)
    if let lang, !lang.isEmpty {
      defaults.set(lang, forKey: Self.langKey)
    } else {
      defaults.removeObject(forKey: Self.langKey)
    }
    return changed
  }

  func clear() {
    for key in [Self.serverKey, Self.langKey, Self.targetsKey] {
      defaults.removeObject(forKey: key)
    }
  }

  func saveTargets(_ data: IntakeTargets, fetchedAt: Int64) {
    let snapshot = IntakeTargetsSnapshot(fetchedAt: fetchedAt, data: data)
    guard let raw = try? JSONEncoder().encode(snapshot) else { return }
    defaults.set(raw, forKey: Self.targetsKey)
  }

  func loadTargets() -> IntakeTargetsSnapshot? {
    guard let raw = defaults.data(forKey: Self.targetsKey) else { return nil }
    return try? JSONDecoder().decode(IntakeTargetsSnapshot.self, from: raw)
  }
}

// MARK: - 消息与出路

enum IntakeCompose {
  /// 分享里的文字与网址合成一段：网址已经出现在文字里时不重复；都没有时为 nil。
  static func sharedText(text: String?, urls: [String]) -> String? {
    var parts: [String] = []
    let body = text?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
    if !body.isEmpty { parts.append(body) }
    for url in urls {
      let u = url.trimmingCharacters(in: .whitespacesAndNewlines)
      if !u.isEmpty && !body.contains(u) && !parts.contains(u) { parts.append(u) }
    }
    return parts.isEmpty ? nil : parts.joined(separator: "\n")
  }

  /// 消息正文 = 主人写的话；分享里带文字或网址时另起一段附在后面。
  static func message(note: String, shared: String?) -> String {
    let head = note.trimmingCharacters(in: .whitespacesAndNewlines)
    guard let shared, !shared.isEmpty else { return head }
    return head + "\n\n" + shared
  }
}

/// 扩展里按下主按钮之后走哪条出路。
enum IntakeRoute: Equatable {
  /// 在扩展里上传并发出。
  case send
  /// 存成待处理分享，下次打开 Oryn 时预填。
  case save(Reason)

  enum Reason: Equatable {
    /// 没写话。
    case noNote
    /// 写的话以 `/` 开头：斜杠命令只在 Oryn 的输入框里执行（`postThreadMessage` 会 400）。
    case slashCommand
    /// 合计超过 50 MiB，或某个文件超过落点池的单文件上限。
    case tooLarge
  }

  static func decide(note: String, fileSizes: [Int64], fileLimit: Int64?) -> IntakeRoute {
    let head = note.trimmingCharacters(in: .whitespacesAndNewlines)
    if head.isEmpty { return .save(.noNote) }
    if head.hasPrefix("/") { return .save(.slashCommand) }
    if fileSizes.reduce(0, +) > Intake.sendLimitBytes { return .save(.tooLarge) }
    if let fileLimit, fileSizes.contains(where: { $0 > fileLimit }) { return .save(.tooLarge) }
    return .send
  }
}

/// 一次请求的结果归类（决定重试、转待处理还是提示重新连接）。
enum IntakeOutcome: Equatable {
  case ok
  /// 401：没配对或令牌被吊销，只提示先打开 Oryn 完成连接。
  case unauthorized
  /// 没拿到应答（超时、断网）或 5xx：不知道服务端是否已经受理。
  case unknown
  /// 其它 4xx：确定没受理。
  case rejected(Int)

  static func classify(status: Int?) -> IntakeOutcome {
    guard let status else { return .unknown }
    switch status {
    case 200..<300: return .ok
    case 401: return .unauthorized
    case 500...: return .unknown
    default: return .rejected(status)
    }
  }
}

// MARK: - 请求

/// 扩展用设备令牌（`Authorization: Bearer odt_…`，不需要 CSRF）调的接口。
struct IntakeAPI {
  let server: URL
  let token: String

  /// `server` 是组内偏好里的 origin；不是 http(s) 时为 nil。
  init?(server: String, token: String) {
    guard let url = URL(string: server), let scheme = url.scheme?.lowercased(), scheme == "https" || scheme == "http",
      url.host != nil, !token.isEmpty
    else { return nil }
    self.server = url
    self.token = token
  }

  func listTargets() -> URLRequest {
    request("GET", "/api/v1/intake/targets")
  }

  /// 全局助手或 Bot 的主线（没有则由服务端创建）；其它落点为 nil。
  func mainThread(for target: IntakeTargetItem) -> URLRequest? {
    switch target.kind {
    case "assistant": return request("GET", "/api/v1/assistant/main")
    case "bot": return target.botId.map { request("GET", "/api/v1/bots/\(Self.escape($0))/main") }
    default: return nil
    }
  }

  /// 上传一个文件到池（不绑定线程，随消息发出时绑定）；请求体由调用方从文件流式发送。
  func upload(pool: String, name: String) -> URLRequest {
    let path = pool == "library" ? "/api/v1/assistant/files" : "/api/v1/attachments"
    var r = request("POST", path, query: "name=" + Self.escape(name))
    r.setValue("application/octet-stream", forHTTPHeaderField: "Content-Type")
    return r
  }

  /// `postThreadMessage`：`key` = 分享 id，同一个 key 重发只投递一次。
  func postMessage(threadId: String, message: String, key: String, pool: String, ids: [String]) -> URLRequest {
    var body: [String: Any] = ["message": message, "key": key]
    if !ids.isEmpty { body[pool == "library" ? "files" : "attachments"] = ids }
    return json("POST", "/api/v1/threads/\(Self.escape(threadId))/messages", body)
  }

  /// `createThread`：首页缺省执行环境（`new_orb`，provider 与类型由服务端按项目默认取），可带项目。
  func createThread(prompt: String, projectId: String?, attachments: [String]) -> URLRequest {
    var body: [String: Any] = ["prompt": prompt, "executor": ["kind": "new_orb"]]
    if let projectId, !projectId.isEmpty { body["projectId"] = projectId }
    if !attachments.isEmpty { body["attachments"] = attachments }
    return json("POST", "/api/v1/threads", body)
  }

  /// 上传应答（`Attachment` / `AssistantFile`）里的 id。
  static func uploadedId(_ data: Data) -> String? {
    guard let obj = (try? JSONSerialization.jsonObject(with: data)) as? [String: Any],
      let id = obj["id"] as? String, !id.isEmpty
    else { return nil }
    return id
  }

  /// `ThreadEnvelope`（`{thread: {id, …}}`）里的线程 id。
  static func threadId(_ data: Data) -> String? {
    guard let obj = (try? JSONSerialization.jsonObject(with: data)) as? [String: Any],
      let thread = obj["thread"] as? [String: Any], let id = thread["id"] as? String, Intake.validThreadId(id)
    else { return nil }
    return id
  }

  static func targets(_ data: Data) -> IntakeTargets? {
    try? JSONDecoder().decode(IntakeTargets.self, from: data)
  }

  /// 查询参数与路径段的百分号编码：只保留 RFC 3986 的非保留字符（`+` 也编码，服务端不把它当空格）。
  static func escape(_ s: String) -> String {
    var allowed = CharacterSet(charactersIn: "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789")
    allowed.insert(charactersIn: "-._~")
    return s.addingPercentEncoding(withAllowedCharacters: allowed) ?? ""
  }

  private func request(_ method: String, _ path: String, query: String? = nil) -> URLRequest {
    var s = server.absoluteString
    while s.hasSuffix("/") { s.removeLast() }
    s += path
    if let query { s += "?" + query }
    var r = URLRequest(url: URL(string: s)!)
    r.httpMethod = method
    r.timeoutInterval = 30
    r.setValue("Bearer " + token, forHTTPHeaderField: "Authorization")
    r.setValue("application/json", forHTTPHeaderField: "Accept")
    return r
  }

  private func json(_ method: String, _ path: String, _ body: [String: Any]) -> URLRequest {
    var r = request(method, path)
    r.setValue("application/json", forHTTPHeaderField: "Content-Type")
    r.httpBody = try? JSONSerialization.data(withJSONObject: body, options: [.sortedKeys])
    return r
  }
}
