//! Windows 系统分享面板：`IDataTransferManagerInterop::GetForWindow` 取主窗口的 `DataTransferManager`，
//! 在 `DataRequested` 里填 `DataPackage`，再 `ShowShareUIForWindow`；不需要 MSIX 包身份。
//!
//! 系统不回报用户选了什么或取消了：面板弹出即 `shared`。未真机验收：任何一步失败都交回 `None`（`unsupported`）。

use std::cell::RefCell;
use std::ffi::c_void;

use tauri::{AppHandle, Manager};
use tauri_plugin_oryn_mobile::ShareSheetArgs;
use tokio::sync::oneshot;
use windows::core::{factory, Interface, Ref, Result, HSTRING};
use windows::ApplicationModel::DataTransfer::{
    DataPackage, DataRequestedEventArgs, DataTransferManager,
};
use windows::Foundation::{TypedEventHandler, Uri};
use windows::Storage::{IStorageItem, StorageFile};
use windows::Win32::Foundation::HWND;
use windows::Win32::System::WinRT::{RoInitialize, RO_INIT_MULTITHREADED};
use windows::Win32::UI::Shell::IDataTransferManagerInterop;
use windows_collections::IIterable;

/// `Properties.Title` 必填；页面没给标题时用它。
const FALLBACK_TITLE: &str = "Oryn";

thread_local! {
    /// 上一次登记的 `DataRequested` 处理器：同一窗口的 `DataTransferManager` 是同一个对象，每次分享先撤掉旧的。只在主线程读写。
    static REGISTERED: RefCell<Option<(DataTransferManager, i64)>> = const { RefCell::new(None) };
}

/// 在主线程上调起分享面板；`None` = 原生调用失败。
pub async fn show(app: &AppHandle, args: ShareSheetArgs) -> Option<&'static str> {
    let window = app.get_webview_window(crate::host::MAIN)?;
    // 裸指针不是 Send：按整数带进主线程闭包
    let hwnd = window.hwnd().ok()?.0 as isize;
    let (reply, answer) = oneshot::channel();
    app.run_on_main_thread(move || {
        let _ = reply.send(present(HWND(hwnd as *mut c_void), args).is_ok());
    })
    .ok()?;
    answer.await.ok()?.then_some("shared")
}

fn present(hwnd: HWND, args: ShareSheetArgs) -> Result<()> {
    let interop = factory::<DataTransferManager, IDataTransferManagerInterop>()?;
    // SAFETY: hwnd 是本进程主窗口的有效句柄，在创建它的主线程上调用
    let manager: DataTransferManager = unsafe { interop.GetForWindow(hwnd)? };
    REGISTERED.with(|r| {
        if let Some((old, token)) = r.borrow_mut().take() {
            let _ = old.RemoveDataRequested(token);
        }
    });
    let token = manager.DataRequested(&TypedEventHandler::new(
        move |_, e: Ref<DataRequestedEventArgs>| match e.as_ref() {
            Some(e) => fill(e, &args),
            None => Ok(()),
        },
    ))?;
    REGISTERED.with(|r| *r.borrow_mut() = Some((manager, token)));
    // SAFETY: 同上
    unsafe { interop.ShowShareUIForWindow(hwnd) }
}

/// 系统要内容时填 `DataPackage`。文件要异步取 `StorageFile`：拿 deferral，在后台线程取完再交。
fn fill(e: &DataRequestedEventArgs, args: &ShareSheetArgs) -> Result<()> {
    let request = e.Request()?;
    let data = request.Data()?;
    data.Properties()?.SetTitle(&HSTRING::from(
        args.title.as_deref().unwrap_or(FALLBACK_TITLE),
    ))?;
    if let Some(text) = &args.text {
        data.SetText(&HSTRING::from(text.as_str()))?;
    }
    if let Some(url) = &args.url {
        data.SetWebLink(&Uri::CreateUri(&HSTRING::from(url.as_str()))?)?;
    }
    if !args.files.is_empty() {
        let deferral = request.GetDeferral()?;
        let paths: Vec<String> = args.files.iter().map(|f| f.path.clone()).collect();
        std::thread::spawn(move || {
            let _ = attach_files(&data, &paths);
            let _ = deferral.Complete();
        });
    }
    Ok(())
}

fn attach_files(data: &DataPackage, paths: &[String]) -> Result<()> {
    // SAFETY: 新线程进入多线程套间，WinRT 存储 API 需要；线程随即结束，不配对 RoUninitialize
    let _ = unsafe { RoInitialize(RO_INIT_MULTITHREADED) };
    let mut items = Vec::with_capacity(paths.len());
    for p in paths {
        let file = StorageFile::GetFileFromPathAsync(&HSTRING::from(p.as_str()))?.join()?;
        items.push(Some(file.cast::<IStorageItem>()?));
    }
    data.SetStorageItemsReadOnly(&IIterable::<IStorageItem>::from(items))
}
