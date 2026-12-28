// 分享扩展的状态与网络（M52 S3）。三条出路（docs/protocol.md「iOS 分享扩展」）：
// - 选了已有落点、写了话：上传到落点的池 → postThreadMessage（key = 分享 id；结果未知时用同一个 key 重试一次）→ 提示已发送并关闭；
// - 选了「新线程」、写了话：上传到附件池 → createThread（new_orb，可带项目；结果未知时不重发）→ 关闭；
// - 没写话、写的是斜杠命令、超过 50 MiB 或单文件超过池上限、上传 / 投递失败、结果未知、主人中途停止：存成待处理分享，提示打开 Oryn 继续；
//   投递过而结果未知的另在清单里记 maybeSentAt，提示可能已经收到。
// 按下主按钮时先把清单写好、整个目录挪进 `intake/<id>/`，再上传：扩展中途被系统结束，下次打开 Oryn 仍能接着处理；发出去之后删掉它。
// 401（没配对、令牌被吊销）只提示先打开 Oryn 完成连接，并丢弃这次分享（主 App 发现吊销后同样会清空组容器）。
import Foundation
import UIKit

/// 文案：语言跟随 Oryn 的界面语言（组内偏好 `lang`），没有时跟随系统。
enum L10n {
  static let bundle: Bundle = {
    let lang = IntakeGroup.prefs?.lang ?? Locale.preferredLanguages.first ?? "en"
    let code = lang.lowercased().hasPrefix("zh") ? "zh-Hans" : "en"
    guard let path = Bundle.main.path(forResource: code, ofType: "lproj"), let bundle = Bundle(path: path) else {
      return .main
    }
    return bundle
  }()

  static func t(_ key: String) -> String {
    bundle.localizedString(forKey: key, value: key, table: nil)
  }

  static func f(_ key: String, _ args: CVarArg...) -> String {
    String(format: t(key), arguments: args)
  }
}

/// 落点的选择：新线程，或列表里的一项（按 `IntakeTargetItem.key`）。
enum IntakeChoice: Equatable {
  case newThread
  case target(String)
}

/// 上传进度回调（URLSession 的任务代理，在主线程上转给模型）。
final class UploadProgress: NSObject, URLSessionTaskDelegate {
  private let onSent: @MainActor (Int64) -> Void

  init(_ onSent: @escaping @MainActor (Int64) -> Void) {
    self.onSent = onSent
  }

  func urlSession(
    _ session: URLSession, task: URLSessionTask, didSendBodyData bytesSent: Int64, totalBytesSent: Int64,
    totalBytesExpectedToSend: Int64
  ) {
    let onSent = self.onSent
    Task { @MainActor in onSent(totalBytesSent) }
  }
}

@MainActor
final class ShareModel: ObservableObject {
  enum Phase: Equatable {
    case loading
    case ready
    case working
    case done(String)
    case blocked(String)
  }

  @Published private(set) var phase: Phase = .loading
  @Published private(set) var content = SharedContent()
  @Published private(set) var targets: [IntakeTargetItem] = []
  @Published private(set) var projects: [IntakeProject] = []
  @Published private(set) var refreshing = false
  @Published private(set) var progress: Double = 0
  @Published private(set) var status = ""
  @Published private(set) var thumbnails: [String: UIImage] = [:]
  @Published private(set) var avatars: [String: UIImage] = [:]
  @Published var choice: IntakeChoice?
  @Published var projectId: String?
  @Published var note = ""

  private weak var context: NSExtensionContext?
  private let conversation: String?
  private let id = Intake.newId()
  private var limits: IntakeLimits?
  private var prefs: IntakePrefs?
  private var store: IntakeStore?
  private var api: IntakeAPI?
  private var work: Task<Void, Never>?
  private var stopped = false
  private let session: URLSession = {
    let config = URLSessionConfiguration.ephemeral
    config.timeoutIntervalForRequest = 60
    config.waitsForConnectivity = false
    return URLSession(configuration: config)
  }()

  init(context: NSExtensionContext?, conversation: String?) {
    self.context = context
    self.conversation = conversation
  }

  // MARK: - 界面读的派生状态

  var hasNote: Bool { !note.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty }

  var selectedTarget: IntakeTargetItem? {
    guard case .target(let key) = choice else { return nil }
    return targets.first { $0.key == key }
  }

  /// 写了话要先选落点才能发；没写话随时可以存入。
  var primaryEnabled: Bool { phase == .ready && (!hasNote || choice != nil) }

  var primaryTitle: String { L10n.t(hasNote ? "action.send" : "action.save") }

  // MARK: - 生命周期

