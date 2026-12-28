// 请系统把屏幕横过来、竖回去（手机上放大桌面时用）。只请求界面方向，不自己转画面：系统键盘跟着界面方向走。
// tao 的根视图控制器自己存着允许的方向和状态栏显隐，各有一个 setter 可以改；
// 只请求不改允许的方向，手机一动系统就会按重力转回去。
import UIKit

@MainActor
final class ScreenTurn {
  static let shared = ScreenTurn()

  /// 第一次转之前允许的方向，还给系统时放回去
  private var allowed: UIInterfaceOrientationMask?

  func turn(_ to: String?, controller: UIViewController?) {
    guard let controller, let scene = controller.view.window?.windowScene else { return }
    switch to {
    case "landscape":
      // 状态栏的时钟会压在画面上
      hideStatusBar(true, on: controller)
      apply(.landscape, controller, scene)
    case "portrait":
      hideStatusBar(false, on: controller)
      apply(.portrait, controller, scene)
    default:
      guard let allowed else { return }
      self.allowed = nil
      hideStatusBar(false, on: controller)
      // 手机还横着拿就留在横屏，否则竖回来（锁着竖屏时系统不会自己转）
      let held = UIDevice.current.orientation.isLandscape
      set(allowed, on: controller)
      if !held { request(.portrait, controller, scene) }
    }
  }

  private func apply(
    _ mask: UIInterfaceOrientationMask, _ controller: UIViewController, _ scene: UIWindowScene
  ) {
    if allowed == nil { allowed = controller.supportedInterfaceOrientations }
    set(mask, on: controller)
    request(mask, controller, scene)
  }

  private func set(_ mask: UIInterfaceOrientationMask, on controller: UIViewController) {
    let selector = NSSelectorFromString("setSupportedInterfaceOrientations:")
    guard let method = class_getInstanceMethod(type(of: controller), selector) else { return }
    typealias Setter = @convention(c) (AnyObject, Selector, UInt) -> Void
    unsafeBitCast(method_getImplementation(method), to: Setter.self)(
      controller, selector, mask.rawValue)
  }

  private func hideStatusBar(_ hidden: Bool, on controller: UIViewController) {
    let selector = NSSelectorFromString("setPrefersStatusBarHidden:")
    guard let method = class_getInstanceMethod(type(of: controller), selector) else { return }
    typealias Setter = @convention(c) (AnyObject, Selector, ObjCBool) -> Void
    unsafeBitCast(method_getImplementation(method), to: Setter.self)(
      controller, selector, ObjCBool(hidden))
  }

  private func request(
    _ mask: UIInterfaceOrientationMask, _ controller: UIViewController, _ scene: UIWindowScene
  ) {
    guard #available(iOS 16.0, *) else { return }
    controller.setNeedsUpdateOfSupportedInterfaceOrientations()
    scene.requestGeometryUpdate(.iOS(interfaceOrientations: mask)) { error in
      NSLog("oryn: 系统没有转屏：%@", error.localizedDescription)
    }
  }
}
