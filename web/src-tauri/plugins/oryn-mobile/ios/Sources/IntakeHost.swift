// 分享进来（M52 S3）在主 App 这一侧的原生部分：组内偏好、落点快照与系统建议行、待处理分享的回放与清理。
// 命令（OrynMobilePlugin 转到这里，只给壳的 Rust 调用）：
// - intakePrefsSet {server, lang}：写组内偏好；server 为 null（注销 / 吊销 / 换服务器）或与之前不同时清空偏好与全部待处理分享；
// - intakeTargetsSet {targets: IntakeShortcut[]} → {published}：写落点快照（扩展打开时先显示它，再自己刷新），并为每个落点 donate
//   一条发出方向的 INSendMessageIntent（conversationIdentifier = 线程 id，群组图像 ≥ 360 px），系统据此在分享面板顶部给出建议行；
// - intakePending：扫描 `<组容器>/intake/`（删掉过期与清单不合法的），把最早的一份以插件事件 `share`（source = extension）交给壳；
// - shareAck {id}：删掉 `<组容器>/intake/<id>/`。
// 壳的 `Shares` 只留最新一次、并把被取代的旧分享 ack 掉，所以这里一次只交出一份：交出去还没 ack 的 id 在本进程里不会再交，
// ack 之后下一次 intakePending 再交下一份。
import Foundation
import Intents

struct IntakePrefsArgs: Decodable {
  let server: String?
  let lang: String?
}

struct IntakeTargetsArgs: Decodable {
  let targets: [IntakeShortcut]
}

struct IntakeTargetsOut: Encodable {
  let published: Int
}

struct ShareAckArgs: Decodable {
  let id: String
}

/// `setActivity` 的载荷（Handoff，M52 S5）。
struct ActivityArgs: Decodable {
  struct Activity: Decodable {
    let url: String
    let title: String
  }

  /// 与 Info.ios.plist 的 NSUserActivityTypes、macOS 的 Info.macos.plist 同一个类型。
  static let activityType = "com.lynricsy.oryn.view"

  let activity: Activity?
}

final class IntakeHost {
  static let shared = IntakeHost()

  /// 系统建议行的 donation 分组：每次先删掉上一批再 donate，旧落点不会留在分享面板里。
  static let donationGroup = "com.lynricsy.oryn.intake"
  /// 群组图像边长（像素）：系统要求至少 360。
  static let suggestionAvatarPx: CGFloat = 384

  private let queue = DispatchQueue(label: "com.lynricsy.oryn.intake")
  /// 已交给壳、还没 ack 的那一份。只在 `queue` 上读写。
  private var emitted: String?

  func setPrefs(_ args: IntakePrefsArgs) {
    queue.sync {
      guard let prefs = IntakeGroup.prefs else { return }
      if prefs.set(server: args.server, lang: args.lang) {
        IntakeGroup.store?.clearAll()
        emitted = nil
        INInteraction.delete(with: Self.donationGroup, completion: nil)
      }
      PushLog.info("intake.prefs server=\(args.server != nil) lang=\(args.lang ?? "-")")
    }
  }

  /// 写快照、删旧 donation、逐个 donate；全部 donate 回调之后再回 `published`（成功 donate 的条数）。
  func setTargets(_ shortcuts: [IntakeShortcut], done: @escaping (Int) -> Void) {
    let valid = shortcuts.filter { Intake.validThreadId($0.threadId) }
    if let prefs = IntakeGroup.prefs, prefs.server != nil {
      let data = IntakeTargets.fromShortcuts(valid, previous: prefs.loadTargets()?.data)
      prefs.saveTargets(data, fetchedAt: Intake.nowMillis())
    }
    // 插件按 iOS 13 编译（Package.swift）；App 的最低版本是 15，这条分支实际走不到
    guard #available(iOS 14.0, *) else {
      queue.async { done(0) }
      return
    }
    INInteraction.delete(with: Self.donationGroup) { _ in
      let group = DispatchGroup()
      var published = 0
      let lock = NSLock()
      for s in valid {
        group.enter()
        Self.interaction(for: s).donate { error in
          if let error {
            PushLog.info("intake.donate error=\((error as NSError).code)")
          } else {
            lock.lock()
            published += 1
            lock.unlock()
          }
          group.leave()
        }
      }
      group.notify(queue: self.queue) {
        PushLog.info("intake.targets count=\(valid.count) published=\(published)")
        done(published)
      }
    }
  }

  /// 扫描待处理分享；还有交出去没 ack 的就什么也不交。
  func pending(emit: @escaping (IntakeShareEvent) -> Void) {
    queue.async {
      guard let store = IntakeGroup.store else { return }
      let list = store.scan(now: Intake.nowMillis())
      if let id = self.emitted, list.contains(where: { $0.manifest.id == id }) { return }
      self.emitted = nil
      guard let first = list.first else { return }
      self.emitted = first.manifest.id
      PushLog.info("intake.pending count=\(list.count) files=\(first.manifest.files.count)")
      emit(first.event())
    }
  }

  func ack(_ id: String) {
    queue.sync {
      IntakeGroup.store?.remove(id)
      if emitted == id { emitted = nil }
    }
  }

  /// 发出方向的群组会话：没有 recipients、带 speakableGroupName 与群组图像（Apple 的 Share Suggestions 做法）。
  @available(iOS 14.0, *)
  private static func interaction(for s: IntakeShortcut) -> INInteraction {
    let name = INSpeakableString(spokenPhrase: s.title)
    let intent = INSendMessageIntent(
      recipients: nil,
      outgoingMessageType: .outgoingMessageText,
      content: nil,
      speakableGroupName: name,
      conversationIdentifier: s.threadId,
      serviceName: nil,
      sender: nil,
      attachments: nil)
    if let png = NotificationAvatarRenderer.renderPNG(avatar(for: s), px: suggestionAvatarPx) {
      intent.setImage(INImage(imageData: png), forParameterNamed: \.speakableGroupName)
    }
    let interaction = INInteraction(intent: intent, response: nil)
    interaction.direction = .outgoing
    interaction.groupIdentifier = donationGroup
    return interaction
  }

  /// 落点头像（`NotificationAvatar`）转成绘制参数；没有时按落点类型取线程或全局助手的缺省。
  private static func avatar(for s: IntakeShortcut) -> NotifyAvatarArgs {
    if let a = s.avatar {
      return NotifyAvatarArgs(kind: a.kind, icon: a.icon, color: a.color, image: nil, hash: a.hash)
    }
    let kind = s.kind == "assistant" || s.kind == "bot" ? "assistant" : "thread"
    return NotifyAvatarArgs(kind: kind, icon: nil, color: nil, image: nil, hash: nil)
  }
}
