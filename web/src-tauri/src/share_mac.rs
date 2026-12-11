//! macOS 系统分享面板：`NSSharingServicePicker` 挂在主 WebView（WKWebView）上，锚到页面给的按钮矩形。
//!
//! 未真机验收：任何一步失败都交回 `None`（`unsupported`），页面退到自绘菜单。picker 不收标题：只有标题时把它当文本分享。

use std::cell::{Cell, RefCell};
use std::ffi::c_void;

use objc2::rc::Retained;
use objc2::runtime::{AnyObject, NSObject, NSObjectProtocol, ProtocolObject};
use objc2::{define_class, msg_send, AnyThread, DefinedClass, MainThreadMarker, MainThreadOnly};
use objc2_app_kit::{
    NSSharingService, NSSharingServicePicker, NSSharingServicePickerDelegate, NSView,
};
use objc2_foundation::{NSArray, NSPoint, NSRect, NSRectEdge, NSSize, NSString, NSURL};
use tauri::{AppHandle, Manager};
use tauri_plugin_oryn_mobile::ShareSheetArgs;
use tokio::sync::oneshot;

type Reply = oneshot::Sender<&'static str>;

struct Ivars {
    reply: Cell<Option<Reply>>,
}

define_class!(
    // SAFETY: NSObject 没有子类化要求；ShareDelegate 不实现 Drop
    #[unsafe(super(NSObject))]
    #[thread_kind = MainThreadOnly]
    #[name = "OrynShareSheetDelegate"]
    #[ivars = Ivars]
    struct ShareDelegate;

    unsafe impl NSObjectProtocol for ShareDelegate {}

    unsafe impl NSSharingServicePickerDelegate for ShareDelegate {
        /// 选了某个服务（执行之前）→ `shared`；picker 被关掉时 `service` 为 nil → `dismissed`。
        #[unsafe(method(sharingServicePicker:didChooseSharingService:))]
        fn did_choose(&self, _picker: &NSSharingServicePicker, service: Option<&NSSharingService>) {
            self.answer(if service.is_some() {
                "shared"
            } else {
                "dismissed"
            });
        }
    }
);

impl ShareDelegate {
    fn new(mtm: MainThreadMarker, reply: Reply) -> Retained<Self> {
        let this = Self::alloc(mtm).set_ivars(Ivars {
            reply: Cell::new(Some(reply)),
        });
        // SAFETY: 调父类 NSObject 的 init
        unsafe { msg_send![super(this), init] }
    }

    /// 只回答一次（picker 可能先报选了服务、关闭时再报 nil）。
    fn answer(&self, result: &'static str) {
        if let Some(reply) = self.ivars().reply.take() {
            let _ = reply.send(result);
        }
    }
}

thread_local! {
    /// 当前的 picker 与它的 delegate（picker 对 delegate 是弱引用，必须另外持有）。只在主线程读写；
    /// 留到下一次分享时替换，不在 delegate 回调里释放（回调还在它的方法里）。
    static CURRENT: RefCell<Option<(Retained<NSSharingServicePicker>, Retained<ShareDelegate>)>> =
        const { RefCell::new(None) };
}

/// 调起 picker，等它报结果；`None` = 原生调用失败。
pub async fn show(app: &AppHandle, args: ShareSheetArgs) -> Option<&'static str> {
    let window = app.get_webview_window(crate::host::MAIN)?;
    let (reply, answer) = oneshot::channel();
    window
        .with_webview(move |wv| {
            // 失败时 reply 随之丢弃，下面的 await 得到 Err
            let _ = present(wv.inner(), &args, reply);
        })
        .ok()?;
    answer.await.ok()
}

fn present(webview: *mut c_void, args: &ShareSheetArgs, reply: Reply) -> Option<()> {
    let mtm = MainThreadMarker::new()?;
    // SAFETY: with_webview 在主线程回调，给的是主窗口仍存活的 WKWebView（NSView 的子类），只在回调内借用
    let view: &NSView = unsafe { webview.cast::<NSView>().as_ref()? };

    let mut items: Vec<Retained<AnyObject>> = Vec::new();
    if let Some(text) = args.text.as_deref().or(args.title.as_deref()) {
        items.push(NSString::from_str(text).into_super().into_super());
    }
    if let Some(url) = &args.url {
        items.push(
            NSURL::URLWithString(&NSString::from_str(url))?
                .into_super()
                .into_super(),
        );
    }
    for f in &args.files {
        items.push(NSURL::from_file_path(&f.path)?.into_super().into_super());
    }
    let items = NSArray::from_retained_slice(&items);

    // 上一次的 picker 还开着：先答它 dismissed 再关掉
    CURRENT.with(|c| {
        if let Some((picker, delegate)) = c.borrow_mut().take() {
            delegate.answer("dismissed");
            picker.close();
        }
    });

    // SAFETY: 元素只有 NSString 与 NSURL，都遵循 NSPasteboardWriting
    let picker =
        unsafe { NSSharingServicePicker::initWithItems(NSSharingServicePicker::alloc(), &items) };
    let delegate = ShareDelegate::new(mtm, reply);
    picker.setDelegate(Some(ProtocolObject::from_ref(&*delegate)));

    // anchor 是视口坐标（CSS px = 点，左上为原点）；WKWebView 是 flipped 视图，否则换算成左下为原点
    let bounds = view.bounds();
    let flipped = view.isFlipped();
    let rect = match args.anchor {
        Some(a) => {
            let y = if flipped {
                a.y
            } else {
                bounds.size.height - a.y - a.h
            };
            NSRect::new(
                NSPoint::new(a.x, y),
                NSSize::new(a.w.max(1.0), a.h.max(1.0)),
            )
        }
        None => NSRect::new(
            NSPoint::new(bounds.size.width / 2.0, bounds.size.height / 2.0),
            NSSize::new(1.0, 1.0),
        ),
    };
    // 弹在按钮下方：flipped 视图里下边是 MaxY
    let edge = if flipped {
        NSRectEdge::MaxY
    } else {
        NSRectEdge::MinY
    };
    picker.showRelativeToRect_ofView_preferredEdge(rect, view, edge);
    CURRENT.with(|c| *c.borrow_mut() = Some((picker, delegate)));
    Some(())
}
