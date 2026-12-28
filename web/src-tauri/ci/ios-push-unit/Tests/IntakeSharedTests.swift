// 分享进来（M52 S3）共享纯逻辑的单元测试（plugins/oryn-mobile/ios/Sources/Shared/IntakeShared.swift；ci/ios-push-unit.sh 驱动，
// 只依赖 Foundation，开发期也能在 Linux 的 swift 上跑）：id 与文件名规则、manifest.json 的编解码与校验、组容器里待处理分享的
// 提交 / 扫描 / 过期 / 删除、交给壳的 share 事件形状、组内偏好与换服务器、落点快照的解析与合并、系统建议行的预选、
// 消息合成与出路判定、请求的构造与应答解析。
import Foundation
import XCTest

#if canImport(FoundationNetworking)
  import FoundationNetworking
#endif

@testable import PushUnitHost

final class IntakeSharedTests: XCTestCase {
  private static let thread = "T-0193a1b2-0000-7000-8000-00000000a001"
  private static let thread2 = "T-0193a1b2-0000-7000-8000-00000000b002"
  private var root: URL!

  override func setUpWithError() throws {
    root = FileManager.default.temporaryDirectory.appendingPathComponent("intake-test-\(UUID().uuidString)")
    try FileManager.default.createDirectory(at: root, withIntermediateDirectories: true)
  }

  override func tearDownWithError() throws {
    try? FileManager.default.removeItem(at: root)
  }

  private func manifest(
    id: String = Intake.newId(), createdAt: Int64 = Intake.nowMillis(), files: [IntakeManifest.File] = [],
    target: String? = nil
  ) -> IntakeManifest {
    IntakeManifest(
      id: id, createdAt: createdAt, text: "see https://example.com", note: "看看这个",
      target: target.map(IntakeManifest.Target.init(threadId:)), files: files)
  }

  // MARK: - 规则

  func testIdsAndThreadIds() {
    let id = Intake.newId()
    XCTAssertTrue(Intake.validId(id), id)
    XCTAssertNotEqual(id, Intake.newId())
    XCTAssertFalse(Intake.validId("short"))
    XCTAssertFalse(Intake.validId("has space in it"))
    XCTAssertFalse(Intake.validId(String(repeating: "a", count: 65)))
    XCTAssertTrue(Intake.validThreadId(Self.thread))
    XCTAssertFalse(Intake.validThreadId("T-xyz"))
    XCTAssertFalse(Intake.validThreadId("X-0193a1b2-0000-7000-8000-00000000a001"))
    XCTAssertFalse(Intake.validThreadId("T-0193a1b2-0000-7000-8000-00000000a00g"))
  }

  func testSafeFileName() {
    XCTAssertEqual(Intake.safeFileName("../etc/passwd"), "passwd")
    XCTAssertEqual(Intake.safeFileName("dir\\evil.txt"), "evil.txt")
    XCTAssertEqual(Intake.safeFileName("  ..hidden.png "), "hidden.png")
    XCTAssertEqual(Intake.safeFileName("a:b\u{0}c\u{7F}.txt"), "abc.txt")
    XCTAssertEqual(Intake.safeFileName(""), "file")
    XCTAssertEqual(Intake.safeFileName("..."), "file")
    let long = Intake.safeFileName(String(repeating: "文", count: 100) + ".txt")
    XCTAssertLessThanOrEqual(long.utf8.count, 200)
    XCTAssertEqual(long, String(repeating: "文", count: 66), "按字符边界截断，不留半个字")
  }

  func testUniqueName() {
    XCTAssertEqual(Intake.uniqueName("a.png", taken: []), "a.png")
    XCTAssertEqual(Intake.uniqueName("a.png", taken: ["a.png"]), "a (1).png")
    XCTAssertEqual(Intake.uniqueName("a.png", taken: ["A.PNG", "a (1).png"]), "a (2).png")
    XCTAssertEqual(Intake.uniqueName("notes", taken: ["notes"]), "notes (1)")
  }

  // MARK: - manifest.json

