// 分享进来（M52）：组容器与设备令牌的取用，iOS 分享扩展与主 App 插件共用（只在 Apple 平台编译；纯逻辑在 IntakeShared.swift）。
// - 组容器：App Group `group.com.lynricsy.oryn`（主 App 与扩展的 entitlements 都列了它，见 ci/ios-entitlements.sh 与 ios/project.yml）；
// - 设备令牌：壳的 Rust（`secrets.rs` 的 KeychainStore）存在钥匙串通用密码里，service `com.lynricsy.oryn`、account = 服务器 origin
//   （组内偏好 `server` 与它逐字相同），不指定访问组，落在主 App 的默认组 `<Team ID>.com.lynricsy.oryn`（keychain-access-groups 的第一项）。
//   扩展的 entitlements 列了同一个组，这里按 Info.plist 的 `OrynAppIdentifierPrefix` 展开后读，不另存副本；前缀没展开（不签名的构建）时
//   不指定访问组。可访问性是 Rust 写入时的缺省（设备解锁时），分享扩展只在解锁时运行。
import Foundation
import Security

enum IntakeGroup {
  static var defaults: UserDefaults? { UserDefaults(suiteName: Intake.appGroup) }

  /// 组容器；没有 App Group 权限（不签名的构建在部分模拟器上）时为 nil。
  static var container: URL? {
    FileManager.default.containerURL(forSecurityApplicationGroupIdentifier: Intake.appGroup)
  }

  static var prefs: IntakePrefs? { defaults.map(IntakePrefs.init(defaults:)) }

  static var store: IntakeStore? { container.map(IntakeStore.init(root:)) }
}

enum IntakeToken {
  static let service = "com.lynricsy.oryn"

  /// 主 App 默认钥匙串组；Info.plist 里没有展开过的前缀时为 nil。
  static var accessGroup: String? {
    guard let prefix = Bundle.main.object(forInfoDictionaryKey: "OrynAppIdentifierPrefix") as? String,
      !prefix.isEmpty, !prefix.contains("$(")
    else { return nil }
    return prefix + service
  }

  /// 读设备令牌（UTF-8）；没有或读失败为 nil（失败的状态码记日志，不记令牌）。
  static func read(server: String) -> String? {
    var q: [String: Any] = [
      kSecClass as String: kSecClassGenericPassword,
      kSecAttrService as String: service,
      kSecAttrAccount as String: server,
      kSecReturnData as String: true,
      kSecMatchLimit as String: kSecMatchLimitOne,
    ]
    if let group = accessGroup { q[kSecAttrAccessGroup as String] = group }
    var out: CFTypeRef?
    let status = SecItemCopyMatching(q as CFDictionary, &out)
    guard status == errSecSuccess, let data = out as? Data, let token = String(data: data, encoding: .utf8),
      !token.isEmpty
    else {
      PushLog.info("intake.token status=\(status) group=\(accessGroup ?? "default")")
      return nil
    }
    return token
  }
}
