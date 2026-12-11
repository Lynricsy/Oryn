; NSIS 安装钩子（tauri.windows.conf.json 的 bundle.windows.nsis.installerHooks）。
; M52 分享进来：在「发送到」菜单里放一个 Oryn 快捷方式，选中的文件作为命令行参数交给 Oryn（已在运行时转给那个实例）。
; MSI 安装包没有这一项。$SENDTO 随安装模式（缺省按当前用户）落在对应用户的 SendTo 目录。

!macro NSIS_HOOK_POSTINSTALL
  CreateShortCut "$SENDTO\${PRODUCTNAME}.lnk" "$INSTDIR\${MAINBINARYNAME}.exe" "" "$INSTDIR\${MAINBINARYNAME}.exe" 0
!macroend

!macro NSIS_HOOK_POSTUNINSTALL
  Delete "$SENDTO\${PRODUCTNAME}.lnk"
!macroend
