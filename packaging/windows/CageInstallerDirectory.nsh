; PARENT is an absolute directory with a trailing backslash (including at
; drive roots). Return only a directory created by this invocation, or "".
;
; A failure leaves the Win32 step and its error code in $StageError, e.g.
; "gettempfilename:5". A security product that denies writes to the
; installer reads the same as a read-only folder otherwise (issue #1646).
; System::Call's ?e takes GetLastError before the plugin returns; a later
; GetLastError() call reports the plugin's own error instead.
; The includer declares Var StageError (Cage.nsi; the options fixture in
; scripts/test-windows-installer-options.ps1).
!macro CreateCageStage PARENT OUT
  Push $7
  Push $8
  Push $9
  StrCpy $StageError ""
  StrCpy ${OUT} ""
  System::Call 'kernel32::GetTempFileNameW(w "${PARENT}", w "nsa", i 0, w .r9) i .r8 ?e'
  Pop $7
  ${If} $8 == 0
    StrCpy $StageError "gettempfilename:$7"
  ${Else}
    ; GetTempFileName created an empty file under that name: release it
    ; before creating the directory (CreateDirectoryW would return 183).
    System::Call 'kernel32::DeleteFileW(w "$9") i .r8 ?e'
    Pop $7
    ${If} $8 == 0
      StrCpy $StageError "deletefile:$7"
    ${Else}
      System::Call 'kernel32::CreateDirectoryW(w "$9", p 0) i .r8 ?e'
      Pop $7
      ${If} $8 == 0
        StrCpy $StageError "createdirectory:$7"
      ${Else}
        StrCpy ${OUT} "$9"
      ${EndIf}
    ${EndIf}
  ${EndIf}
  Pop $9
  Pop $8
  Pop $7
!macroend

; The fresh-install drive preference requires the same permissions as staging.
!macro PreferWritableInstallParent PARENT DEST
  !insertmacro CreateCageStage "${PARENT}" $1
  ${If} $1 != ""
    ClearErrors
    RMDir "$1"
    ${IfNot} ${Errors}
      StrCpy $INSTDIR "${DEST}"
    ${EndIf}
  ${EndIf}
  ClearErrors
!macroend

; OUT is 1 when A and B name the same folder: Windows ignores case, and either
; can end in a backslash.
!macro SameInstallFolder A B OUT
  Push $8
  Push $9
  StrCpy $8 "${A}"
  StrCpy $9 "${B}"
  StrCpy ${OUT} $8 1 -1
  ${If} ${OUT} == "\"
    StrCpy $8 $8 -1
  ${EndIf}
  StrCpy ${OUT} $9 1 -1
  ${If} ${OUT} == "\"
    StrCpy $9 $9 -1
  ${EndIf}
  ${If} $8 == $9
    StrCpy ${OUT} 1
  ${Else}
    StrCpy ${OUT} 0
  ${EndIf}
  Pop $9
  Pop $8
!macroend
