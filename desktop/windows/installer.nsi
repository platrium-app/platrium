; An installer for Windows without the Store, for one user and without an administrator:
; makensis -DVERSION=1.2.3 -DFILES=FOLDER -DOUT=FILE installer.nsi

Unicode true
!include MUI2.nsh
!include LogicLib.nsh
!include WinVer.nsh
!include x64.nsh

!define UNINSTALL "Software\Microsoft\Windows\CurrentVersion\Uninstall\Platrium"
!define RUN "Software\Microsoft\Windows\CurrentVersion\Run"
!define WEBVIEW "Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}"
; Where the programs keep what they know.
!define DATA "$LOCALAPPDATA\Platrium"

Name "Platrium"
OutFile "${OUT}"
InstallDir "$LOCALAPPDATA\Programs\Platrium"
RequestExecutionLevel user
SetCompressor /SOLID lzma
ManifestDPIAware true
VIProductVersion "${VERSION}.0"
VIAddVersionKey ProductName "Platrium"
VIAddVersionKey FileDescription "Platrium Setup"
VIAddVersionKey FileVersion "${VERSION}"
VIAddVersionKey ProductVersion "${VERSION}"
VIAddVersionKey LegalCopyright "Platrium"

!define MUI_ICON "${__FILEDIR__}\..\ui\src-tauri\icons\icon.ico"
!define MUI_UNICON "${__FILEDIR__}\..\ui\src-tauri\icons\icon.ico"
; Twice as big as they are shown, for screens with small pixels.
!define MUI_WELCOMEFINISHPAGE_BITMAP "${__FILEDIR__}\installer\side.bmp"
!define MUI_UNWELCOMEFINISHPAGE_BITMAP "${__FILEDIR__}\installer\side.bmp"
!define MUI_HEADERIMAGE
!define MUI_HEADERIMAGE_RIGHT
!define MUI_HEADERIMAGE_BITMAP "${__FILEDIR__}\installer\top.bmp"
!define MUI_ABORTWARNING
!define MUI_WELCOMEPAGE_TITLE "Your files, right in Explorer"
!define MUI_WELCOMEPAGE_TEXT "This installs Platrium ${VERSION} for you. If you have an older version, it is replaced, and you stay signed in."
!define MUI_FINISHPAGE_TITLE "Platrium is installed"
!define MUI_FINISHPAGE_TEXT "Open it and sign in to your server. Your files then appear in Explorer."
!define MUI_FINISHPAGE_RUN_TEXT "Open Platrium"
!define MUI_FINISHPAGE_RUN "$INSTDIR\platrium-desktop.exe"
!insertmacro MUI_PAGE_WELCOME
!insertmacro MUI_PAGE_INSTFILES
!insertmacro MUI_PAGE_FINISH
!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES
!insertmacro MUI_UNPAGE_FINISH
!insertmacro MUI_LANGUAGE English

; Files can't be replaced while they run.
!macro STOP
  DetailPrint "Closing Platrium..."
  nsExec::Exec 'taskkill /f /im platrium-desktop.exe /im platrium-agent.exe /im platrium.exe'
  Pop $0
  Sleep 1000
!macroend

; "add" or "remove". The PATH can be longer than a text can be here, so PowerShell changes it.
!macro CHANGE_PATH WHAT
  InitPluginsDir
  File "/oname=$PLUGINSDIR\path.ps1" "${__FILEDIR__}\path.ps1"
  nsExec::ExecToLog 'powershell -NoProfile -ExecutionPolicy Bypass -File "$PLUGINSDIR\path.ps1" ${WHAT} "$INSTDIR"'
  Pop $0
!macroend

Function .onInit
  ${IfNot} ${RunningX64}
  ${OrIfNot} ${AtLeastBuild} 17763
    MessageBox MB_OK|MB_ICONSTOP "Platrium needs Windows 11, or a 64-bit Windows 10 from version 1809 on." /SD IDOK
    Abort
  ${EndIf}
FunctionEnd