  func start() {
    guard let prefs = IntakeGroup.prefs, let store = IntakeGroup.store else {
      phase = .blocked(L10n.t("blocked.connect"))
      return
    }
    self.prefs = prefs
    self.store = store
    guard let server = prefs.server, let token = IntakeToken.read(server: server),
      let api = IntakeAPI(server: server, token: token)
    else {
      phase = .blocked(L10n.t("blocked.connect"))
      return
    }
    self.api = api
    if let snapshot = prefs.loadTargets() { apply(snapshot.data) }
    store.clearStaging()
    let dir: URL
    do {
      dir = try store.stage(id)
    } catch {
      phase = .blocked(L10n.t("blocked.unavailable"))
      return
    }
    Task {
      let loaded = await ShareItems.load(context, into: dir)
      content = loaded
      if phase == .loading { phase = .ready }
      await makeThumbnails(loaded.files)
    }
    Task { await refresh() }
  }

  /// 导航栏的取消：发送中是停止（转成待处理），否则丢弃这次分享。
  func cancel() {
    if phase == .working {
      stop()
      return
    }
    store?.remove(id)
    context?.cancelRequest(withError: NSError(domain: NSCocoaErrorDomain, code: NSUserCancelledError))
  }

  /// 停止发送：已经存成待处理的清单留着，提示打开 Oryn 继续。
  func stop() {
    stopped = true
    work?.cancel()
  }

  func submit() {
    guard primaryEnabled, let store else { return }
    let target = selectedTarget
    let trimmed = note.trimmingCharacters(in: .whitespacesAndNewlines)
    let manifest = IntakeManifest(
      id: id, createdAt: Intake.nowMillis(), text: content.sharedText, note: trimmed.isEmpty ? nil : trimmed,
      target: target?.threadId.map(IntakeManifest.Target.init(threadId:)),
      files: content.files.map(\.manifestFile))
    let dir: URL
    do {
      dir = try store.commit(manifest)
    } catch {
      phase = .blocked(L10n.t("blocked.unavailable"))
      return
    }
    let pool = target?.pool ?? "attachments"
    let limit = limits.map { pool == "library" ? $0.libraryBytes : $0.attachmentBytes }
    switch IntakeRoute.decide(note: trimmed, fileSizes: content.files.map(\.size), fileLimit: limit) {
    case .save(.noNote):
      finish(L10n.t("done.saved"))
    case .save(.slashCommand):
      finish(L10n.t("done.savedSlash"))
    case .save(.tooLarge):
      finish(L10n.t("done.savedLarge"))
    case .send:
      phase = .working
      progress = 0
      work = Task { await send(manifest, dir: dir, target: target, pool: pool) }
    }
  }

  // MARK: - 落点

  private func apply(_ data: IntakeTargets) {
    targets = data.targets
    projects = data.projects ?? projects
    limits = data.limits ?? limits
    var next: [String: UIImage] = [:]
    for t in data.targets {
      next[t.key] = avatars[t.key] ?? Self.avatar(t)
    }
    avatars = next
    if case .target(let key)? = choice, !targets.contains(where: { $0.key == key }) {
      choice = nil
    }
    if choice == nil, let index = data.index(forConversation: conversation) {
      choice = .target(targets[index].key)
    }
    if let pid = projectId, !projects.contains(where: { $0.id == pid }) {
      projectId = nil
    }
  }

  private func refresh() async {
    guard let api, let prefs else { return }
    refreshing = true
    defer { refreshing = false }
    let (outcome, data) = await call(api.listTargets())
    switch outcome {
    case .ok:
      guard let data, let list = IntakeAPI.targets(data) else { return }
      prefs.saveTargets(list, fetchedAt: Intake.nowMillis())
      apply(list)
    case .unauthorized:
      if phase == .loading || phase == .ready {
        store?.remove(id)
        phase = .blocked(L10n.t("blocked.connect"))
      }
    case .unknown, .rejected:
      break
    }
  }

  private static func avatar(_ t: IntakeTargetItem) -> UIImage? {
    let a = t.avatar
    let kind = a?.kind ?? (t.kind == "assistant" || t.kind == "bot" ? "assistant" : "thread")
    let args = NotifyAvatarArgs(kind: kind, icon: a?.icon, color: a?.color, image: nil, hash: a?.hash)
    return NotificationAvatarRenderer.renderPNG(args, px: 96).flatMap(UIImage.init(data:))
  }

  private func makeThumbnails(_ files: [StagedFile]) async {
    for f in files where f.isImage {
      let url = f.url
      let image = await Task.detached(priority: .utility) { ShareItems.thumbnail(url, px: 180) }.value
      if let image { thumbnails[f.file] = image }
    }
  }

  // MARK: - 发送

