//! macOS 的 Handoff（M52 S5）。
//!
//! 发送：`NSUserActivity`（[`crate::handoff::ACTIVITY_TYPE`]）挂到主窗口（`NSResponder.userActivity`）并 `becomeCurrent`。
//! 接收：tao 0.37 的应用代理 `TaoAppDelegateParent` 只接受浏览器类型（`NSUserActivityTypeBrowsingWeb`）的活动，
//! 其它类型直接丢掉。启动时替换它的 `application:willContinueUserActivityWithType:` 与
//! `application:continueUserActivity:restorationHandler:`：是 Oryn 的类型就自己处理（交给 [`crate::handoff::receive`]
//! 校验），其余转回原实现。类或方法不存在（tao 升级改了名字）时记事件日志 `handoff.unavailable` 并跳过，只发不收。
//!
//! 未真机验收：替换失败只影响接收；发送失败交回错误，页面不受影响。

use std::cell::RefCell;
use std::ffi::c_void;
use std::sync::OnceLock;

use objc2::rc::Retained;
use objc2::runtime::{AnyClass, AnyObject, Bool, Imp, Sel};
use objc2::{sel, AnyThread, MainThreadMarker};
use objc2_app_kit::NSWindow;
use objc2_foundation::{NSString, NSUserActivity, NSURL};
use serde_json::json;
use tauri::{AppHandle, Manager};

use crate::eventlog;
use crate::handoff::{self, Activity, ACTIVITY_TYPE};

/// tao 应用代理的类名（`tao/src/platform_impl/macos/app_delegate.rs`）。
const DELEGATE_CLASS: &std::ffi::CStr = c"TaoAppDelegateParent";

type WillContinue = unsafe extern "C-unwind" fn(&AnyObject, Sel, *mut AnyObject, &NSString) -> Bool;
type Continue = unsafe extern "C-unwind" fn(
    &AnyObject,
    Sel,
    *mut AnyObject,
    &NSUserActivity,
    *mut c_void,
) -> Bool;

/// 替换前的两个实现与收到接力时要用的 AppHandle（只在 [`install`] 里设一次）。
struct Hooks {
    app: AppHandle,
    will_continue: WillContinue,
    continue_activity: Continue,
}

static HOOKS: OnceLock<Hooks> = OnceLock::new();

fn is_ours(activity_type: &NSString) -> bool {
    activity_type.to_string() == ACTIVITY_TYPE
}

/// `application:willContinueUserActivityWithType:`：Oryn 的类型答 YES（系统随后调 continue），其余交给 tao。
unsafe extern "C-unwind" fn will_continue(
    this: &AnyObject,
    sel: Sel,
    app: *mut AnyObject,
    activity_type: &NSString,
) -> Bool {
    if is_ours(activity_type) {
        return Bool::YES;
    }
    match HOOKS.get() {
        // SAFETY: 原实现就是这个签名（tao 的 `application_will_continue_user_activity_with_type`），参数原样转交
        Some(h) => unsafe { (h.will_continue)(this, sel, app, activity_type) },
        None => Bool::NO,
    }
}

/// `application:continueUserActivity:restorationHandler:`：Oryn 的类型取 `webpageURL` 交给 [`handoff::receive`]，
/// 其余交给 tao（浏览器类型照旧转成 `RunEvent::Opened`）。
unsafe extern "C-unwind" fn continue_activity(
    this: &AnyObject,
    sel: Sel,
    app: *mut AnyObject,
    activity: &NSUserActivity,
    restoration: *mut c_void,
) -> Bool {
    let Some(h) = HOOKS.get() else {
        return Bool::NO;
    };
    if !is_ours(&activity.activityType()) {
        // SAFETY: 原实现就是这个签名（tao 的 `application_continue_user_activity`；块指针原样转交）
        return unsafe { (h.continue_activity)(this, sel, app, activity, restoration) };
    }
    match activity.webpageURL().and_then(|u| u.absoluteString()) {
        Some(url) => {
            handoff::receive(&h.app, &url.to_string());
            Bool::YES
        }
        None => {
            eventlog::log("handoff.rejected", json!({"reason": "invalid_url"}));
            Bool::NO
        }
    }
}