  func testManifestRoundTripAndValidation() throws {
    let m = manifest(files: [.init(name: "图.png", mime: "image/png", size: 3, file: "图.png")], target: Self.thread)
    let data = try m.encoded()
    let obj = try XCTUnwrap(JSONSerialization.jsonObject(with: data) as? [String: Any])
    XCTAssertEqual(obj["id"] as? String, m.id)
    XCTAssertEqual((obj["target"] as? [String: Any])?["threadId"] as? String, Self.thread)
    XCTAssertEqual(((obj["files"] as? [[String: Any]])?.first)?["file"] as? String, "图.png")
    XCTAssertEqual(IntakeManifest.decode(data), m)

    var bad = m
    bad.files = [.init(name: "x", mime: "text/plain", size: 1, file: "../x")]
    XCTAssertNil(IntakeManifest.decode(try bad.encoded()), "file 不得带路径")
    bad.files = [.init(name: "x", mime: "text/plain", size: 1, file: Intake.manifestName)]
    XCTAssertNil(IntakeManifest.decode(try bad.encoded()), "file 不得指向清单自己")
    bad = m
    bad.target = .init(threadId: "T-nope")
    XCTAssertNil(IntakeManifest.decode(try bad.encoded()))
    bad = m
    bad.files = (0...Intake.maxFiles).map { .init(name: "f\($0)", mime: "text/plain", size: 1, file: "f\($0)") }
    XCTAssertNil(IntakeManifest.decode(try bad.encoded()), "至多 20 个文件")
    XCTAssertNil(IntakeManifest.decode(Data("{}".utf8)))
    // 字段写成 null 也认（契约里 text / note 可为 null，target 可省略）
    let nulls = #"{"id":"\#(m.id)","createdAt":1,"text":null,"note":null,"files":[]}"#
    XCTAssertNotNil(IntakeManifest.decode(Data(nulls.utf8)))
  }

  // MARK: - 组容器

  func testCommitScanAndEvent() throws {
    let store = IntakeStore(root: root)
    let id = Intake.newId()
    let dir = try store.stage(id)
    try Data("abc".utf8).write(to: dir.appendingPathComponent("a.txt"))
    let m = manifest(
      id: id,
      files: [
        .init(name: "a.txt", mime: "text/plain", size: 3, file: "a.txt"),
        .init(name: "gone.png", mime: "image/png", size: 9, file: "gone.png"),
      ], target: Self.thread)
    let committed = try store.commit(m)
    XCTAssertEqual(committed.lastPathComponent, id)
    XCTAssertFalse(FileManager.default.fileExists(atPath: dir.path), "提交后整理目录挪走")

    let list = store.scan(now: Intake.nowMillis())
    XCTAssertEqual(list.map(\.manifest), [m])
    let event = list[0].event()
    XCTAssertEqual(event.share.id, id)
    XCTAssertEqual(event.share.source, "extension")
    XCTAssertEqual(event.share.files.count, 1)
    XCTAssertEqual(event.share.files[0].size, 3, "大小取磁盘上的实际值")
    XCTAssertEqual(
      URL(fileURLWithPath: event.share.files[0].path).standardizedFileURL.path,
      committed.appendingPathComponent("a.txt").standardizedFileURL.path)
    XCTAssertEqual(event.share.rejected, [.init(name: "gone.png", reason: "unreadable")])

    let json = try XCTUnwrap(
      JSONSerialization.jsonObject(with: JSONEncoder().encode(event)) as? [String: Any])
    XCTAssertEqual(json["type"] as? String, "share")
    let share = try XCTUnwrap(json["share"] as? [String: Any])
    XCTAssertEqual(share["text"] as? String, "see https://example.com")
    XCTAssertEqual(share["note"] as? String, "看看这个")
    XCTAssertEqual((share["target"] as? [String: Any])?["threadId"] as? String, Self.thread)
    XCTAssertEqual(((share["files"] as? [[String: Any]])?.first)?["mime"] as? String, "text/plain")

    store.remove(id)
    XCTAssertTrue(store.scan(now: Intake.nowMillis()).isEmpty)
  }

