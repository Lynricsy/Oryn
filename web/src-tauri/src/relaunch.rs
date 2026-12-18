//! 重启进程（更新安装后、切换服务器丢掉旧远程能力时）。
//!
//! macOS 不直接用 `AppHandle::restart`：Tauri 2.12.2 起它在旧进程还活着时就 `open -n` 新实例，
//! 同一 bundle 两个实例并存，程序坞给新实例另开一个未固定的图标，固定的那个失去运行指示，
//! 点它又把窗口带到新图标上（tauri-apps/tauri#16449，截至 2.13.1 未修）。
//! 这里改为先起一个脱离的 `/bin/sh` 等待进程，旧进程退出后它再 `open`，新实例落回固定的图标。
//! 其它平台与不在 `.app` 内运行（`tauri dev`）时仍走 Tauri 的重启。

use tauri::AppHandle;

/// 重启当前进程，不返回。
pub fn restart(app: &AppHandle) -> ! {
    #[cfg(target_os = "macos")]
    mac::restart(app);
    app.restart()
}

/// 等待进程的脚本。参数：`$1` open 命令、`$2` 旧进程 PID、`$3` bundle、`$4` 可执行文件，其余原样传给新实例。
/// 路径都作参数传入，从不拼进脚本。每 50 ms 查一次旧进程（僵尸算已退出），最多 10 秒；
/// 然后经 LaunchServices 打开 bundle，失败时直接运行可执行文件。
#[cfg(any(target_os = "macos", all(test, unix)))]
const WAIT_THEN_OPEN: &str = r#"open=$1 pid=$2 bundle=$3 exe=$4
shift 4
i=0
while kill -0 "$pid" 2>/dev/null; do
  case $(/bin/ps -o stat= -p "$pid" 2>/dev/null) in *Z*) break ;; esac
  i=$((i + 1))
  [ "$i" -ge 200 ] && break
  sleep 0.05
done
if [ "$#" -gt 0 ]; then
  "$open" -n "$bundle" --args "$@" && exit 0
else
  "$open" -n "$bundle" && exit 0
fi
exec "$exe" "$@"
"#;

/// `…/X.app/Contents/MacOS/bin` → `…/X.app`；不在 bundle 内时为 `None`。
#[cfg(any(target_os = "macos", test))]
fn bundle_of(exe: &std::path::Path) -> Option<&std::path::Path> {
    let macos = exe.parent()?;
    let contents = macos.parent()?;
    let bundle = contents.parent()?;
    (macos.file_name()? == "MacOS"
        && contents.file_name()? == "Contents"
        && bundle.extension()? == "app")
        .then_some(bundle)
}

/// 起脱离的等待进程：自己的进程组、stdio 全接 `/dev/null`，旧进程退出后它仍在，且不会因写已关闭的管道而中止。
#[cfg(any(target_os = "macos", all(test, unix)))]
fn spawn_waiter(
    open: &str,
    pid: u32,
    bundle: &std::path::Path,
    exe: &std::path::Path,
    args: impl IntoIterator<Item = std::ffi::OsString>,
) -> std::io::Result<()> {
    use std::os::unix::process::CommandExt;
    use std::process::{Command, Stdio};

    Command::new("/bin/sh")
        .arg("-c")
        .arg(WAIT_THEN_OPEN)
        .arg("oryn-relaunch")
        .arg(open)
        .arg(pid.to_string())
        .arg(bundle)
        .arg(exe)
        .args(args)
        .stdin(Stdio::null())
        .stdout(Stdio::null())
        .stderr(Stdio::null())
        .process_group(0)
        .spawn()
        .map(drop)
}

#[cfg(target_os = "macos")]
mod mac {
    use std::time::Duration;

    use serde_json::json;
    use tauri::{AppHandle, Manager};

    use crate::eventlog;

    /// 安排好重新打开后退出；安排失败时返回，由调用方退回 Tauri 的重启。
    /// 路径与参数取自 Tauri 的重启所用的同一来源：启动时缓存、拒绝含符号链接的路径（更新已替换了 bundle）。
    pub fn restart(app: &AppHandle) {
        let env = app.env();
        let Ok(exe) = tauri::process::current_binary(&env) else {
            return;
        };
        let Some(bundle) = super::bundle_of(&exe) else {
            return;
        };
        let args = env.args_os.into_iter().skip(1);
        if let Err(e) = super::spawn_waiter("/usr/bin/open", std::process::id(), bundle, &exe, args)
        {
            eventlog::log("relaunch.error", json!({"error": e.to_string()}));
            return;
        }
        exit(app)
    }

