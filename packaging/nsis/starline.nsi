; Starline Windows NSIS Installer
; Requires NSIS 3.x (Unicode + MUI2)
;
; Build example (invoked by scripts/build-release.ps1):
;   makensis /DVERSION=0.2.1 /DVI_VERSION=0.2.1.0 /DDIST_DIR=..\..\dist\release\_stage_installer /DOUT_FILE=..\..\dist\release\starline-v0.2.1-windows-amd64-setup.exe starline.nsi

Unicode true
SetCompressor /SOLID lzma

!ifndef VERSION
  !define VERSION "0.2.1"
!endif

!ifndef VI_VERSION
  !define VI_VERSION "0.2.1.0"
!endif

!ifndef DIST_DIR
  !define DIST_DIR "..\..\dist\release\_stage_installer"
!endif

!ifndef OUT_FILE
  !define OUT_FILE "..\..\dist\release\starline-v${VERSION}-windows-amd64-setup.exe"
!endif

!define APP_NAME "Starline"
!define APP_EXE "starline.exe"
!define CTL_EXE "starlinectl.exe"
!define SVC_EXE "starline-svc.exe"
!define SVC_NAME "StarlineService"
!define PUBLISHER "Starline Contributors"
!define UNINSTALL_KEY "Software\Microsoft\Windows\CurrentVersion\Uninstall\Starline"
!define AUTOSTART_KEY "Software\Microsoft\Windows\CurrentVersion\Run"
!define SM_DIR "$SMPROGRAMS\${APP_NAME}"

Name "${APP_NAME} ${VERSION}"
OutFile "${OUT_FILE}"
InstallDir "$PROGRAMFILES64\${APP_NAME}"
InstallDirRegKey HKLM "${UNINSTALL_KEY}" "InstallLocation"
RequestExecutionLevel admin
ShowInstDetails show
ShowUnInstDetails show

; Version metadata
VIProductVersion "${VI_VERSION}"
VIAddVersionKey "ProductName" "${APP_NAME}"
VIAddVersionKey "CompanyName" "${PUBLISHER}"
VIAddVersionKey "FileDescription" "${APP_NAME} Installer"
VIAddVersionKey "FileVersion" "${VERSION}"
VIAddVersionKey "ProductVersion" "${VERSION}"
VIAddVersionKey "LegalCopyright" "MIT License (c) ${PUBLISHER}"

!include "MUI2.nsh"
!include "LogicLib.nsh"
!include "FileFunc.nsh"

; MUI2 settings
!define MUI_ICON "..\..\assets\starline.ico"
!define MUI_UNICON "..\..\assets\starline.ico"
!define MUI_ABORTWARNING
!define MUI_FINISHPAGE_RUN
!define MUI_FINISHPAGE_RUN_FUNCTION LaunchStarlineUnelevated
!define MUI_FINISHPAGE_RUN_TEXT "启动 ${APP_NAME}"
!define MUI_FINISHPAGE_RUN_NOTCHECKED

!insertmacro MUI_PAGE_WELCOME
!insertmacro MUI_PAGE_LICENSE "${DIST_DIR}\LICENSE"
!insertmacro MUI_PAGE_COMPONENTS
!insertmacro MUI_PAGE_DIRECTORY
!insertmacro MUI_PAGE_INSTFILES
!insertmacro MUI_PAGE_FINISH

!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES

!insertmacro MUI_LANGUAGE "SimpChinese"
!insertmacro MUI_LANGUAGE "English"

; ---------------------------------------------------------------------------
; Helpers / Macros
; ---------------------------------------------------------------------------
!macro BestEffortRecoverSysProxy
  ${If} ${FileExists} "$INSTDIR\${CTL_EXE}"
    DetailPrint "正在尝试还原残留系统代理设置..."
    nsExec::ExecToLog '"$INSTDIR\${CTL_EXE}" sysproxy recover'
    Pop $0
    ${If} $0 != 0
      DetailPrint "提示：sysproxy recover 未能连接运行中的守护进程（退出码 $0），可忽略。"
    ${EndIf}
  ${EndIf}
!macroend

!macro WaitForServiceStopped
  DetailPrint "正在等待 ${SVC_NAME} 服务完全停止..."
  StrCpy $R9 0
  ${Do}
    nsExec::ExecToStack '"$SYSDIR\sc.exe" query ${SVC_NAME}'
    Pop $0
    Pop $1
    ${If} $0 != 0
      ; Service does not exist or cannot be queried.
      ${ExitDo}
    ${EndIf}
    nsExec::ExecToLog '"$SYSDIR\cmd.exe" /c ""$SYSDIR\sc.exe" query ${SVC_NAME} | "$SYSDIR\findstr.exe" /I /C:"STOPPED" >nul"'
    Pop $0
    ${If} $0 == 0
      ${ExitDo}
    ${EndIf}
    IntOp $R9 $R9 + 1
    ${If} $R9 >= 30
      DetailPrint "提示：等待 ${SVC_NAME} 停止超时（15s），继续执行后续步骤。"
      ${ExitDo}
    ${EndIf}
    Sleep 500
  ${Loop}
