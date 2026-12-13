// Oryn 分享扩展（M52 S3）的入口：系统分享面板选了 Oryn（或顶部的建议行）后系统实例化本类（Info.plist 的 NSExtensionPrincipalClass），
// 界面是 SwiftUI（ShareView），状态与网络在 ShareModel。契约见 docs/protocol.md「iOS 分享扩展」。
import Intents
import SwiftUI
import UIKit

final class ShareViewController: UIViewController {
  private var model: ShareModel?

  override func viewDidLoad() {
    super.viewDidLoad()
    let conversation = (extensionContext?.intent as? INSendMessageIntent)?.conversationIdentifier
    let model = ShareModel(context: extensionContext, conversation: conversation)
    self.model = model
    let host = UIHostingController(rootView: ShareView(model: model))
    addChild(host)
    host.view.translatesAutoresizingMaskIntoConstraints = false
    view.addSubview(host.view)
    NSLayoutConstraint.activate([
      host.view.leadingAnchor.constraint(equalTo: view.leadingAnchor),
      host.view.trailingAnchor.constraint(equalTo: view.trailingAnchor),
      host.view.topAnchor.constraint(equalTo: view.topAnchor),
      host.view.bottomAnchor.constraint(equalTo: view.bottomAnchor),
    ])
    host.didMove(toParent: self)
    model.start()
  }
}
