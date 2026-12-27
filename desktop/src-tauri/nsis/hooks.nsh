; Check resources before replacing any files. An in-app update has already
; drained roles; wait briefly for the exiting process to release its image.
!macro PeerfoldCheckWritable path
  ${If} ${FileExists} "${path}"
    Push $0
    Push $1
    StrCpy $1 0
    ${Do}
      System::Call 'kernel32::CreateFileW(w "${path}", i 0x40000000, i 7, p 0, i 3, i 0x80, p 0) p.r0'
      ${If} $0 != -1
        System::Call 'kernel32::CloseHandle(p r0)'
        ${Break}
      ${EndIf}
      Sleep 100
      IntOp $1 $1 + 1
      ${If} $1 >= 100
        Pop $1
        Pop $0
        IfSilent +2
          MessageBox MB_OK|MB_ICONSTOP "Peerfold is still running or the install folder is not writable. Save files and choose Stop all and quit in the old app, then retry. No manual uninstall is required. $\r$\n$\r$\nPeerfold 后台仍在运行，或安装目录不可写。请先保存文件，在旧版中选择“停止全部并退出”，再重新运行安装器，无需手动卸载。$\r$\n${path}"
        SetErrorLevel 2
        Abort
      ${EndIf}
    ${Loop}
    Pop $1
    Pop $0
  ${EndIf}
!macroend

!macro NSIS_HOOK_PREINSTALL
  !insertmacro PeerfoldCheckWritable "$INSTDIR\resources\peerfold.exe"
  !insertmacro PeerfoldCheckWritable "$INSTDIR\resources\peerfold-manage.exe"
!macroend
