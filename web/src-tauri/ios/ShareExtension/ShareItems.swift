// 读系统交给扩展的分享内容：文字、网址（至多 1 个）与文件（至多 20 个）。
// 文件经 loadFileRepresentation 取得的临时文件只在回调里有效，回调里就拷进组容器的 `intake-staging/<id>/`；
// 图片缩略图用 ImageIO 按需降采样（不整图解码，扩展内存很紧）。
import Foundation
import ImageIO
import UIKit
import UniformTypeIdentifiers

/// 拷进组容器的一个文件。
struct StagedFile: Identifiable, Equatable {
  /// 组容器里的文件名（同目录不重名）。
  let file: String
  /// 给服务端的原始文件名。
  let name: String
  let mime: String
  let size: Int64
  let url: URL
  let isImage: Bool

  var id: String { file }

  var manifestFile: IntakeManifest.File {
    IntakeManifest.File(name: name, mime: mime, size: size, file: file)
  }
}

/// 读出来的整批内容。
struct SharedContent {
  var text: String?
  var urls: [String] = []
  var files: [StagedFile] = []
  /// 超过 20 个或读不出来的文件数。
  var skipped = 0

  /// 消息里附带的那段文字（文字 + 网址）。
  var sharedText: String? { IntakeCompose.sharedText(text: text, urls: urls) }
}

enum ShareItems {
  static func load(_ context: NSExtensionContext?, into dir: URL) async -> SharedContent {
    var out = SharedContent()
    var taken = Set<String>()
    let providers = (context?.inputItems as? [NSExtensionItem] ?? []).flatMap { $0.attachments ?? [] }
    for provider in providers {
      if let url = await webURL(provider) {
        if out.urls.count < 1 && !out.urls.contains(url) { out.urls.append(url) }
        continue
      }
      if let text = await plainText(provider) {
        out.text = [out.text, text].compactMap { $0 }.joined(separator: "\n")
        continue
      }
      guard out.files.count < Intake.maxFiles else {
        out.skipped += 1
        continue
      }
      if let file = await copyFile(provider, into: dir, taken: taken) {
        taken.insert(file.file)
        out.files.append(file)
      } else {
        out.skipped += 1
      }
    }
    return out
  }

  /// 降采样的缩略图（最长边 `px` 像素）；不是图片或解不开时为 nil。
  static func thumbnail(_ url: URL, px: Int) -> UIImage? {
    let options: [CFString: Any] = [
      kCGImageSourceCreateThumbnailFromImageAlways: true,
      kCGImageSourceCreateThumbnailWithTransform: true,
      kCGImageSourceShouldCacheImmediately: true,
      kCGImageSourceThumbnailMaxPixelSize: px,
    ]
    guard let source = CGImageSourceCreateWithURL(url as CFURL, [kCGImageSourceShouldCache: false] as CFDictionary),
      let image = CGImageSourceCreateThumbnailAtIndex(source, 0, options as CFDictionary)
    else { return nil }
    return UIImage(cgImage: image)
  }

  // MARK: - 各类内容

  /// 网页网址（不是本地文件）。
  private static func webURL(_ provider: NSItemProvider) async -> String? {
    guard provider.hasItemConformingToTypeIdentifier(UTType.url.identifier),
      !provider.hasItemConformingToTypeIdentifier(UTType.fileURL.identifier)
    else { return nil }
    let item = await loadItem(provider, UTType.url.identifier)
    let url = (item as? URL) ?? (item as? String).flatMap(URL.init(string:))
    guard let url, let scheme = url.scheme?.lowercased(), scheme == "http" || scheme == "https" else { return nil }
    return url.absoluteString
  }

  /// 纯文字（不是文件，也不是图片之类带文字表示的内容）。
  private static func plainText(_ provider: NSItemProvider) async -> String? {
    guard provider.hasItemConformingToTypeIdentifier(UTType.plainText.identifier),
      !provider.hasItemConformingToTypeIdentifier(UTType.fileURL.identifier),
      !provider.registeredTypeIdentifiers.contains(where: { id in
        UTType(id).map { $0.conforms(to: .image) || $0.conforms(to: .audiovisualContent) || $0.conforms(to: .pdf) }
          ?? false
      })
    else { return nil }
    let item = await loadItem(provider, UTType.plainText.identifier)
    let text: String?
    if let s = item as? String {
      text = s
    } else if let data = item as? Data {
      text = String(data: data, encoding: .utf8)
    } else if let s = item as? NSAttributedString {
      text = s.string
    } else {
      text = nil
    }
    guard let text, !text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty else { return nil }
    return text
  }

  /// 选最具体的文件表示：图片、音视频优先，其次任意数据。
  private static func fileType(_ provider: NSItemProvider) -> String {
    let ids = provider.registeredTypeIdentifiers
    func first(_ match: (UTType) -> Bool) -> String? {
      ids.first { UTType($0).map(match) ?? false }
    }
    return first { $0.conforms(to: .image) } ?? first { $0.conforms(to: .audiovisualContent) }
      ?? first { $0.conforms(to: .data) && !$0.conforms(to: .url) } ?? UTType.data.identifier
  }

  private static func copyFile(_ provider: NSItemProvider, into dir: URL, taken: Set<String>) async -> StagedFile? {
    let typeId = fileType(provider)
    let type = UTType(typeId)
    let suggested = provider.suggestedName
    return await withCheckedContinuation { (cont: CheckedContinuation<StagedFile?, Never>) in
      _ = provider.loadFileRepresentation(forTypeIdentifier: typeId) { temp, _ in
        guard let temp else {
          cont.resume(returning: nil)
          return
        }
        let ext = temp.pathExtension.isEmpty ? (type?.preferredFilenameExtension ?? "") : temp.pathExtension
        var name = suggested ?? temp.deletingPathExtension().lastPathComponent
        if !ext.isEmpty && (name as NSString).pathExtension.lowercased() != ext.lowercased() {
          name += "." + ext
        }
        let original = Intake.safeFileName(name)
        let file = Intake.uniqueName(original, taken: taken)
        let dest = dir.appendingPathComponent(file, isDirectory: false)
        do {
          try FileManager.default.copyItem(at: temp, to: dest)
        } catch {
          cont.resume(returning: nil)
          return
        }
        let size = (try? dest.resourceValues(forKeys: [.fileSizeKey]))?.fileSize ?? 0
        let fileType = UTType(filenameExtension: (file as NSString).pathExtension) ?? type
        let mime = fileType?.preferredMIMEType ?? type?.preferredMIMEType ?? "application/octet-stream"
        let isImage = (fileType ?? type)?.conforms(to: .image) ?? false
        cont.resume(
          returning: StagedFile(
            file: file, name: original, mime: mime, size: Int64(size), url: dest, isImage: isImage))
      }
    }
  }

  private static func loadItem(_ provider: NSItemProvider, _ typeId: String) async -> NSSecureCoding? {
    await withCheckedContinuation { (cont: CheckedContinuation<NSSecureCoding?, Never>) in
      provider.loadItem(forTypeIdentifier: typeId, options: nil) { item, _ in
        cont.resume(returning: item)
      }
    }
  }
}