  func testEventOmitsEmptyFields() throws {
    let store = IntakeStore(root: root)
    var m = manifest()
    m.text = ""
    m.note = nil
    _ = try store.stage(m.id)
    try store.commit(m)
    let event = try XCTUnwrap(store.scan(now: Intake.nowMillis()).first).event()
    let share = try XCTUnwrap(
      (JSONSerialization.jsonObject(with: JSONEncoder().encode(event)) as? [String: Any])?["share"]
        as? [String: Any])
    XCTAssertNil(share["text"])
    XCTAssertNil(share["note"])
    XCTAssertNil(share["target"])
    XCTAssertNil(share["maybeSentAt"])
    XCTAssertEqual((share["files"] as? [Any])?.count, 0)
    // 投递过、没等到结果：改写清单后随事件交给壳
    m.maybeSentAt = 1_766_707_200_000
    try store.update(m)
    let posted = try XCTUnwrap(store.scan(now: Intake.nowMillis()).first)
    XCTAssertEqual(posted.manifest, m)
    XCTAssertEqual(posted.event().share.maybeSentAt, m.maybeSentAt)
  }

  func testScanDropsInvalidAndExpiredAndSortsOldestFirst() throws {
    let store = IntakeStore(root: root)
    let now = Intake.nowMillis()
    let newer = manifest(createdAt: now - 1_000)
    let older = manifest(createdAt: now - 60_000)
    let expired = manifest(createdAt: now - Intake.keepMillis - 1)
    for m in [newer, older, expired] {
      _ = try store.stage(m.id)
      try store.commit(m)
    }
    let fm = FileManager.default
    // 没有清单的目录、清单坏掉的目录、目录名与清单 id 不符的目录
    let bare = store.pendingRoot.appendingPathComponent(Intake.newId())
    try fm.createDirectory(at: bare, withIntermediateDirectories: true)
    let broken = store.pendingRoot.appendingPathComponent(Intake.newId())
    try fm.createDirectory(at: broken, withIntermediateDirectories: true)
    try Data("not json".utf8).write(to: broken.appendingPathComponent(Intake.manifestName))
    let renamed = store.pendingRoot.appendingPathComponent(Intake.newId())
    try fm.createDirectory(at: renamed, withIntermediateDirectories: true)
    try manifest().encoded().write(to: renamed.appendingPathComponent(Intake.manifestName))

    let list = store.scan(now: now)
    XCTAssertEqual(list.map(\.manifest.id), [older.id, newer.id])
    for gone in [bare, broken, renamed, store.pendingRoot.appendingPathComponent(expired.id)] {
      XCTAssertFalse(fm.fileExists(atPath: gone.path), gone.lastPathComponent)
    }
  }

  func testRemoveIgnoresInvalidIdAndClearAll() throws {
    let store = IntakeStore(root: root)
    let m = manifest()
    _ = try store.stage(m.id)
    try store.commit(m)
    let other = try store.stage(Intake.newId())
    store.remove("../intake")
    XCTAssertEqual(store.scan(now: Intake.nowMillis()).count, 1, "不合法的 id 不碰文件系统")
    store.clearAll()
    XCTAssertTrue(store.scan(now: Intake.nowMillis()).isEmpty)
    XCTAssertFalse(FileManager.default.fileExists(atPath: other.path))
  }

  // MARK: - 组内偏好

  func testPrefsServerChangeClearsTargets() throws {
    let suite = "intake-test-\(UUID().uuidString)"
    let defaults = try XCTUnwrap(UserDefaults(suiteName: suite))
    defer { defaults.removePersistentDomain(forName: suite) }
    let prefs = IntakePrefs(defaults: defaults)
    XCTAssertFalse(prefs.set(server: "https://a.example", lang: "zh-CN"), "首次配对不算换服务器")
    XCTAssertEqual(prefs.server, "https://a.example")
    XCTAssertEqual(prefs.lang, "zh-CN")
    let data = IntakeTargets(
      targets: [.init(kind: "thread", threadId: Self.thread, title: "t", pool: "attachments")], projects: [],
      limits: .init(attachmentBytes: 10, libraryBytes: 20, maxFiles: 20))
    prefs.saveTargets(data, fetchedAt: 42)
    XCTAssertEqual(prefs.loadTargets(), IntakeTargetsSnapshot(fetchedAt: 42, data: data))

    XCTAssertFalse(prefs.set(server: "https://a.example", lang: "en"), "改语言不清快照")
    XCTAssertEqual(prefs.lang, "en")
    XCTAssertNotNil(prefs.loadTargets())

    XCTAssertTrue(prefs.set(server: "https://b.example", lang: nil))
    XCTAssertNil(prefs.loadTargets(), "换服务器清掉旧服务器的落点")
    XCTAssertNil(prefs.lang)

    prefs.saveTargets(data, fetchedAt: 43)
    XCTAssertTrue(prefs.set(server: nil, lang: "en"))
    XCTAssertNil(prefs.server)
    XCTAssertNil(prefs.lang)
    XCTAssertNil(prefs.loadTargets())
  }