    /// 与 `AppHandle::restart` 相同的退出方式：主线程上收不到事件循环的退出事件，直接清理后退出；
    /// 其它线程请求事件循环退出（触发 `RunEvent::Exit`），然后等进程结束。
    fn exit(app: &AppHandle) -> ! {
        if objc2::MainThreadMarker::new().is_some() {
            app.cleanup_before_exit();
            std::process::exit(0);
        }
        app.exit(0);
        loop {
            std::thread::sleep(Duration::MAX);
        }
    }
}

#[cfg(test)]
mod tests {
    use std::path::Path;

    use super::bundle_of;

    #[test]
    fn bundle_is_found_only_for_an_executable_inside_an_app() {
        assert_eq!(
            bundle_of(Path::new(
                "/Applications/Oryn.app/Contents/MacOS/oryn-desktop"
            )),
            Some(Path::new("/Applications/Oryn.app"))
        );
        for p in [
            "/tmp/target/release/oryn-desktop",
            "/Applications/Oryn/Contents/MacOS/oryn-desktop",
            "/Applications/Oryn.app/MacOS/oryn-desktop",
            "/Applications/Oryn.app/Contents/oryn-desktop",
        ] {
            assert_eq!(bundle_of(Path::new(p)), None, "{p}");
        }
    }

    #[cfg(unix)]
    mod waiter {
        use std::path::Path;
        use std::process::Command;
        use std::time::{Duration, Instant};

        use super::super::spawn_waiter;

        /// 等 `path` 出现并返回内容（等待进程是脱离的，只能看它留下的结果）。
        fn wait_for(path: &Path) -> String {
            let deadline = Instant::now() + Duration::from_secs(15);
            loop {
                if let Ok(s) = std::fs::read_to_string(path) {
                    if s.ends_with('\n') {
                        return s;
                    }
                }
                assert!(
                    Instant::now() < deadline,
                    "waiter never ran {}",
                    path.display()
                );
                std::thread::sleep(Duration::from_millis(20));
            }
        }

        /// 写一个桩脚本：记下运行时旧进程是否还活着与收到的参数，以 `status` 退出。
        fn stub(dir: &Path, name: &str, pid: u32, status: i32) -> String {
            use std::os::unix::fs::PermissionsExt;
            let out = dir.join(format!("{name}.out"));
            let path = dir.join(name);
            let script = format!(
            "#!/bin/sh\nif kill -0 {pid} 2>/dev/null; then s=alive; else s=exited; fi\nprintf '%s|%s\\n' \"$s\" \"$*\" > '{}'\nexit {status}\n",
            out.display()
        );
            std::fs::write(&path, script).unwrap();
            std::fs::set_permissions(&path, std::fs::Permissions::from_mode(0o755)).unwrap();
            path.to_string_lossy().into_owned()
        }

        #[test]
        fn new_instance_opens_only_after_the_old_process_exits() {
            let dir = tempfile::tempdir().unwrap();
            let mut old = Command::new("sleep").arg("0.4").spawn().unwrap();
            let open = stub(dir.path(), "open", old.id(), 0);
            let bundle = dir.path().join("Oryn.app");
            spawn_waiter(
                &open,
                old.id(),
                &bundle,
                Path::new("/nonexistent"),
                ["--x".into(), "a b".into()],
            )
            .unwrap();
            old.wait().unwrap();
            let got = wait_for(&dir.path().join("open.out"));
            assert_eq!(
                got,
                format!("exited|-n {} --args --x a b\n", bundle.display())
            );
        }

        #[test]
        fn executable_runs_directly_when_open_fails() {
            let dir = tempfile::tempdir().unwrap();
            let mut old = Command::new("sleep").arg("0.2").spawn().unwrap();
            let open = stub(dir.path(), "open", old.id(), 1);
            let exe = stub(dir.path(), "exe", old.id(), 0);
            let bundle = dir.path().join("Oryn.app");
            spawn_waiter(
                &open,
                old.id(),
                &bundle,
                Path::new(&exe),
                std::iter::empty(),
            )
            .unwrap();
            old.wait().unwrap();
            assert_eq!(
                wait_for(&dir.path().join("open.out")),
                format!("exited|-n {}\n", bundle.display())
            );
            assert_eq!(wait_for(&dir.path().join("exe.out")), "exited|\n");
        }
    }
}