; Shows the window. Windows 11 has it, and nearly every Windows 10.
Function GetWebView
  ReadRegStr $0 HKLM "SOFTWARE\WOW6432Node\${WEBVIEW}" "pv"
  ReadRegStr $1 HKCU "Software\${WEBVIEW}" "pv"
  ${If} "$0$1" != ""
    Return
  ${EndIf}
  DetailPrint "Downloading WebView2 from Microsoft..."
  InitPluginsDir
  nsExec::ExecToLog '"$SYSDIR\curl.exe" -fsSL -o "$PLUGINSDIR\webview.exe" "https://go.microsoft.com/fwlink/p/?LinkId=2124703"'
  Pop $0
  ${If} $0 == 0
    ExecWait '"$PLUGINSDIR\webview.exe" /silent /install' $0
  ${EndIf}
  ${If} $0 != 0
    MessageBox MB_OK|MB_ICONEXCLAMATION "Microsoft's WebView2 could not be installed. Platrium needs it to open its window." /SD IDOK
  ${EndIf}
FunctionEnd

Section
  !insertmacro STOP
  SetOutPath $INSTDIR
  File "${FILES}\platrium-desktop.exe"
  File "${FILES}\platrium-agent.exe"
  File "${FILES}\platrium.exe"
  WriteUninstaller "$INSTDIR\uninstall.exe"
  Call GetWebView

  CreateShortcut "$SMPROGRAMS\Platrium.lnk" "$INSTDIR\platrium-desktop.exe"
  WriteRegStr HKCU "${RUN}" "Platrium" '"$INSTDIR\platrium-desktop.exe" --login'
  !insertmacro CHANGE_PATH add

  WriteRegStr HKCU "${UNINSTALL}" "DisplayName" "Platrium"
  WriteRegStr HKCU "${UNINSTALL}" "DisplayVersion" "${VERSION}"
  WriteRegStr HKCU "${UNINSTALL}" "DisplayIcon" "$INSTDIR\platrium-desktop.exe"
  WriteRegStr HKCU "${UNINSTALL}" "Publisher" "Platrium"
  WriteRegStr HKCU "${UNINSTALL}" "URLInfoAbout" "https://platrium.org"
  WriteRegStr HKCU "${UNINSTALL}" "InstallLocation" "$INSTDIR"
  WriteRegStr HKCU "${UNINSTALL}" "UninstallString" '"$INSTDIR\uninstall.exe"'
  WriteRegStr HKCU "${UNINSTALL}" "QuietUninstallString" '"$INSTDIR\uninstall.exe" /S'
  WriteRegDWORD HKCU "${UNINSTALL}" "NoModify" 1
  WriteRegDWORD HKCU "${UNINSTALL}" "NoRepair" 1
  SectionGetSize 0 $0
  WriteRegDWORD HKCU "${UNINSTALL}" "EstimatedSize" $0
SectionEnd

Section Uninstall
  !insertmacro STOP
  ; Without this, Explorer would go on showing files that nobody can open any more.
  DetailPrint "Taking your files off this computer..."
  nsExec::ExecToLog '"$INSTDIR\platrium-agent.exe" --remove'
  Pop $0
  ${If} $0 == 0
    RMDir /r "${DATA}\accounts"
    RMDir /r "${DATA}\cache"
    Delete "${DATA}\*.*"
    RMDir /r "$LOCALAPPDATA\org.platrium.desktop"
  ${EndIf}

  DeleteRegValue HKCU "${RUN}" "Platrium"
  DeleteRegKey HKCU "${UNINSTALL}"
  !insertmacro CHANGE_PATH remove
  Delete "$SMPROGRAMS\Platrium.lnk"
  Delete "$INSTDIR\platrium-desktop.exe"
  Delete "$INSTDIR\platrium-agent.exe"
  Delete "$INSTDIR\platrium.exe"
  Delete "$INSTDIR\uninstall.exe"
  RMDir "$INSTDIR"

  ${If} ${FileExists} "${DATA}\unsent\*.*"
    MessageBox MB_OK|MB_ICONINFORMATION "Some of your changes were never sent to the server. These files are in ${DATA}\unsent." /SD IDOK
  ${Else}
    RMDir "${DATA}"
  ${EndIf}
SectionEnd