  // MARK: - 落点

  func testTargetsDecodeIsLenient() throws {
    let json = """
      {"targets":[
        {"kind":"assistant","title":"Fox","avatar":{"kind":"assistant","hash":"0a1b2c3d"},"pool":"library"},
        {"kind":"thread","threadId":"\(Self.thread)","title":"","avatar":"oops","pool":"attachments"},
        {"kind":"bot","botId":"bot_1","title":"Writer","avatar":{"kind":"assistant"}},
        {"kind":"space","spaceId":"spc_1","threadId":"\(Self.thread2)","title":"Team","avatar":{"kind":"thread","icon":"★","color":"blue"},"pool":"library"}
      ],"projects":[{"id":"prj_1","name":"Oryn"}],"limits":{"attachmentBytes":1073741824,"libraryBytes":104857600,"maxFiles":20}}
      """
    let t = try XCTUnwrap(IntakeAPI.targets(Data(json.utf8)))
    XCTAssertEqual(t.targets.map(\.kind), ["assistant", "thread", "bot", "space"])
    XCTAssertNil(t.targets[1].avatar, "形状不对的头像当作没有")
    XCTAssertEqual(t.targets[2].pool, "library", "缺 pool 时按类型推出")
    XCTAssertEqual(t.targets[3].avatar, IntakeAvatar(kind: "thread", icon: "★", color: "blue", hash: nil))
    XCTAssertEqual(t.targets.map(\.key), ["assistant", "thread:\(Self.thread)", "bot:bot_1", "space:spc_1"])
    XCTAssertEqual(t.projects, [IntakeProject(id: "prj_1", name: "Oryn")])
    XCTAssertEqual(t.fileLimit(pool: "library"), 104_857_600)
    XCTAssertEqual(t.fileLimit(pool: "attachments"), 1_073_741_824)
    XCTAssertNil(IntakeTargets(targets: [], projects: nil, limits: nil).fileLimit(pool: "library"))
  }

  func testConversationPreselect() {
    let t = IntakeTargets(
      targets: [
        .init(kind: "assistant", title: "Fox", pool: "library"),
        .init(kind: "thread", threadId: Self.thread, title: "a", pool: "attachments"),
        .init(kind: "thread", threadId: Self.thread2, title: "b", pool: "attachments"),
      ], projects: nil, limits: nil)
    XCTAssertEqual(t.index(forConversation: Self.thread2), 2, "分享建议的会话 = 线程 id")
    XCTAssertEqual(t.index(forConversation: "oryn-00000000a001"), 1, "通知的会话 tag = oryn- + 线程 id 末 12 位")
    XCTAssertNil(t.index(forConversation: "oryn-assistant"))
    XCTAssertNil(t.index(forConversation: "T-0193a1b2-0000-7000-8000-00000000c003"))
    XCTAssertNil(t.index(forConversation: nil))
  }