!macroend

Var AllowedUserSID

; ValidateUserSID checks $R2 strictly matches S-1-[0-9] (with single '-' separators,
; no leading/trailing '-', no quotes/spaces, length 5..184). Sets $R3 to "ok" or "bad".
Function ValidateUserSID
  StrCpy $R3 "bad"
  StrLen $R4 $R2
  ${If} $R4 < 5
  ${OrIf} $R4 > 184
    Return
  ${EndIf}
  StrCpy $R5 $R2 4
  StrCmpS $R5 "S-1-" 0 +2
    Goto sid_prefix_ok
  Return
  sid_prefix_ok:
  StrCpy $R5 $R2 1 -1
  StrCmpS $R5 "-" 0 +2
    Return
  StrCpy $R7 "-" ; previous char (trailing '-' of "S-1-") rejects leading '-' and '--'
  StrCpy $R6 4
  ${DoWhile} $R6 < $R4
    StrCpy $R5 $R2 1 $R6
    StrCmpS $R5 "-" sid_is_dash
    StrCmpS $R5 "0" sid_is_digit
    StrCmpS $R5 "1" sid_is_digit
    StrCmpS $R5 "2" sid_is_digit
    StrCmpS $R5 "3" sid_is_digit
    StrCmpS $R5 "4" sid_is_digit
    StrCmpS $R5 "5" sid_is_digit
    StrCmpS $R5 "6" sid_is_digit
    StrCmpS $R5 "7" sid_is_digit
    StrCmpS $R5 "8" sid_is_digit
    StrCmpS $R5 "9" sid_is_digit
    Return
    sid_is_dash:
      StrCmpS $R7 "-" 0 +2
        Return
    sid_is_digit:
      StrCpy $R7 $R5
      IntOp $R6 $R6 + 1
  ${Loop}
  ; Match the Windows SID validation in the service installer before any changes.
  System::Call 'advapi32::ConvertStringSidToSidW(w R2, *p .r0) i.r1'
  ${If} $1 != 0
    System::Call 'kernel32::LocalFree(p r0)'
    StrCpy $R3 "ok"
  ${EndIf}
FunctionEnd

; ---------------------------------------------------------------------------
; Initialization
; ---------------------------------------------------------------------------
Function LaunchStarlineUnelevated
  ; Launch through Explorer so the UI starts in the interactive user's shell context.
  Exec '"$WINDIR\explorer.exe" "$INSTDIR\${APP_EXE}"'
FunctionEnd

Function .onInit
  SetRegView 64
  SetShellVarContext all
  ${GetParameters} $R1
  ClearErrors
  ${GetOptions} $R1 "/USER_SID=" $R2
  ${If} ${Errors}
    StrCpy $AllowedUserSID ""
  ${Else}
    Call ValidateUserSID
    ${If} $R3 != "ok"
      MessageBox MB_ICONSTOP|MB_OK "无效的 /USER_SID 参数。请提供有效的 Windows SID（S-1-...）。" /SD IDOK
      SetErrorLevel 87
      Abort
    ${EndIf}
    StrCpy $AllowedUserSID $R2
  ${EndIf}
FunctionEnd

Function un.onInit
  SetRegView 64
  SetShellVarContext all
FunctionEnd

