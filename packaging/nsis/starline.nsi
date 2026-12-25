; Starline Windows NSIS Installer
; Requires NSIS 3.x (Unicode + MUI2)
;
; Build example (invoked by scripts/build-release.ps1):
;   makensis /DVERSION=0.2.0 /DVI_VERSION=0.2.0.0 /DDIST_DIR=..\..\dist\release\_stage_installer /DOUT_FILE=..\..\dist\release\starline-v0.2.0-windows-amd64-setup.exe starline.nsi

Unicode true
SetCompressor /SOLID lzma

!ifndef VERSION
  !define VERSION "0.2.0"
!endif

!ifndef VI_VERSION
  !define VI_VERSION "0.2.0.0"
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
; Initialization
; ---------------------------------------------------------------------------
Function LaunchStarlineUnelevated
  ; Launch through Explorer so the UI starts in the interactive user's shell context.
  Exec '"$WINDIR\explorer.exe" "$INSTDIR\${APP_EXE}"'
FunctionEnd

Function .onInit
  SetRegView 64
  SetShellVarContext all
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

  ; Stop any running instance cleanly before overwriting binaries (best-effort)
  IfFileExists "$INSTDIR\${SVC_EXE}" 0 +3
    DetailPrint "正在停止已有 ${SVC_NAME} 服务..."
    nsExec::ExecToLog 'sc.exe stop ${SVC_NAME}'
  nsExec::ExecToLog 'taskkill.exe /IM ${APP_EXE} /T'
  Sleep 500
  nsExec::ExecToLog 'taskkill.exe /F /IM ${APP_EXE} /T'

  SetOutPath "$INSTDIR"
  File "${DIST_DIR}\${APP_EXE}"
  File "${DIST_DIR}\${CTL_EXE}"
  File "${DIST_DIR}\${SVC_EXE}"
  File "${DIST_DIR}\LICENSE"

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

  ; Register and start privileged helper service (best-effort; do not leave broken install)
  DetailPrint "正在注册 Windows 服务 ${SVC_NAME}..."
  nsExec::ExecToLog '"$INSTDIR\${SVC_EXE}" install'
  Pop $0
  ${If} $0 != 0
    DetailPrint "提示：${SVC_EXE} install 返回退出码 $0，可在安装后通过管理员命令行重试。"
  ${Else}
    DetailPrint "正在启动 Windows 服务 ${SVC_NAME}..."
    nsExec::ExecToLog 'sc.exe start ${SVC_NAME}'
    Pop $1
    ${If} $1 != 0
      DetailPrint "提示：sc.exe start ${SVC_NAME} 返回退出码 $1（若服务已在运行或未配置内核可忽略）。"
    ${EndIf}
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
  WriteRegStr HKCU "${AUTOSTART_KEY}" "${APP_NAME}" '"$INSTDIR\${APP_EXE}"'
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
  IfFileExists "$INSTDIR\${CTL_EXE}" 0 skip_recover
    DetailPrint "正在尝试还原残留系统代理设置..."
    nsExec::ExecToLog '"$INSTDIR\${CTL_EXE}" sysproxy recover'
    Pop $0
    ${If} $0 != 0
      DetailPrint "提示：sysproxy recover 未能连接运行中的守护进程（退出码 $0），可忽略。"
    ${EndIf}
  skip_recover:

  ; 2. Stop running Starline GUI/daemon cleanly, then force-terminate if stuck
  DetailPrint "正在停止运行中的 ${APP_EXE}..."
  nsExec::ExecToLog 'taskkill.exe /IM ${APP_EXE} /T'
  Sleep 800
  nsExec::ExecToLog 'taskkill.exe /F /IM ${APP_EXE} /T'

  ; 3. Stop and uninstall StarlineService cleanly
  DetailPrint "正在停止并卸载 Windows 服务 ${SVC_NAME}..."
  nsExec::ExecToLog 'sc.exe stop ${SVC_NAME}'
  Sleep 1000
  IfFileExists "$INSTDIR\${SVC_EXE}" 0 svc_fallback_delete
    nsExec::ExecToLog '"$INSTDIR\${SVC_EXE}" uninstall'
    Pop $0
    ${If} $0 != 0
      DetailPrint "提示：${SVC_EXE} uninstall 返回退出码 $0，尝试 sc.exe delete 清理..."
      nsExec::ExecToLog 'sc.exe delete ${SVC_NAME}'
    ${EndIf}
    Goto svc_done
  svc_fallback_delete:
    nsExec::ExecToLog 'sc.exe delete ${SVC_NAME}'
  svc_done:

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
  Delete "$INSTDIR\uninstall.exe"
  RMDir /r "$INSTDIR\web"
  Delete "$INSTDIR\core\README-core.txt"
  RMDir "$INSTDIR\core"
  RMDir "$INSTDIR"

  ; 6. Remove Add/Remove Programs registration
  DeleteRegKey HKLM "${UNINSTALL_KEY}"

  ; 7. Ask whether to remove per-user data (%LOCALAPPDATA%\starline); default KEEP (No)
  ;    In silent uninstall (/S), always preserve user data to avoid accidental data loss.
  IfSilent keep_user_data
    ; Note: with SetShellVarContext all, $LOCALAPPDATA still points to the launching user's AppData\Local.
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