  func testShortcutsKeepUncreatedMainsFromPreviousSnapshot() throws {
    let previous = IntakeTargets(
      targets: [
        .init(kind: "assistant", title: "Fox", pool: "library"),
        .init(kind: "thread", threadId: Self.thread, title: "old", pool: "attachments"),
        .init(kind: "bot", botId: "bot_1", title: "Writer", pool: "library"),
      ], projects: [.init(id: "prj_1", name: "Oryn")], limits: .init(attachmentBytes: 1, libraryBytes: 2, maxFiles: 20))
    let raw = #"[{"kind":"thread","threadId":"\#(Self.thread2)","title":"new","avatar":{"kind":"thread","color":"red"}},{"kind":"space","threadId":"\#(Self.thread)","title":"Team","avatar":null},{"kind":"thread","threadId":"bad","title":"x"}]"#
    let shortcuts = try JSONDecoder().decode([IntakeShortcut].self, from: Data(raw.utf8))
    let merged = IntakeTargets.fromShortcuts(shortcuts, previous: previous)
    XCTAssertEqual(merged.targets.map(\.title), ["Fox", "new", "Team", "Writer"])
    XCTAssertEqual(merged.targets.map(\.pool), ["library", "attachments", "library", "library"])
    XCTAssertEqual(merged.targets[1].avatar?.color, "red")
    XCTAssertEqual(merged.projects, previous.projects)
    XCTAssertEqual(merged.limits, previous.limits)
    XCTAssertEqual(IntakeTargets.fromShortcuts(shortcuts, previous: nil).targets.count, 2)
  }

  // MARK: - 消息与出路

  func testComposeMessage() {
    XCTAssertNil(IntakeCompose.sharedText(text: "  ", urls: []))
    XCTAssertEqual(IntakeCompose.sharedText(text: nil, urls: ["https://a.example/x"]), "https://a.example/x")
    XCTAssertEqual(
      IntakeCompose.sharedText(text: "read https://a.example/x", urls: ["https://a.example/x"]),
      "read https://a.example/x", "网址已在文字里时不重复")
    XCTAssertEqual(IntakeCompose.sharedText(text: "Title", urls: ["https://a.example"]), "Title\nhttps://a.example")
    XCTAssertEqual(IntakeCompose.message(note: " 总结一下 ", shared: "https://a.example"), "总结一下\n\nhttps://a.example")
    XCTAssertEqual(IntakeCompose.message(note: "看图", shared: nil), "看图")
  }

  func testRoute() {
    XCTAssertEqual(IntakeRoute.decide(note: " ", fileSizes: [], fileLimit: nil), .save(.noNote))
    XCTAssertEqual(IntakeRoute.decide(note: " /plan 做个计划", fileSizes: [], fileLimit: nil), .save(.slashCommand))
    XCTAssertEqual(
      IntakeRoute.decide(note: "看看", fileSizes: [30 << 20, 30 << 20], fileLimit: nil), .save(.tooLarge), "合计超过 50 MiB")
    XCTAssertEqual(IntakeRoute.decide(note: "看看", fileSizes: [10, 2_000], fileLimit: 1_000), .save(.tooLarge))
    XCTAssertEqual(IntakeRoute.decide(note: "看看", fileSizes: [Intake.sendLimitBytes], fileLimit: nil), .send)
    XCTAssertEqual(IntakeRoute.decide(note: "看看", fileSizes: [], fileLimit: 0), .send)
  }

  func testOutcome() {
    XCTAssertEqual(IntakeOutcome.classify(status: 202), .ok)
    XCTAssertEqual(IntakeOutcome.classify(status: 201), .ok)
    XCTAssertEqual(IntakeOutcome.classify(status: 401), .unauthorized)
    XCTAssertEqual(IntakeOutcome.classify(status: 409), .rejected(409))
    XCTAssertEqual(IntakeOutcome.classify(status: 429), .rejected(429))
    XCTAssertEqual(IntakeOutcome.classify(status: 500), .unknown)
    XCTAssertEqual(IntakeOutcome.classify(status: nil), .unknown)
  }

  // MARK: - 请求

  private func body(_ r: URLRequest) throws -> [String: Any] {
    try XCTUnwrap(JSONSerialization.jsonObject(with: XCTUnwrap(r.httpBody)) as? [String: Any])
  }

