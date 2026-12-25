#!/bin/sh
# 密钥环（Secret Service，org.freedesktop.secrets）的启动包装：/usr/local/share/dbus-1/services 下的同名激活文件指向这里，
# 程序第一次访问密钥环时由各块屏的 session dbus 拉起，随总线一起结束。
#
# orb 没有登录流程来解锁密钥环，直接启动会在桌面上弹设密码的窗口，没有显示时直接失败。这里在还没有任何密钥环时放一个
# 空密码的 login（没有 default 文件时它就是默认集合），守护进程启动后即为已解锁。内容以明文存在 0600 的文件里：密钥环只解决
# 程序兼容，不防同一用户下的其它进程。已有的密钥环（含主人自己设了密码的）不动。
#
# gnome-keyring 每条总线一个守护进程，多个进程同时写同一个文件会丢条目，所以非 main 屏由 orbd 以
# ORYN_KEYRING_DATA_HOME 指定各自的目录。
set -eu

if [ -n "${ORYN_KEYRING_DATA_HOME:-}" ]; then
	export XDG_DATA_HOME="$ORYN_KEYRING_DATA_HOME"
fi
dir="${XDG_DATA_HOME:-$HOME/.local/share}/keyrings"

if [ ! -e "$dir/default" ] && [ -z "$(find "$dir" -maxdepth 1 -name '*.keyring' -print -quit 2>/dev/null)" ]; then
	(
		umask 077
		mkdir -p "$dir"
		tmp="$(mktemp "$dir/.login.XXXXXX")"
		printf '[keyring]\ndisplay-name=Login\nctime=0\nmtime=0\nlock-on-idle=false\nlock-after=false\n' >"$tmp"
		# 几个激活名可能同时触发：ln 不覆盖已有文件，后到的保留先到的那份。
		ln "$tmp" "$dir/login.keyring" 2>/dev/null || [ -e "$dir/login.keyring" ]
		rm -f "$tmp"
	)
fi

exec /usr/bin/gnome-keyring-daemon "$@"