; ---------------------------------------------------------------------------
; Installer Sections
; ---------------------------------------------------------------------------
Section "${APP_NAME} 核心程序（必选）" SEC_CORE
  SectionIn RO

  ; Best-effort restore of residual system proxy before stopping any running daemon
  !insertmacro BestEffortRecoverSysProxy

  ; The service runs from ProgramData. Only its installer may stop it, after
  ; validating and staging the replacement and saving the previous state.
  ; Note: WM_CLOSE hides the main window to tray; /F ensures exit if still alive.
  ; Proxy recovery was attempted above and RecoverIfDirty() also runs on next launch.
  nsExec::ExecToLog '"$SYSDIR\taskkill.exe" /IM ${APP_EXE} /T'
  Sleep 500
  nsExec::ExecToLog '"$SYSDIR\taskkill.exe" /F /IM ${APP_EXE} /T'

  SetOutPath "$INSTDIR"
  File "${DIST_DIR}\${APP_EXE}"
  File "${DIST_DIR}\${CTL_EXE}"
  File "${DIST_DIR}\${SVC_EXE}"
  File "${DIST_DIR}\LICENSE"
  File "${DIST_DIR}\THIRD_PARTY_NOTICES.txt"

  ; Ship the matching Skill without modifying user agent settings.
  SetOutPath "$INSTDIR\skills\starline"
  File "${DIST_DIR}\skills\starline\SKILL.md"

  ; Bundled web frontend dist
  SetOutPath "$INSTDIR\web\dist"
  File /r "${DIST_DIR}\web\dist\*.*"

  ; Core directory placeholder (external GPL-3.0 mihomo.exe resides here)
  SetOutPath "$INSTDIR\core"
  CreateDirectory "$INSTDIR\core"
  File /nonfatal /r "${DIST_DIR}\core\*.*"

  ; Write uninstaller
  SetOutPath "$INSTDIR"
  WriteUninstaller "$INSTDIR\uninstall.exe"

  ; Register (or upgrade existing) and start privileged helper service (best-effort; do not leave broken install).
  ; Under RequestExecutionLevel admin with separate-admin UAC credentials, CurrentProcessUserSID()
  ; resolves to the elevated admin account. Callers deploying for a non-admin interactive user may
  ; pass /USER_SID=S-1-... to bind the Named Pipe DACL to that user SID explicitly.
  DetailPrint "正在注册并启动 Windows 服务 ${SVC_NAME}..."
  ${If} $AllowedUserSID != ""
    nsExec::ExecToLog '"$INSTDIR\${SVC_EXE}" install --reinstall --allowed-user-sid "$AllowedUserSID"'
  ${Else}
    DetailPrint "提示：若通过独立管理员账户提权安装，请在普通用户登录后的「设置 → 服务与 TUN」中一键修复管道权限，或使用 /USER_SID=S-1-... 重新安装。"
    nsExec::ExecToLog '"$INSTDIR\${SVC_EXE}" install --reinstall'
  ${EndIf}
  Pop $0
  ${If} $0 != 0
    DetailPrint "提示：${SVC_EXE} install --reinstall 返回退出码 $0，可在安装后通过管理员命令行重试。"
  ${EndIf}

  ; Start Menu shortcuts
  CreateDirectory "${SM_DIR}"
  CreateShortCut "${SM_DIR}\${APP_NAME}.lnk" "$INSTDIR\${APP_EXE}" "" "$INSTDIR\${APP_EXE}" 0
  CreateShortCut "${SM_DIR}\卸载 ${APP_NAME}.lnk" "$INSTDIR\uninstall.exe" "" "$INSTDIR\uninstall.exe" 0

  ; Standard Add/Remove Programs registry entries
  WriteRegStr HKLM "${UNINSTALL_KEY}" "DisplayName" "${APP_NAME}"
  WriteRegStr HKLM "${UNINSTALL_KEY}" "DisplayVersion" "${VERSION}"
  WriteRegStr HKLM "${UNINSTALL_KEY}" "Publisher" "${PUBLISHER}"
  WriteRegStr HKLM "${UNINSTALL_KEY}" "InstallLocation" "$INSTDIR"
  WriteRegStr HKLM "${UNINSTALL_KEY}" "DisplayIcon" "$INSTDIR\${APP_EXE},0"
  WriteRegStr HKLM "${UNINSTALL_KEY}" "UninstallString" '"$INSTDIR\uninstall.exe"'
  WriteRegStr HKLM "${UNINSTALL_KEY}" "QuietUninstallString" '"$INSTDIR\uninstall.exe" /S'
  WriteRegDWORD HKLM "${UNINSTALL_KEY}" "NoModify" 1
  WriteRegDWORD HKLM "${UNINSTALL_KEY}" "NoRepair" 1

  ${GetSize} "$INSTDIR" "/S=0K" $0 $1 $2
  IntFmt $0 "0x%08X" $0
  WriteRegDWORD HKLM "${UNINSTALL_KEY}" "EstimatedSize" "$0"
SectionEnd

Section "桌面快捷方式" SEC_DESKTOP
  CreateShortCut "$DESKTOP\${APP_NAME}.lnk" "$INSTDIR\${APP_EXE}" "" "$INSTDIR\${APP_EXE}" 0
SectionEnd

Section /o "开机自动启动（当前用户）" SEC_AUTOSTART
  ; Note: writes to the elevated installer token's HKCU Run key; when elevating via
  ; a separate admin account, toggle launch-at-login from Starline Settings instead.
  WriteRegStr HKCU "${AUTOSTART_KEY}" "${APP_NAME}" '"$INSTDIR\${APP_EXE}" --silent'
SectionEnd

