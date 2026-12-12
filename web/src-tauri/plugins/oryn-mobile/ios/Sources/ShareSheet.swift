// 系统分享面板（M52 分享出去）：share 载荷 {title?, text?, url?, files: [{path, name, mime}], anchor?: {x, y, w, h}}，
// 应答 {result: "shared" | "dismissed"}。文件是壳暂存在 <app_cache_dir>/share-out/<token>/ 里的（Rust 的 share_sheet.rs 已校验）；
// anchor 是触发按钮在 WebView 里的矩形（CSS px = 点，左上为原点），只有 iPad 的浮层用它。
import UIKit

struct ShareSheetFile: Decodable {
  let path: String
  let name: String
  let mime: String
}

struct ShareSheetAnchor: Decodable {
  let x: Double
  let y: Double
  let w: Double
  let h: Double
}

struct ShareSheetArgs: Decodable {
  let title: String?
  let text: String?
  let url: String?
  let files: [ShareSheetFile]?
  let anchor: ShareSheetAnchor?
}

struct ShareSheetOut: Encodable {
  let result: String
}

/// 给第一个分享项带上标题：邮件之类的目标拿它当主题。
final class ShareSheetItem: NSObject, UIActivityItemSource {
  private let item: Any
  private let subject: String

  init(_ item: Any, subject: String) {
    self.item = item
    self.subject = subject
  }

  func activityViewControllerPlaceholderItem(_ controller: UIActivityViewController) -> Any {
    item
  }

  func activityViewController(
    _ controller: UIActivityViewController, itemForActivityType type: UIActivity.ActivityType?
  ) -> Any? {
    item
  }

  func activityViewController(
    _ controller: UIActivityViewController, subjectForActivityType type: UIActivity.ActivityType?
  ) -> String {
    subject
  }
}

enum ShareSheet {
  /// 分享项：文本、网址、文件；只有标题时把标题当文本。有标题时第一项带上主题。
  static func items(_ args: ShareSheetArgs) -> [Any] {
    let files = args.files ?? []
    var raw: [Any] = []
    if let text = args.text ?? (args.url == nil && files.isEmpty ? args.title : nil) {
      raw.append(text)
    }
    if let s = args.url, let url = URL(string: s) {
      raw.append(url)
    }
    for f in files {
      raw.append(URL(fileURLWithPath: f.path))
    }
    guard let title = args.title, let first = raw.first else { return raw }
    return [ShareSheetItem(first, subject: title)] + raw.dropFirst()
  }

  /// 当前最上层的视图控制器（分享面板要从它 present）。
  static func top(_ root: UIViewController?) -> UIViewController? {
    var vc = root
    while let presented = vc?.presentedViewController, !presented.isBeingDismissed {
      vc = presented
    }
    return vc
  }

  /// iPad 的浮层锚点：有 anchor 用按钮矩形，否则指向视图中心且不画箭头。
  static func anchor(_ popover: UIPopoverPresentationController, in view: UIView, _ a: ShareSheetAnchor?) {
    popover.sourceView = view
    if let a {
      popover.sourceRect = CGRect(x: a.x, y: a.y, width: max(a.w, 1), height: max(a.h, 1))
    } else {
      popover.sourceRect = CGRect(x: view.bounds.midX, y: view.bounds.midY, width: 1, height: 1)
      popover.permittedArrowDirections = []
    }
  }
}
