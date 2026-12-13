//! macOS「服务」菜单（M52 S4）：在别的 App 里选中文字或文件，右键 →「服务」→「发送到 Oryn」。
//!
//! `Info.macos.plist` 的 `NSServices` 声明两项（文字 `orynSendText`、文件 `orynSendFiles`，`NSPortName = Oryn`），
//! 这里在启动时把 [`ServiceProvider`] 设为 `NSApp.servicesProvider`。系统调用时读剪贴板交来的文字或文件 URL，
//! 变成一次 `source = service` 的分享（[`crate::host::share_in`]）。未真机验收。

use std::cell::RefCell;
use std::ffi::c_void;
use std::path::PathBuf;

use objc2::rc::Retained;
use objc2::runtime::{AnyObject, NSObject, NSObjectProtocol};
use objc2::{define_class, msg_send, DefinedClass, MainThreadMarker, MainThreadOnly};
use objc2_app_kit::{
    NSApplication, NSPasteboard, NSPasteboardTypeFileURL, NSPasteboardTypeString,
    NSUpdateDynamicServices,
};
use objc2_foundation::NSString;
use serde_json::json;
use tauri::AppHandle;
use tauri_plugin_oryn_mobile::ShareSource;

use crate::{eventlog, host, intake};

struct Ivars {
    app: AppHandle,
}

define_class!(
    // SAFETY: NSObject 没有子类化要求；ServiceProvider 不实现 Drop
    #[unsafe(super(NSObject))]
    #[thread_kind = MainThreadOnly]
    #[name = "OrynServiceProvider"]
    #[ivars = Ivars]
    struct ServiceProvider;

    unsafe impl NSObjectProtocol for ServiceProvider {}

    impl ServiceProvider {
        /// `NSServices` 的文字项：`- (void)orynSendText:(NSPasteboard *)pboard userData:(NSString *)data error:(NSString **)error`。
        #[unsafe(method(orynSendText:userData:error:))]
        fn send_text(&self, pboard: &NSPasteboard, _data: Option<&NSString>, _error: *mut c_void) {
            // SAFETY: AppKit 导出的常量，进程内一直有效
            let text = pboard
                .stringForType(unsafe { NSPasteboardTypeString })
                .map(|s| s.to_string());
            self.deliver(text, Vec::new());
        }

        /// `NSServices` 的文件项（`NSSendFileTypes = public.item`）：剪贴板里每项一个文件 URL。
        #[unsafe(method(orynSendFiles:userData:error:))]
        fn send_files(&self, pboard: &NSPasteboard, _data: Option<&NSString>, _error: *mut c_void) {
            let paths: Vec<PathBuf> = pboard
                .pasteboardItems()
                .map(|items| {
                    items
                        .iter()
                        // SAFETY: 同上
                        .filter_map(|item| item.stringForType(unsafe { NSPasteboardTypeFileURL }))
                        .filter_map(|s| url::Url::parse(&s.to_string()).ok())
                        .filter(|u| u.scheme() == "file")
                        .filter_map(|u| u.to_file_path().ok())
                        .collect()
                })
                .unwrap_or_default();
            self.deliver(None, paths);
        }
    }
);

impl ServiceProvider {
    fn new(mtm: MainThreadMarker, app: AppHandle) -> Retained<Self> {
        let this = Self::alloc(mtm).set_ivars(Ivars { app });
        // SAFETY: 调父类 NSObject 的 init
        unsafe { msg_send![super(this), init] }
    }

    fn deliver(&self, text: Option<String>, paths: Vec<PathBuf>) {
        let s = intake::from_paths(
            intake::desktop_id(eventlog::now_ms()),
            ShareSource::Service,
            text,
            &paths,
        );
        if s.text.is_none() && s.files.is_empty() && s.rejected.is_empty() {
            eventlog::log("service.empty", json!({}));
            return;
        }
        host::share_in(&self.ivars().app, s);
    }
}

thread_local! {
    /// `servicesProvider` 是弱引用：在主线程另持一份，进程内一直有效。
    static PROVIDER: RefCell<Option<Retained<ServiceProvider>>> = const { RefCell::new(None) };
}

/// 启动时（`setup`，主线程）注册服务提供者，并让系统重新读取服务清单。
pub fn install(app: &AppHandle) {
    let Some(mtm) = MainThreadMarker::new() else {
        eventlog::log("service.unavailable", json!({"reason": "not_main_thread"}));
        return;
    };
    let provider = ServiceProvider::new(mtm, app.clone());
    let obj: &AnyObject = &provider;
    // SAFETY: provider 实现了 NSServices 声明的两个方法，签名与系统调用的一致
    unsafe { NSApplication::sharedApplication(mtm).setServicesProvider(Some(obj)) };
    NSUpdateDynamicServices();
    PROVIDER.with(|p| *p.borrow_mut() = Some(provider));
}