!insertmacro MUI_FUNCTION_DESCRIPTION_BEGIN
  !insertmacro MUI_DESCRIPTION_TEXT ${SEC_CORE} "安装 Starline 主程序、starlinectl CLI、starline-svc 服务、Web 界面及 core 占位说明。"
  !insertmacro MUI_DESCRIPTION_TEXT ${SEC_DESKTOP} "在公共桌面创建 Starline 启动快捷方式。"
  !insertmacro MUI_DESCRIPTION_TEXT ${SEC_AUTOSTART} "登录后在托盘自动启动 Starline（默认不勾选）。"
!insertmacro MUI_FUNCTION_DESCRIPTION_END

; ---------------------------------------------------------------------------
; Uninstaller
; ---------------------------------------------------------------------------
Section "Uninstall"
  ; 1. Best-effort restore of residual system proxy while daemon may still accept CLI call
  !insertmacro BestEffortRecoverSysProxy

  ; 2. Stop running Starline GUI/daemon cleanly, then force-terminate if stuck
  DetailPrint "正在停止运行中的 ${APP_EXE}..."
  nsExec::ExecToLog '"$SYSDIR\taskkill.exe" /IM ${APP_EXE} /T'
  Sleep 800
  nsExec::ExecToLog '"$SYSDIR\taskkill.exe" /F /IM ${APP_EXE} /T'

  ; 3. Stop and uninstall StarlineService cleanly (wait until STOPPED before removing binaries)
  DetailPrint "正在停止并卸载 Windows 服务 ${SVC_NAME}..."
  nsExec::ExecToLog '"$SYSDIR\sc.exe" stop ${SVC_NAME}'
  !insertmacro WaitForServiceStopped
  ${If} ${FileExists} "$INSTDIR\${SVC_EXE}"
    nsExec::ExecToLog '"$INSTDIR\${SVC_EXE}" uninstall'
    Pop $0
    ${If} $0 != 0
      DetailPrint "提示：${SVC_EXE} uninstall 返回退出码 $0，尝试 sc.exe delete 清理..."
      nsExec::ExecToLog '"$SYSDIR\sc.exe" delete ${SVC_NAME}'
    ${EndIf}
  ${Else}
    nsExec::ExecToLog '"$SYSDIR\sc.exe" delete ${SVC_NAME}'
  ${EndIf}

  ; 4. Remove shortcuts and optional autostart entry
  Delete "$DESKTOP\${APP_NAME}.lnk"
  Delete "${SM_DIR}\${APP_NAME}.lnk"
  Delete "${SM_DIR}\卸载 ${APP_NAME}.lnk"
  RMDir "${SM_DIR}"
  DeleteRegValue HKCU "${AUTOSTART_KEY}" "${APP_NAME}"

  ; 5. Remove installed files and directories (preserve unknown user-added files in core\)
  Delete "$INSTDIR\${APP_EXE}"
  Delete "$INSTDIR\${CTL_EXE}"
  Delete "$INSTDIR\${SVC_EXE}"
  Delete "$INSTDIR\LICENSE"
  Delete "$INSTDIR\THIRD_PARTY_NOTICES.txt"
  Delete "$INSTDIR\uninstall.exe"
  RMDir /r "$INSTDIR\web"
  Delete "$INSTDIR\skills\starline\SKILL.md"
  RMDir "$INSTDIR\skills\starline"
  RMDir "$INSTDIR\skills"
  Delete "$INSTDIR\core\README-core.txt"
  RMDir "$INSTDIR\core"
  RMDir "$INSTDIR"

  ; 6. Remove Add/Remove Programs registration
  DeleteRegKey HKLM "${UNINSTALL_KEY}"

  ; 7. Ask whether to remove per-user data (%LOCALAPPDATA%\starline); default KEEP (No)
  ;    In silent uninstall (/S), always preserve user data to avoid accidental data loss.
  IfSilent keep_user_data
    ; Note: $LOCALAPPDATA refers to the elevated uninstaller token's AppData\Local.
    ; If uninstalled using a separate admin credential, standard users' data is untouched.
    StrCpy $R0 "$LOCALAPPDATA\starline"
    IfFileExists "$R0\*.*" 0 keep_user_data
      MessageBox MB_YESNO|MB_ICONQUESTION|MB_DEFBUTTON2 \
        "是否同时删除用户数据目录中的配置、订阅与日志？$\r$\n$\r$\n$R0$\r$\n$\r$\n选择「否」（默认）将保留您的数据，以便日后重新安装时继续使用。" \
        IDYES remove_user_data IDNO keep_user_data
      remove_user_data:
        DetailPrint "正在删除用户数据目录：$R0"
        RMDir /r "$R0"
  keep_user_data:
SectionEnd
