; The Windows installer of Serein, built from any system by `make installer`.
; It installs for the person alone, without administrator rights. The
; uninstaller leaves the settings and the readings: they are the person's.

Unicode true
ManifestDPIAware true
!include "MUI2.nsh"

!define APP "Serein"
!define UNINSTALL_KEY "Software\Microsoft\Windows\CurrentVersion\Uninstall\${APP}"
!define WEBVIEW "{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}"

Name "${APP}"
OutFile "${OUTFILE}"
InstallDir "$LOCALAPPDATA\Programs\${APP}"
RequestExecutionLevel user
SetCompressor /SOLID lzma
VIProductVersion "${VERSION}.0"
VIAddVersionKey "ProductName" "${APP}"
VIAddVersionKey "FileDescription" "${APP} installer"
VIAddVersionKey "FileVersion" "${VERSION}"
VIAddVersionKey "ProductVersion" "${VERSION}"
VIAddVersionKey "LegalCopyright" "MIT License"

!define MUI_ICON "${ICON}"
!define MUI_UNICON "${ICON}"
!define MUI_FINISHPAGE_RUN "$INSTDIR\serein.exe"
!define MUI_FINISHPAGE_RUN_TEXT "Open ${APP}"

!insertmacro MUI_PAGE_DIRECTORY
!insertmacro MUI_PAGE_INSTFILES
!insertmacro MUI_PAGE_FINISH
!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES
!insertmacro MUI_LANGUAGE "English"

; Windows does not let a running program be replaced. Closing it stops the
; heating, so that is left to the person.
!macro CLOSED
  !define ID ${__LINE__}
  again_${ID}:
    IfFileExists "$INSTDIR\serein.exe" 0 closed_${ID}
    ClearErrors
    FileOpen $0 "$INSTDIR\serein.exe" a
    IfErrors 0 free_${ID}
    MessageBox MB_RETRYCANCEL|MB_ICONEXCLAMATION "Serein is running. Close its window, which stops the regulation of the mirrors, then try again." /SD IDCANCEL IDRETRY again_${ID}
    SetErrorLevel 2
    Abort "Serein is running."
  free_${ID}:
    FileClose $0
  closed_${ID}:
  !undef ID
!macroend

; Windows 11 and an up-to-date Windows 10 have WebView2, which draws the window.
Function .onInit
  ReadRegStr $0 HKLM "SOFTWARE\WOW6432Node\Microsoft\EdgeUpdate\Clients\${WEBVIEW}" "pv"
  StrCmp $0 "" 0 found
  ReadRegStr $0 HKCU "Software\Microsoft\EdgeUpdate\Clients\${WEBVIEW}" "pv"
  StrCmp $0 "" 0 found
  MessageBox MB_YESNO|MB_ICONQUESTION "Serein needs Microsoft Edge WebView2, which this computer does not have. Open its download page?" /SD IDNO IDNO found
  ExecShell "open" "https://go.microsoft.com/fwlink/p/?LinkId=2124703"
found:
FunctionEnd

Section "Install"
  !insertmacro CLOSED
  SetOutPath "$INSTDIR"
  File "${FROM}\serein.exe"
  File "${FROM}\Licences.txt"
  WriteUninstaller "$INSTDIR\Uninstall.exe"
  CreateShortcut "$SMPROGRAMS\${APP}.lnk" "$INSTDIR\serein.exe"

  WriteRegStr HKCU "${UNINSTALL_KEY}" "DisplayName" "${APP}"
  WriteRegStr HKCU "${UNINSTALL_KEY}" "DisplayVersion" "${VERSION}"
  WriteRegStr HKCU "${UNINSTALL_KEY}" "DisplayIcon" "$INSTDIR\serein.exe"
  WriteRegStr HKCU "${UNINSTALL_KEY}" "InstallLocation" "$INSTDIR"
  WriteRegStr HKCU "${UNINSTALL_KEY}" "UninstallString" '"$INSTDIR\Uninstall.exe"'
  WriteRegStr HKCU "${UNINSTALL_KEY}" "QuietUninstallString" '"$INSTDIR\Uninstall.exe" /S'
  WriteRegDWORD HKCU "${UNINSTALL_KEY}" "NoModify" 1
  WriteRegDWORD HKCU "${UNINSTALL_KEY}" "NoRepair" 1
SectionEnd

Section "Uninstall"
  !insertmacro CLOSED
  Delete "$SMPROGRAMS\${APP}.lnk"
  Delete "$INSTDIR\serein.exe"
  Delete "$INSTDIR\Licences.txt"
  ; This very program may still be closing, or be read by an antivirus.
  StrCpy $0 0
  again:
    Delete "$INSTDIR\Uninstall.exe"
    IfFileExists "$INSTDIR\Uninstall.exe" 0 gone
    IntOp $0 $0 + 1
    IntCmp $0 40 gone
    Sleep 250
    Goto again
  gone:
  RMDir "$INSTDIR"
  DeleteRegKey HKCU "${UNINSTALL_KEY}"
SectionEnd
