fn main() {
    // 应用自定义命令：AppManifest::commands 为每个命令生成 `allow-<命令名，下划线换连字符>` 权限。
    // 连接页（本地）只拿 launcher_*（capabilities/launcher.json；移动端另有 launcher-mobile.json）；远程页面的 host_* 在进入应用时于运行期按 origin 添加。
    tauri_build::try_build(tauri_build::Attributes::new().app_manifest(
        tauri_build::AppManifest::new().commands(&[
            "launcher_state",
            "launcher_connect",
            "launcher_cancel",
            "launcher_retry",
            "launcher_open_browser",
            "launcher_change_server",
            "host_ready",
            "host_notify",
            "host_set_status",
            "host_set_language",
            "host_reauth",
            "host_info",
            "host_set_settings",
            "host_check_update",
            "host_install_update",
            "host_change_server",
            // 系统分享面板（M52）：全平台注册，Linux 报 unsupported
            "host_share_stage",
            "host_share_sheet",
            // 桌面自绘标题栏（无系统标题栏）：连接页（capabilities/launcher-desktop.json）与远程页面都可用
            "host_window",
            // 桌面端本机 Agent（bridge 18）：只在桌面注册
            "host_local_agent",
            "host_local_agent_set",
            "host_pick_folder",
            // 快速提问小窗（bridge 19）：只给 quick 窗口（运行期能力 remote-quick）
            "host_quick",
            // 托盘面板（本地页 tray.html，capabilities/tray-panel.json）：只在 Windows / macOS 注册
            "tray_state",
            "tray_action",
            // 移动端（M7）：只在移动端注册，远程能力按平台给权限（webview::HOST_PERMISSIONS）
            "host_mobile_info",
            "host_push_enable",
            "host_push_disable",
            "host_open_external",
            "host_share_ack",
            // 分享进来（M52）：按池导入与落点同步；移动端 S2 起，桌面 S4 起（host_share_ack 同）
            "host_share_import",
            "host_intake_targets_set",
            // Handoff（M52 S5）：全平台注册，iOS 与 macOS 之外空操作
            "host_activity_set",
            "host_set_chrome",
            "host_open_notification_settings",
            "host_orientation_set",
            "host_sync_assistant_avatar",
            "host_clear_notifications",
            "host_health_state",
            "host_health_enable",
            "host_health_disable",
            "host_health_sync",
            "host_tab_bar_set",
            "host_tab_bar_cover",
            "host_sink_set",
            "host_sink_show",
            // 原生页头：只有 iOS 26+ 真正实现
            "host_header_set",
            "host_header_show",
            "host_header_menu",
            // 原生竖栏（iPhone Duo）：只有 iOS 27.1+ 真正实现
            "host_rail_set",
            // 可替换图标：只有 iOS 真正实现
            "host_app_icon_get",
            "host_app_icon_set",
        ]),
    ))
    .unwrap();
}
