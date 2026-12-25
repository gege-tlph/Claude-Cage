; Repairs an installation or update that was interrupted while it exchanged
; the program files, for the installer, the uninstaller and the fixture in
; scripts/test-windows-installer-options.ps1. The includer declares PowerShell,
; TransactionRecord and DiagnosticArguments, extracts installation-files.ps1
; and verified-file-deletion.cs into $PLUGINSDIR, and has the CageSettle*
; strings (CageInstallerLanguages.nsh).
; "" completes or undoes; "-Direction back" undoes, after this run failed.
; "-Salvage" also makes room when neither version is whole, before a complete
; one is installed or this one is removed.
Var SettleDirection
Var SettleExit
; previous, installed, damaged or none when $SettleExit is 0, else the cause.
; damaged: files of both versions are missing; $SettlePath is one of them.
Var SettleOutcome
Var SettlePath
Var SettleCode
; The cause and what to do about it, for a message.
Var SettleReason
Var SettleAdvice

!macro CageSettleReadLine FILE OUT
  StrCpy ${OUT} ""
  FileReadUTF16LE ${FILE} ${OUT}
  ${Do}
    StrCpy $2 ${OUT} 1 -1
    ${If} $2 != "$\r"
    ${AndIf} $2 != "$\n"
      ${ExitDo}
    ${EndIf}
    StrCpy ${OUT} ${OUT} -1
  ${Loop}
!macroend

!macro CageSettleFunctions UN
Function ${UN}SettleInstallation
  Push $0
  Push $1
  Push $2
  Delete "$PLUGINSDIR\settle.txt"
  nsExec::ExecToStack '"$PowerShell" -NoProfile -ExecutionPolicy Bypass -File "$PLUGINSDIR\installation-files.ps1" -Operation settle -Target "$INSTDIR" -Receipt "$TransactionRecord" -ReportFile "$PLUGINSDIR\settle.txt" $SettleDirection $DiagnosticArguments'
  Pop $SettleExit
  Pop $1
  DetailPrint "$1"
  StrCpy $SettleOutcome "failed"
  StrCpy $SettlePath "$INSTDIR"
  StrCpy $SettleCode "0"
  ClearErrors
  FileOpen $1 "$PLUGINSDIR\settle.txt" r
  ${IfNot} ${Errors}
    !insertmacro CageSettleReadLine $1 $SettleOutcome
    !insertmacro CageSettleReadLine $1 $SettlePath
    !insertmacro CageSettleReadLine $1 $SettleCode
    FileClose $1
  ${EndIf}
  ClearErrors
  StrCpy $SettleReason "$(CageSettleFailed)"
  StrCpy $SettleAdvice "$(CageSettleFailedFix)"
  ${If} $SettleOutcome == "in_use"
    StrCpy $SettleReason "$(CageSettleInUse)"
    StrCpy $SettleAdvice "$(CageSettleInUseFix)"
  ${ElseIf} $SettleOutcome == "disk_full"
    StrCpy $SettleReason "$(CageSettleDiskFull)"
    StrCpy $SettleAdvice "$(CageSettleDiskFullFix)"
  ${ElseIf} $SettleOutcome == "damaged"
    StrCpy $SettleReason "$(CageSettleDamaged)"
    StrCpy $SettleAdvice "$(CageSettleDamagedFix)"
  ${ElseIf} $SettleOutcome == "unreadable"
    StrCpy $SettleReason "$(CageSettleUnreadable)"
  ${ElseIf} $SettleOutcome == "unclear"
    StrCpy $SettleReason "$(CageSettleUnclear)"
  ${EndIf}
  Pop $2
  Pop $1
  Pop $0
FunctionEnd
!macroend

; Whether a transaction is pending: OUT is 1 or 0. The record has a second
; name while at most Cage.exe has been exchanged (installation-files.ps1).
!macro CageTransactionPending OUT
  StrCpy ${OUT} 0
  ${If} ${FileExists} "$TransactionRecord"
  ${OrIf} ${FileExists} "$TransactionRecord.prepared"
    StrCpy ${OUT} 1
  ${EndIf}
!macroend
