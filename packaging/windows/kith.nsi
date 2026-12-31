; kith's Windows installer: `make windows-installer` passes VERSION, BIN (the built
; programs) and OUT. It installs for one user, so it asks for no administrator.
Unicode true
!include MUI2.nsh
!include x64.nsh

Name "kith"
OutFile "${OUT}"
RequestExecutionLevel user
SetCompressor /SOLID lzma
; Not $LOCALAPPDATA\kith, where kith keeps its cache and state.
InstallDir "$LOCALAPPDATA\Programs\kith"
!define UNINSTALL "Software\Microsoft\Windows\CurrentVersion\Uninstall\kith"

!insertmacro MUI_PAGE_LICENSE "..\..\LICENSE"
!insertmacro MUI_PAGE_COMPONENTS
!insertmacro MUI_PAGE_INSTFILES
!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES
!insertmacro MUI_LANGUAGE "English"

; A running program's file cannot be replaced, and kithd has no window to close it by.
!macro StopKith un
Function ${un}StopKith
  MessageBox MB_OKCANCEL|MB_ICONINFORMATION "Any running kith, its window and its daemon kithd are closed first." /SD IDOK IDOK stop
  Abort
stop:
  nsExec::Exec 'taskkill /F /IM kith.exe /IM kith-gio.exe /IM kithd.exe /IM kith-mcp.exe /IM kith-notify.exe /IM kith-proxy.exe'
  Pop $0 ; not zero when none ran
  Sleep 1000
FunctionEnd
!macroend
!insertmacro StopKith ""
!insertmacro StopKith "un."

Function .onInit
  ${IfNot} ${RunningX64}
    MessageBox MB_ICONSTOP "kith needs 64-bit Windows." /SD IDOK
    Abort
  ${EndIf}
FunctionEnd

Section "kith" SecKith
  SectionIn RO
  Call StopKith
  SetOutPath "$INSTDIR"
  File "${BIN}\*.exe"
  File /oname=LICENSE.txt "..\..\LICENSE"
  WriteUninstaller "$INSTDIR\uninstall.exe"

  CreateShortcut "$SMPROGRAMS\kith.lnk" "$INSTDIR\kith-gio.exe"
  ; A prompt that stays open, in the programs' folder, so `kith login` runs there too.
  CreateShortcut "$SMPROGRAMS\kith (terminal).lnk" "$SYSDIR\cmd.exe" "/K kith.exe" "$INSTDIR\kith-gio.exe"

  WriteRegStr HKCU "${UNINSTALL}" "DisplayName" "kith"
  WriteRegStr HKCU "${UNINSTALL}" "DisplayVersion" "${VERSION}"
  WriteRegStr HKCU "${UNINSTALL}" "Publisher" "Eugene Shtoka"
  WriteRegStr HKCU "${UNINSTALL}" "DisplayIcon" "$INSTDIR\kith-gio.exe"
  WriteRegStr HKCU "${UNINSTALL}" "UninstallString" '"$INSTDIR\uninstall.exe"'
  WriteRegDWORD HKCU "${UNINSTALL}" "NoModify" 1
  WriteRegDWORD HKCU "${UNINSTALL}" "NoRepair" 1
  Delete "$SMSTARTUP\kithd.lnk" ; the section below makes it again when ticked
SectionEnd

Section "Start kithd at login" SecLogin
  ; conhost --headless: kithd is a console program, which would else open a window.
  CreateShortcut "$SMSTARTUP\kithd.lnk" "$SYSDIR\conhost.exe" '--headless "$INSTDIR\kithd.exe" --log-file "$LOCALAPPDATA\kith\kithd.log"'
SectionEnd

!insertmacro MUI_FUNCTION_DESCRIPTION_BEGIN
  !insertmacro MUI_DESCRIPTION_TEXT ${SecKith} "The window, the terminal client and the daemon kithd."
  !insertmacro MUI_DESCRIPTION_TEXT ${SecLogin} "The window needs kithd running; the terminal client starts it itself."
!insertmacro MUI_FUNCTION_DESCRIPTION_END

; Your config, history and keys stay.
Section "Uninstall"
  Call un.StopKith
  Delete "$SMSTARTUP\kithd.lnk"
  Delete "$SMPROGRAMS\kith.lnk"
  Delete "$SMPROGRAMS\kith (terminal).lnk"
  Delete "$INSTDIR\kith.exe"
  Delete "$INSTDIR\kith-gio.exe"
  Delete "$INSTDIR\kithd.exe"
  Delete "$INSTDIR\kith-mcp.exe"
  Delete "$INSTDIR\kith-notify.exe"
  Delete "$INSTDIR\kith-proxy.exe"
  Delete "$INSTDIR\LICENSE.txt"
  Delete "$INSTDIR\uninstall.exe"
  RMDir "$INSTDIR"
  DeleteRegKey HKCU "${UNINSTALL}"
SectionEnd