  func testRequests() throws {
    XCTAssertNil(IntakeAPI(server: "ftp://a.example", token: "odt_x"))
    XCTAssertNil(IntakeAPI(server: "https://a.example", token: ""))
    let api = try XCTUnwrap(IntakeAPI(server: "https://a.example:8443/", token: "odt_secret"))

    let list = api.listTargets()
    XCTAssertEqual(list.url?.absoluteString, "https://a.example:8443/api/v1/intake/targets")
    XCTAssertEqual(list.httpMethod, "GET")
    XCTAssertEqual(list.value(forHTTPHeaderField: "Authorization"), "Bearer odt_secret")

    let up = api.upload(pool: "attachments", name: "a+b c/图.png")
    XCTAssertEqual(
      up.url?.absoluteString, "https://a.example:8443/api/v1/attachments?name=a%2Bb%20c%2F%E5%9B%BE.png")
    XCTAssertEqual(up.httpMethod, "POST")
    XCTAssertEqual(up.value(forHTTPHeaderField: "Content-Type"), "application/octet-stream")
    XCTAssertNil(up.httpBody, "请求体由调用方从文件流式发送")
    XCTAssertEqual(
      api.upload(pool: "library", name: "x").url?.absoluteString, "https://a.example:8443/api/v1/assistant/files?name=x")

    let post = api.postMessage(threadId: Self.thread, message: "看看", key: "ios_key_123", pool: "attachments", ids: ["att_1"])
    XCTAssertEqual(post.url?.path, "/api/v1/threads/\(Self.thread)/messages")
    XCTAssertEqual(post.httpMethod, "POST")
    XCTAssertEqual(post.value(forHTTPHeaderField: "Content-Type"), "application/json")
    var b = try body(post)
    XCTAssertEqual(b["message"] as? String, "看看")
    XCTAssertEqual(b["key"] as? String, "ios_key_123")
    XCTAssertEqual(b["attachments"] as? [String], ["att_1"])
    XCTAssertNil(b["files"])
    b = try body(api.postMessage(threadId: Self.thread, message: "m", key: "ios_key_123", pool: "library", ids: ["afl_1"]))
    XCTAssertEqual(b["files"] as? [String], ["afl_1"])
    XCTAssertNil(b["attachments"])
    b = try body(api.postMessage(threadId: Self.thread, message: "m", key: "ios_key_123", pool: "library", ids: []))
    XCTAssertNil(b["files"])

    let create = api.createThread(prompt: "做点事", projectId: "prj_1", attachments: ["att_1", "att_2"])
    XCTAssertEqual(create.url?.path, "/api/v1/threads")
    b = try body(create)
    XCTAssertEqual(b["prompt"] as? String, "做点事")
    XCTAssertEqual((b["executor"] as? [String: Any])?["kind"] as? String, "new_orb")
    XCTAssertEqual(b["projectId"] as? String, "prj_1")
    XCTAssertEqual(b["attachments"] as? [String], ["att_1", "att_2"])
    b = try body(api.createThread(prompt: "p", projectId: nil, attachments: []))
    XCTAssertNil(b["projectId"])
    XCTAssertNil(b["attachments"])

    XCTAssertEqual(
      api.mainThread(for: .init(kind: "assistant", title: "", pool: "library"))?.url?.path, "/api/v1/assistant/main")
    XCTAssertEqual(
      api.mainThread(for: .init(kind: "bot", botId: "bot_1", title: "", pool: "library"))?.url?.path,
      "/api/v1/bots/bot_1/main")
    XCTAssertNil(api.mainThread(for: .init(kind: "thread", threadId: Self.thread, title: "", pool: "attachments")))
  }

  func testResponseParsing() {
    XCTAssertEqual(IntakeAPI.uploadedId(Data(#"{"id":"att_1","name":"a"}"#.utf8)), "att_1")
    XCTAssertNil(IntakeAPI.uploadedId(Data(#"{"code":"too_large"}"#.utf8)))
    XCTAssertEqual(IntakeAPI.threadId(Data(#"{"thread":{"id":"\#(Self.thread)"}}"#.utf8)), Self.thread)
    XCTAssertNil(IntakeAPI.threadId(Data(#"{"thread":{"id":"nope"}}"#.utf8)))
    XCTAssertNil(IntakeAPI.targets(Data("[]".utf8)))
  }
}