  private func send(_ initial: IntakeManifest, dir: URL, target: IntakeTargetItem?, pool: String) async {
    guard let api, let store else { return }
    var manifest = initial
    var threadId = target?.threadId
    if let target, threadId == nil {
      // 全局助手或 Bot 的主线还没建：先取（服务端顺带创建）
      guard let request = api.mainThread(for: target) else { return fail(.rejected(0)) }
      status = L10n.t("status.sending")
      let (outcome, data) = await call(request)
      guard outcome == .ok, let resolved = data.flatMap(IntakeAPI.threadId) else {
        return fail(outcome == .ok ? .rejected(0) : outcome)
      }
      threadId = resolved
      manifest.target = IntakeManifest.Target(threadId: resolved)
      try? store.update(manifest)
    }

    var ids: [String] = []
    let total = Double(max(manifest.files.reduce(Int64(0)) { $0 + $1.size }, 1))
    var before: Int64 = 0
    for (i, f) in manifest.files.enumerated() {
      status = L10n.f("status.uploading", i + 1, manifest.files.count)
      let done = before
      let (outcome, data) = await upload(
        api.upload(pool: pool, name: f.name), file: dir.appendingPathComponent(f.file, isDirectory: false)
      ) { [weak self] sent in
        self?.progress = min(Double(done + sent) / total, 1)
      }
      guard outcome == .ok, let uploaded = data.flatMap(IntakeAPI.uploadedId) else {
        return fail(outcome == .ok ? .rejected(0) : outcome)
      }
      ids.append(uploaded)
      before += f.size
    }
    progress = 1
    status = L10n.t("status.sending")
    let message = IntakeCompose.message(note: manifest.note ?? "", shared: manifest.text)
    // 先记下再发：没等到应答、或扩展半途被系统结束时，主 App 都知道这份可能已经收到
    manifest.maybeSentAt = Intake.nowMillis()
    try? store.update(manifest)

    if let threadId {
      let request = api.postMessage(threadId: threadId, message: message, key: id, pool: pool, ids: ids)
      var (outcome, _) = await call(request)
      if outcome == .unknown && !stopped {
        (outcome, _) = await call(request)
      }
      guard outcome == .ok else { return fail(outcome, posted: manifest) }
      store.remove(id)
      finish(L10n.t("done.sent"))
    } else {
      let (outcome, _) = await call(api.createThread(prompt: message, projectId: projectId, attachments: ids))
      guard outcome == .ok else { return fail(outcome, posted: manifest) }
      store.remove(id)
      finish(L10n.t("done.created"))
    }
  }

  /// 发不出去：401 提示重新连接并丢弃，其余保留为待处理分享。`posted` 是已经投递过的清单：结果未知时说明可能已经收到，
  /// 确定没受理时去掉「可能已发出」的记号。
  private func fail(_ outcome: IntakeOutcome, posted: IntakeManifest? = nil) {
    if outcome == .unauthorized {
      store?.remove(id)
      phase = .blocked(L10n.t("blocked.connect"))
      return
    }
    if var posted {
      // 这句长，又要主人据此决定要不要重发：多留几秒
      if outcome == .unknown { return finish(L10n.t("done.savedUnsure"), seconds: 5) }
      posted.maybeSentAt = nil
      try? store?.update(posted)
    }
    finish(L10n.t(stopped ? "done.savedStopped" : "done.savedFailed"))
  }

  private func finish(_ message: String, seconds: Double = 1.2) {
    phase = .done(message)
    Task {
      try? await Task.sleep(nanoseconds: UInt64(seconds * 1_000_000_000))
      context?.completeRequest(returningItems: [], completionHandler: nil)
    }
  }

  /// 关掉提示（没配对时的「关闭」）。
  func close() {
    store?.remove(id)
    context?.cancelRequest(withError: NSError(domain: NSCocoaErrorDomain, code: NSUserCancelledError))
  }

  // MARK: - 网络

  private func call(_ request: URLRequest) async -> (IntakeOutcome, Data?) {
    do {
      let (data, response) = try await session.data(for: request)
      return (IntakeOutcome.classify(status: (response as? HTTPURLResponse)?.statusCode), data)
    } catch {
      return (.unknown, nil)
    }
  }

  /// 从文件流式上传（不把文件读进内存）。
  private func upload(_ request: URLRequest, file: URL, onSent: @escaping @MainActor (Int64) -> Void) async -> (
    IntakeOutcome, Data?
  ) {
    do {
      let (data, response) = try await session.upload(
        for: request, fromFile: file, delegate: UploadProgress(onSent))
      return (IntakeOutcome.classify(status: (response as? HTTPURLResponse)?.statusCode), data)
    } catch {
      return (.unknown, nil)
    }
  }
}