/// 启动时（`setup`，主线程）替换 tao 应用代理的两个方法；只做一次。
pub fn install(app: &AppHandle) {
    if HOOKS.get().is_some() {
        return;
    }
    let Some(class) = AnyClass::get(DELEGATE_CLASS) else {
        eventlog::log("handoff.unavailable", json!({"missing": "class"}));
        return;
    };
    let will_sel = sel!(application:willContinueUserActivityWithType:);
    let continue_sel = sel!(application:continueUserActivity:restorationHandler:);
    let (Some(will_m), Some(continue_m)) = (
        class.instance_method(will_sel),
        class.instance_method(continue_sel),
    ) else {
        eventlog::log("handoff.unavailable", json!({"missing": "method"}));
        return;
    };
    // 先记下原实现再替换：替换后的方法一被调用就要用到它们
    // SAFETY: 两个方法的实现签名分别是 WillContinue / Continue（见 tao 的 app_delegate.rs），只改函数指针的类型
    let (orig_will, orig_continue) = unsafe {
        (
            std::mem::transmute::<Imp, WillContinue>(will_m.implementation()),
            std::mem::transmute::<Imp, Continue>(continue_m.implementation()),
        )
    };
    let _ = HOOKS.set(Hooks {
        app: app.clone(),
        will_continue: orig_will,
        continue_activity: orig_continue,
    });
    // SAFETY: 新实现与原实现签名相同，对所有输入都至少与原实现一样安全（不认识的类型原样转交）
    unsafe {
        will_m.set_implementation(std::mem::transmute::<WillContinue, Imp>(will_continue));
        continue_m.set_implementation(std::mem::transmute::<Continue, Imp>(continue_activity));
    }
    eventlog::log("handoff.installed", json!({}));
}

thread_local! {
    /// 当前挂在主窗口上的活动（窗口对它是强引用，这里另持一份以便下次替换时 `invalidate`）。只在主线程读写。
    static CURRENT: RefCell<Option<Retained<NSUserActivity>>> = const { RefCell::new(None) };
}

/// 发布（`Some`）或撤掉（`None`）当前活动：派到主线程执行，不等它完成。
pub fn publish(app: &AppHandle, activity: Option<Activity>) -> Result<(), String> {
    let window = app
        .get_webview_window(crate::host::MAIN)
        .ok_or("main window missing")?;
    let target = window.clone();
    window
        .run_on_main_thread(move || {
            let Ok(ns_window) = target.ns_window() else {
                return;
            };
            apply(ns_window, activity);
        })
        .map_err(|e| e.to_string())
}

fn apply(ns_window: *mut c_void, activity: Option<Activity>) {
    if MainThreadMarker::new().is_none() {
        return;
    }
    // SAFETY: 主线程上，`ns_window` 是主窗口仍存活的 NSWindow，只在本函数内借用
    let Some(window) = (unsafe { ns_window.cast::<NSWindow>().as_ref() }) else {
        return;
    };
    CURRENT.with(|c| {
        if let Some(old) = c.borrow_mut().take() {
            old.invalidate();
        }
    });
    let Some(a) = activity else {
        window.setUserActivity(None);
        return;
    };
    let Some(url) = NSURL::URLWithString(&NSString::from_str(&a.url)) else {
        window.setUserActivity(None);
        return;
    };
    let act = NSUserActivity::initWithActivityType(
        NSUserActivity::alloc(),
        &NSString::from_str(ACTIVITY_TYPE),
    );
    act.setTitle(Some(&NSString::from_str(&a.title)));
    act.setWebpageURL(Some(&url));
    act.setEligibleForHandoff(true);
    window.setUserActivity(Some(&act));
    act.becomeCurrent();
    CURRENT.with(|c| *c.borrow_mut() = Some(act));
}
