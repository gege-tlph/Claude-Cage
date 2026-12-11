# 方案 2：Claude Desktop 安装期间放行的短操作 — 锁设计（phase 1b 设计；phase 2 已实现）

Base: 0c8b1b13 + phase 1a (5d2c134e, e49d8c8b, afb3257c). Line numbers in §0–§5 are at afb3257c.
Phase 2 (built on polish/desktop-lane-1212): dfbb0f82 backend, f2c1bea2 UI, 8f767d1a + 856bd6ad smoke. §6 describes the
build by function name; where §0–§5 and §6 differ, §6 is what was built. The install's confirmation (user 12-12) is separate:
96349218 + 8724ea26 (§7).
Scope: only the job kind `claude-desktop-install` (also run by 更新 / 修复安装). `claude-desktop-update` keeps the
exclusive lock (it closes and reopens windows; restoreUpdatedDesktops gives up on a canceled context).

## Decisions (cage-6d 12-12)

| # | Decision | Built |
|---|---|---|
| 1 (R1, Q1) | Approved: the blocking exclusive `Lock()` sites that can fire during the install poll instead (one helper, `TryLock` every 25 ms like `lockCompletion`, until a context ends). Still exclusive; each keeps its give-up outcome. `closeService` stays a blocking `Lock()`. | `waitOpLock(ctx, shared)` in op_shared.go; sites and outcomes in §6.2 |
| 2 (R2) | Approved as in §0: `execution()` hides a shared job's execution; list every implicit user on the install path. | `ownExecution()` for the install; list in §6.3 |
| 3 | Plain (non-BrowserProfile) sign-ins run beside the install; a BrowserProfile sign-in is refused (409 `errTerminalBusy`); disable those choices in the terminal menu if it knows them. | The menu knows `browser_profile`: those accounts (not ready, or `code_unlinked`) are disabled while the install runs, and so is 创建 when one is chosen. The backend refuses them as well. |
| 4 (Q2) | Closing terminals included: a plain shell's close is UI-only; a Claude Code terminal's close is `setSessionArchived` in shared mode via the poll helper. The close key and close button follow `lockBusy`; confirm dialogs unchanged. | §6.4; the sidebar row's close/归档 of a live terminal follows `lockBusy` too |
| 5 (Q3) | The accounts page's plain 添加账号 stays exclusive. | kind `claude-login` is never shared |
| 6 | This section; tables updated to the build. | §6 |
| 7 | Tests: §4 plus a poll-acquirer during the install, a shared op's context/log, `-race`, the flipped smoke, the menu/dialog/header/sidebar smokes. | §6.6 |
| 8 | Comments in desktop-install-job.mjs and main.jsx: these actions run during the install. | done |

## 0. Mechanism (what phase 2 would change)

| Piece | Change |
|---|---|
| `server.go:114` `op sync.Mutex` | `op sync.RWMutex`. `&s.op` stays a `sync.Locker` with the exclusive `Lock/Unlock`; `TryLock` exists on RWMutex. No existing call changes meaning or needs an edit. |
| `jobs_service.go:55` admission | `locker := sync.Locker(&s.op)`; `kind == "claude-desktop-install"` → `s.op.RLocker()`. The worker (`jobs.go:168` `operation.Lock()`) then holds the lock **shared** for the whole install. |
| new `s.opShared sync.Mutex` | Serializes the allow-listed short ops among themselves, as `s.op` does today. Helpers: `tryLockShared()` = `opShared.TryLock()` then `op.TryRLock()` (release `opShared` if the second fails); `unlockShared()` = `op.RUnlock(); opShared.Unlock()`. Try-only, so no lock-order deadlock. |
| new `s.busyForShared()` | `job.Running && job.Kind != "claude-desktop-install"`; replaces `s.busy()` **only** inside the allow-listed paths, checked after the shared lock is held (same order as today). |
| `jobs.go:361` `execution()` | **Required, not in the user's plan** (see §5 R2): must not return the execution of a shared job. Add `shared bool` to `jobExecution`; `execution()` returns the background execution when `m.active.shared`. `installClaudeDesktop` (`claude_desktop.go:128`) captures its own execution once (`s.jobs.activeExecution()`; during its `run()` `m.active` is always its own) and uses `e.ctx`, `e.message`, `e.setSetupProgress`, `e` as writer instead of `s.operationContext()` / `s.setMessage` / `s.jobs.execution()`. |
| `terminalRequest` | internal `shared bool`, set only by the shared entry; `createTerminalLocked` uses it for the busy exception and for the BrowserProfile-login refusal (§1). Exclusive callers of `createTerminalLocked` (claude_switch.go:320, code_terminal_login.go:38, mobile_cli_http.go:160/375, host_cli_login.go:135) keep `s.busy()`. |

## 1. Allow-list: entry points, what each touches, verdict

Install side (`installClaudeDesktop` → `RunMaintenanceScript`): guest unit `maintenance-operation` (apt/dpkg, dpkg lock),
`/etc/apt/sources.list.d/claude-desktop.list`, keyring, Desktop helper files via non-atomic `sudo tee`
(`/usr/local/libexec/claude-desktop-*`, `desktop-files`, `/usr/local/lib/desktop-start.sh`, `desktop-history.py`,
sudoers `claude-desktop-open`, `desktop-session.service` unit), reads `/etc/workbench/browser-control.json`, writes
`/etc/workbench/desktop-downloads.json`; host: maintenance proxy on `egress.DialContext`, `s.preferences.InstallTLS12Compat`
(read once under `s.mu`), job state/log, `desktopStatus` cache invalidation. It writes no host file, account, mount,
route or preference. `browser-control.json` is written only by guest-start.sh (start job, exclusive).

| Op (UI) | Entry point | Touches | Verdict |
|---|---|---|---|
| 新建终端 — shell | `POST /api/terminals` → `newTerminal` terminal.go:57 → `createTerminal` terminal_service.go:307 (TryLock :308) → `createTerminalLocked` :347 (`busy()` :388) | `connectProject` projects.go:25 → `ensureProjectShare` :195 (guest `prepareProjectMountCommand`, host probe file in the folder, `sshfs` share, `s.projectShares`; **uses `s.operationContext()` :229**); `terminals.canStart/startReplacing` (ssh -tt PTY); `refreshShellLoginWatch` (own mutex) | **Safe** with §0 execution fix. No file the install writes; mounts are not the environment dir (`ensureProjectShare` skips it, the install's working dir). |
| 新建终端 — Claude Code | same, kind `claude` | + `projectAdditionalDirectories`; `selectTerminalClaudeAccount` / `checkCLIAccountUse` / `noteClaudeSelection` (accounts store, `claudeAccounts.mu`); `prepareTerminalConversation` (mobile records under the profile, `mobileCLI.mu`); `routeAccountCommand` account_network.go:484 → for an account with an exit `ensureAccountNetwork` :243 (gate `account-node` socket, guest `net-<id>` netns + relay; **no core restart**, route must already be applied); `monitorClaudeAccount`, `prepareCLIConnection` | **Safe.** `ensureAccountNetwork` already runs during jobs today without `s.op` (usage checks: claude_accounts_usage.go:170 `checkClaudeUsage` → `readClaudeGuestUsage` → `routeClaudeReport` online). |
| 新建终端 — Claude Code, 「登录新账号」 or an account not ready | `createTerminal` → `startCodeLogin` code_terminal_login.go:11 → `createTerminalLocked(claude-login, loginDraft)`; after the login PTY ends a goroutine takes **blocking** `s.op.Lock()` :80 → `createTerminalLocked(claude)` | accounts store (pending login), fresh guest login dir; login link (terminal_login_link.go:31) needs no lock unless BrowserProfile | **Safe for a non-BrowserProfile account**; the :80 goroutine must use the shared mode (poll `tryLockShared`, as `lockCompletion` polls). **BrowserProfile account: must wait** — `createTerminalLocked` :488 `changeAccountDesktop(s.operationContext(), …, "browser")` account_desktops.go:198 → `runDesktopScript` claude_desktop.go:437 rewrites `DesktopFileSupportScript()` files (the same files the install writes with non-atomic `tee`), writes into `s.jobs.execution()` (the install's log) and uses the install's context; the login link for it TryLocks `s.op` (:70). Refuse with `errTerminalBusy` when `input.shared` and the install runs. |
| Claude 登录终端 with a chosen proxy node | `applyLoginExit` account_network.go:628 (TryLock :632, may restart the core) + `LoginProxyNode` in `createTerminalLocked` | proxy routes, core restart | **Out** (user). Already refused: `applyLoginExit` stays exclusive. A plain 添加账号 (no node, new account) is as safe as 「登录新账号」 above, but it is on the accounts page, not in the approved list — left exclusive (open question Q3). |
| 添加项目 | `POST /api/projects/save` → `saveProject` project_groups.go:122 (`lockProjectOperation` :132, `busy()` :140), then `POST /api/projects/open` → `openProject` projects.go:65 (`lockProjectOperation` :78, `busy()` :87) | `ensureProjectShare` per folder, `projects.json`, `workbench.json` + `s.preferences.Workspace` (activate), `s.clientWorkspace`, `restartProjectPlugins` (own mutex, background) | **Safe.** The install reads only `InstallTLS12Compat`, once, at its start, and writes no preference. (Writers that take no `s.op`, e.g. display_density.go:41, already race these read-copy-write paths today; unchanged.) |
| 打开文件 (project menu, per-folder buttons) | `POST /api/browser/editor` → `browser` browser_http.go:9 → `browserAction` browser_service.go:134 (TryLock :211, no `busy()`) | `connectProject` (mount), guest controller `/editor` (code-server tab) | **Safe.** The install does not touch code-server. Note: 「打开文件」 is the editor, not file_input.go; `POST /api/input/files/directory` (file_input.go:518, Desktop/browser folder chooser) stays exclusive. |
| 恢复编辑器 | `POST /api/browser/editor-restart` → same block | guest controller restarts the editor | **Safe** (same reason). |
| 重命名 | `saveProject` renameOnly | `projects.json` only | **Safe.** |
| 编辑项目 | `saveProject` (+ `GET /api/projects/directories`, no lock) | `checkProjectFoldersIdle` project_remove.go:108 (terminals snapshot, `discoverTerminalConversations`, `browserAction(ctx,"tabs")` — no lock for "tabs"), `ensureProjectShare`, `detachProjectFolders` :180, `projects.json`, `workbench.json` | **Safe.** `browserAction("tabs")` takes no lock, so no nested shared lock. |
| 移除项目 | `POST /api/projects/remove` → `removeProject` project_remove.go:13 (TryLock :20, `busy()` :28) | `checkProjectFoldersIdle`, `projects.json`, `workbench.json`, `s.preferences.Workspace`, `detachProjectFolders` | **Safe.** Removing the environment dir's project detaches no share (none exists for it). |
| 会话 置顶 / 重命名 (added by the button audit, cage-6d 12-12, B5) | `POST /api/cli/sessions/{id}/metadata` (`mobileSessionMetadata`) and `POST /api/terminals/{id}/metadata` (`terminalSessionMetadata`) → `updateSessionMetadata` session_metadata.go:21 (TryLock, no `busy()`, no `vmRunning`) | `conversationMu`; with a request ctx `account.mu` + `mobileAuthorized`; under `mobileCLI.mu` the session record (`writePrivate`) and its catalog entry | **Safe.** Same files as `setSessionArchived` minus the terminal removal; nothing the install writes. |

Guest-level side effects (not lock issues, for the record): while apt runs, a user's own `apt` in a new terminal fails on the dpkg lock;
apt may upgrade `openssh-client`/`socat`/`python3-*` libs while terminals start (terminals use the guest's sshd, not in the list).

## 2. Audit of every non-test `s.op` site (afb3257c)

Legend — **X** exclusive, unchanged: during the install `TryLock` fails / `Lock` waits, exactly as today (the install held the
lock exclusively before; now shared, both exclude a writer). **S** changes to the shared mode. **W** blocking exclusive
`Lock()` that can be issued during the install: still correct, but with writer preference it blocks every `TryRLock` until the
install ends (§5 R1). `d.op` (desktop_visibility.go) and `state.op` (mobile_browser.go) are other mutexes.

| Site | Function | Mode → after | Note |
|---|---|---|---|
| account.go:78/82 | accountAction (password, recovery, delete) | TryLock X | + `busy()` :83 = "no job", unchanged |
| account_browser.go:66/77 | newAccountBrowser | TryLock X | starts account Desktop browser |
| account_network.go:632/635 | applyLoginExit | TryLock X | proxy node for login; out of list |
| browser_service.go:211/214 | browserAction editor, editor-restart | TryLock → **S** | no busy check; lock alone decides |
| browser_settings.go:47/51 | saveBrowserHome | TryLock X | |
| cache_maintenance.go:109/113 | cacheMaintenanceAction | TryLock X | |
| claude_accounts_http.go:125/126 | mutateClaudeAccounts (update/scheduling with ProxyNodeID) | Lock **W** → poll X (built) | user action on the accounts page; §6.2 |
| claude_accounts_http.go:249/252, 342/345, 857/860 | cancelClaudeDraft, deleteClaudeAccount, recoverClaudeLogin | TryLock X | |
| claude_accounts_http.go:796/801 | runClaudeRefresh (finished login) | TryLock X | means "no terminal admission in progress"; shared admissions hold RLock, so a successful exclusive TryLock still proves it; during the install it never succeeds → pending login ID kept (conservative, as today) |
| claude_history.go:202/205 | setClaudeHistory | TryLock X | |
| claude_switch.go:84/88, 153/156, 342/345 | mobileSessionAccount, switchClaudeAccount, cancelClaudeSwitch | TryLock X | :320 calls `createTerminalLocked` exclusive |
| cli_channel.go:740/743 | terminalConversationAction | TryLock X | |
| cloud_guest_share.go:144/160 | guestClientShare (共享本机项目) | TryLock X | + `busy()` :152; ProjectDialog must keep it disabled (§4) |
| code_terminal_login.go:80/85/89 | startCodeLogin goroutine | Lock **W** → poll, S or X as admitted (built) | `waitOpLock(ctx, sharedOp)` + `opLock.unlock` on both paths |
| code_terminal_login.go:219/223 | observeCodeLogin | TryLock X | background; skips when busy |
| control_lifecycle.go:65 → 97/118/128/140, 152/169/179 | handoff → handoffWithVMOwnerLocked / handoffPreservingVMLocked | TryLock X | hand-rolled multi-path Unlock (7 paths, all exclusive, unchanged); checks `jobs.snapshot().Running`, `terminals.hasLive()` under the exclusive lock — still consistent because shared ops cannot hold RLock then |
| desktop_local_control.go:90/96/101/113, :131 submit(&s.op,"stop") | desktopLocalControl release | TryLock X | hand-rolled; :113 `defer` after two early Unlocks and two handoff tail calls; unchanged. The stop it submits takes `&s.op` exclusive |
| desktop_registry.go:237/241, 332/336, 375/379 | restoreDefaultDesktop, updateAccountDesktopMetadata, deleteAccountDesktop | TryLock X | |
| desktop_registry.go:291/292 | newAccountDesktop | Lock **W** → poll X (built) | §6.2 |
| desktop_registry.go:650/652 | desktopCatalog reconcile | TryLock X | "only the lock holder may change an instance's owner or service": still never during the install |
| desktop_watch.go:70/79 | watchDesktopLogins (on "changed") | Lock **W** → poll X (built) | background, fires on Desktop login changes; §6.2 |
| device_check.go:271/275 | deviceCheck | TryLock X | |
| device_reset.go:1687/1695/1704, 2021/2025 | deviceResetRestoreHandler, deleteArchive | TryLock X | hand-rolled two Unlocks, unchanged |
| file_input.go:518 (lockProjectOperation)/522 | fileInputAction "directory" | X | + `busy()` :523; stays exclusive (not 「打开文件」) |
| guest_disk_recovery.go:40/44 | registerGuestDiskRecovery | TryLock X | |
| guest_install.go:114/122 | guestInstallation reselect | TryLock X | + `busy()` |
| host_cli.go:296 (lockCompletion)/299 | hostCLIStart | X | + `busy()` :303 |
| host_cli_login.go:104/107 | hostCLILogin | TryLock X | :135 `createTerminal` stays exclusive |
| host_cli_project.go:105/106 | releaseCLIProcess | Lock **W** → poll X (built) | host CLI process end; §6.2 |
| host_tools.go:377/378 | restartPluginsAfterUnlock | Lock **W** → poll X (built) | after account unlock; §6.2 |
| host_tools_api.go:457/461 | setHostTools | TryLock X | |
| initialization.go:221 (lockCompletion)/225/232 | initialization | X | + `busy()` :247 |
| jobs.go:168/169 | job worker `operation.Lock()` | Locker; **S** for the install via RLocker | other kinds exclusive |
| jobs_service.go:24 | lockCompletion (poll TryLock) | X | + `busy()` :21 = "no job"; precedent for poll-acquire |
| jobs_service.go:55 | submitJobWithInitiator(&s.op) | **S** for install kind only | |
| lifecycle.go:139/140 | closeService | Lock W, kept (decision 1) | shutdown; waiting is intended (commented) |
| mobile_cli.go:161/164, mobile_cli_adopt.go:17/20 | submitMobileTurn, promoteMobileConversation | TryLock X | + `busy()` mobile_cli.go:98 |
| mobile_cli_http.go:180/181 | continuePausedTerminal | Lock **W** → poll X (built) | phone/paused session; §6.2 |
| plugin_drafts.go:619/623, remote_plugin_sync.go:129/133 | installHostPluginDraft, syncHostPlugin | TryLock X | |
| project_groups.go:132 (lockProjectOperation)/136 | saveProject | → **S** | + `busy()` :140 → `busyForShared` |
| project_operation.go:21/24, 65/72 | lockProjectOperation | → shared variant | hand-rolled: early Unlock on ctx/epoch cancel (:24, :72); waits for the network monitor via `networkMonitorDone` + `projectOperationWaiters`; its `busy()` :30, :64 → `busyForShared`. Keep the exclusive variant for file_input.go |
| project_remove.go:20/24 | removeProject | TryLock → **S** | + `busy()` :28 → `busyForShared` |
| projects.go:78 (lockProjectOperation)/83 | openProject | → **S** | + `busy()` :87 → `busyForShared` |
| proxy_interface.go:419/422 | verifyProxyInterfaceBeforeUse | TryLock X | VM stopped only |
| resources.go:204/209, restart_pending.go:130/134 | applyResources, restoreAppliedSettings | TryLock X | |
| runtime.go:308/325 | runEnvironmentMonitorTick (attach/health) | TryLock X | + `busy()` :310; skipped during the install, as today |
| runtime.go:1023/1033 | withNetworkMonitorLock | TryLock X | hand-rolled: publishes `networkMonitorDone` under `s.mu`; skipped during the install, as today |
| session_metadata.go:18/21, 210/213 | updateSessionMetadata, purgeSession | TryLock X; updateSessionMetadata → **S** (button audit B5, 12-12) | purgeSession stays X |
| session_metadata.go:77/78 | setSessionArchived (also `closeTerminal` of a CLI terminal) | Lock **W** → poll **S** (built) | every caller; §6.4 |
| terminal_login_link.go:70/74 | terminalLoginLink (BrowserProfile only) | TryLock X | |
| terminal_service.go:308/311 | createTerminal | TryLock → **S** only via `POST /api/terminals` | `busy()` :388 → `busyForShared` only when `input.sharedOp`; not for `claude-login` or a BrowserProfile sign-in (§6.1) |
| workspace_control.go:429/432 | scheduleReload (host tools) | TryLock X | |

Inside the install's own goroutine nothing takes `s.op` (checked: `installClaudeDesktop`, `keepNetworkAliveDuringInstall` →
`monitorSafety` uses `monitorSafetyOp` only, `RunMaintenanceScript`, `desktopInstallFailure`, `describeFailure`,
`desktopStatus.invalidate`, `finishLocked` with no `afterSuccess`). So no RLock-in-RLock or Lock-in-RLock there. No
allow-listed op calls another `s.op` user while holding it (`checkProjectFoldersIdle` calls `browserAction("tabs")`, which
takes no lock); rule for phase 2: shared ops use Try only, never a nested shared acquire.

`s.busy()` as "nothing else runs": account.go:83, cloud_guest_share.go:152, ferry*.go, file_input.go:523, guest_install.go:114,
guest_profile.go:64, host_cli.go:303, initialization.go:247, jobs_service.go:21, lifecycle.go:71, mobile_cli.go:98,
proxy.go:1492/1589, runtime.go:310, control_lifecycle.go:103/158, desktop_local_control.go:126, environment_versions.go:152/174,
network_recovery.go:155, tailnet.go:191 — all unchanged (keep waiting during the install). Only project_operation.go:30/64,
projects.go:87, project_groups.go:140, project_remove.go:28, terminal_service.go:388 get the exception, and only in the shared paths.

## 3. Ordering

| Case | What happens |
|---|---|
| 停止环境 during the install | `/api/stop` cancels the install's context (`cancelRunningBy`), the stop is admitted (supersedes; the install is recorded canceled), its worker calls `s.op.Lock()` and waits for the install's `RUnlock` (after `RunMaintenanceScript` kills SSH and `stopMaintenanceUnit`, ≤ 5 s) **and** for every in-flight shared op. From the moment it waits, `TryRLock` fails (writer preference) and `busyForShared` is true (kind stop): no new shared op starts. Then `stopEnvironment` runs alone; `terminals.closeAll` still runs after any PTY published by a shared op (the "serialize with createTerminal" comment at terminal_service.go:283 holds). |
| 停止安装 (phase 1a) | Only the install's context; the lock is released when its worker returns; shared ops are not affected. |
| The install ends while a terminal is being created | The worker's order is `RUnlock` → `cancel()` of the install context → `workers.Done`. The terminal op keeps its RLock and finishes. Correct **only with the §0 execution fix**: today `ensureProjectShare` would derive its 15 s context from the install's context (`operationContext()`), so the mount fails as soon as the install ends or is stopped. |
| A job admitted while a shared op runs | Same as today with an exclusive short op: the job's worker waits on `Lock()`; meanwhile new shared ops fail (`TryRLock` and `busyForShared`). |
| The install admitted while a shared op runs | Its worker's `RLock` succeeds at once; both run (that is the point). |
| The install admitted but its worker waiting (an exclusive holder, e.g. a monitor tick) | Shared ops see `busyForShared` false but `TryRLock` fails until the holder leaves; then reader(s) and the install proceed. |
| Go RWMutex writer preference | `TryRLock` returns false while any `Lock()` waits (go1.27.4 src/sync/rwmutex.go:93); RLock is not reentrant (:26, :64). A **blocking** exclusive `Lock()` issued during the install therefore shuts the allow-list until the install ends (§5 R1). |

## 4. UI changes and tests (phase 2)

New flag in main.jsx next to `busy` / `environmentBusy` (main.jsx:322–330), e.g. `lockBusy = busy && status.job.kind !== "claude-desktop-install"`.

| Control | Now | Phase 2 |
|---|---|---|
| 添加项目 workspace-sidebar.jsx:480; shortcut open-project main.jsx:1875 | `busy` | `lockBusy` |
| 新建终端 per project :622; home start button main.jsx:2856; TerminalMenu main.jsx:1086 (terminal-menu.jsx 141–177); terminal split buttons pane-headers.jsx:68/71; shortcut new-terminal main.jsx:1907 (`terminalKey`) | `busy` | `lockBusy`; built with close-tab too (pane-headers.jsx:57, the `close-tab` key, a live terminal's sidebar close; decision 4) |
| Project menu 打开文件 :166, per-folder editor buttons :650, 重命名 :184, 编辑项目 :202, 移除项目 :213 | `busy` | `lockBusy` (置顶/外观 already `environmentBusy`) |
| 恢复编辑器 pane-headers.jsx:238 (`jobBusy`, main.jsx:2262) | `busy` | `lockBusy` |
| ProjectDialog project-dialog.jsx:116 `busy = submitting || status.job.running`; :139/:232 show `status.job.message` | any job | `lockBusy`; never show the install's message there (its progress is the Desktop page's); the 共享本机项目 controls (:261/:264) keep `busy` (stays exclusive) |
| desktop-install-job.mjs / main.jsx comments; desktop-install-progress-smoke.mjs | "terminals, projects and the editor wait" | rewrite: they run during the install, wait during update/opening/other jobs |

A BrowserProfile account login chosen in TerminalMenu during the install is refused by the backend (409 `环境正在执行其他操作`). Built: the menu disables those choices while the install runs (§6.5), so the error is a fallback.

Tests planned:
- Go (Windows, no VM): install job admitted with the RLocker and a blocking `claudeDesktopHooks.maintenance` +
  `saveProject` rename-only (`POST /api/projects/save`) → 200 while the install runs; same request during `claude-desktop-update`
  / `settings` → 409; `tryLockShared` succeeds during the install, exclusive `TryLock` fails, both fail once a stop's worker waits.
- Go: install + stop: a shared op holds the lock; `/api/stop`; the stop's `run` starts only after the install returned
  (canceled) and the shared op released; a shared op tried while the stop waits gets 409.
- Go: install ends while a shared op runs: the op's `s.operationContext()` is not canceled when the install's job ends
  (execution fix), and its `setMessage` does not reach the install's log/progress.
- Go: the code-login follow-up (code_terminal_login.go:80) does not queue as a writer (poll), so it cannot shut the allow-list.
- Terminal creation end to end needs a VM-less stand-in for `vmRunning`/ssh: on unix via the existing fake-ssh fixtures, on
  Windows at the helper level (`createTerminalLocked` refusal for a BrowserProfile login when `input.shared`).
- `go vet` + `go test ./internal/workbench/...` and `go test -race ./internal/workbench/...` (CGO_ENABLED=1, msys gcc).
- Smokes: desktop-install-progress (flipped assertions + POST /api/terminals, /projects/save, /projects/open, /browser/editor
  seen during the install; still disabled during update and opening), claude-desktop, claude-desktop-update, environment-veil,
  tray-state, start-feedback, setup-progress, home-greeting, plus the project-dialog/terminal smokes that touch these buttons.

## 5. Risks, and where the plan needs a decision

- **R1 — writer preference shuts the allow-list (plan gap).** Blocking exclusive `Lock()` sites marked **W** (§2) that fire
  during the install: closing a Claude Code terminal (`closeTerminal` → `setSessionArchived`), accounts-page update with a node,
  new numbered Desktop, phone continue, host CLI process end, plugin restart after unlock, Desktop login watch. Each makes every
  later `TryRLock` fail until the install ends (minutes), and the request itself hangs as today. Proposal: turn these into a
  poll-acquire (`TryLock` every 25 ms until their context ends, like `lockCompletion`) so they wait without queuing. Exclusive
  meaning unchanged, blocking behavior changed → needs the user's OK. Without it the feature works only until one of them fires.
  **Resolved:** decision 1, §6.2.
- **R2 — the install's context and log leak to shared ops (plan gap).** `operationContext()`, `setMessage`, `jobs.execution()`
  return the running job's execution to any goroutine. Today short ops never run while a job is active, so they always get the
  lifetime context. With sharing, `ensureProjectShare` (projects.go:229) and `runDesktopScript` would bind to the install's
  context (canceled at its end or by 停止安装) and write into its log/progress. The §0 `execution()` change is required.
  **Resolved:** decision 2, §6.3.
- **R3 — closing terminals is not in the list.** New terminals open during the install, but the close button and the close key
  stay disabled (a CLI terminal's close takes the blocking exclusive lock). A plain shell's close takes no `s.op`. Q2.
  **Resolved:** decision 4, §6.4.
- **R4 — BrowserProfile logins must wait** (§1), so a terminal-menu choice can fail during the install; plain logins are fine.
  Built: decision 3, the menu disables those choices (§6.5).
- **R5 —** RWMutex is not reentrant; any future shared op that acquires again while a writer waits deadlocks. Rule: Try only.
- **R6 —** A stop during the install also waits for in-flight shared ops (a mount has a 15 s budget; editor open a guestAPI call).
- **R7 —** Guest: user `apt` in a new terminal fails on the dpkg lock while the install runs.
- **R8 (phase 1a, kept) —** a cancel that lands after the install's `run()` returned nil but before `finishLocked` records the job
  as canceled although Desktop is installed; the page re-reads the real state, so it shows installed. A half-unpacked package after
  停止安装 reads as not installed (下载并安装); the next maintenance run replays dpkg (apt-bootstrap.sh).

Open questions (answered, see Decisions): **Q1** accept R1's poll-acquire change? — yes. **Q2** add closing terminals (at
least plain shells) to the list? — yes, both kinds. **Q3** also allow the accounts page's plain 添加账号 (no node), shown safe
in §1? — no.

## 6. As built (phase 2)

### 6.1 Mechanism (op_shared.go)

| Piece | Built |
|---|---|
| `s.op sync.RWMutex`, `s.opShared sync.Mutex` | as §0 |
| `sharedJobKind(kind)` | `kind == "claude-desktop-install"`; the one place that names the shared job |
| admission | `submitJobWithInitiator`: `s.op.RLocker()` for a shared kind, `&s.op` otherwise |
| `tryLockShared` / `unlockShared` / `busyForShared` | as §0 |
| `opLock{s, shared}` | `tryLock`, `unlock`, `busy` pick the shared or exclusive form, so one code path serves both modes (`createTerminal`, the code-login follow-up, `lockProjectOperationWith`) |
| `waitOpLock(ctx, shared)` | tries once (even when ctx has already ended), then every 25 ms until it gets the lock or ctx ends (returns `context.Cause(ctx)`). Never queues as a writer, so it cannot shut the shared operations out |
| `jobExecution.shared`, `execution()`, `ownExecution()` | `execution()` returns an empty execution (background ctx, writes dropped: `message`/`Write`/`settingsSaved` check `e.id`) while a shared job is active; `ownExecution()` returns the active one for the job's own code |
| `terminalRequest.sharedOp` | set only by `newTerminal` (`POST /api/terminals`): `Kind != "claude-login" && !browserProfileLogin(input)`; carried into the code-login draft and its follow-up |
| `browserProfileLogin(input)` | kind `claude`, valid account id, account `BrowserProfile && (Status != "ready" \|\| CodeUnlinked)`: such a request is admitted **exclusively** (so the install cannot start beside it); `createTerminalLocked` also refuses the BrowserProfile branch with `errTerminalBusy` when `sharedOp`, as a guard |

Shared entry points: `newTerminal` → `createTerminal` / `createTerminalLocked` / `startCodeLogin`; `openProject` and
`saveProject` (`lockProjectOperationShared`); `removeProject`; `browserAction` editor and editor-restart;
`setSessionArchived` / `archiveSessionWaiting` (every caller); `updateSessionMetadata` (a session's 置顶 and 重命名, button
audit B5, 12-12: `tryLockShared`, no busy check before or after). The `busy()` exception (`busyForShared`) applies only on these
paths (`lockProjectOperationWith` via `opLock.busy`, `createTerminalLocked`, `removeProject`, `openProject`, `saveProject`).
Everything else in §2 marked X is unchanged.

### 6.2 Blocking sites → poll (R1), and what each does when it gives up

| Site (afb3257c) | Function | Waits on | When the context ends first |
|---|---|---|---|
| claude_accounts_http.go:125 | mutateClaudeAccounts (update/scheduling with ProxyNodeID) | request ctx, exclusive | returns without a reply, as its existing `r.Context().Err()` check did (the client is gone) |
| desktop_registry.go:291 | newAccountDesktop | request ctx, exclusive | returns; nothing created |
| desktop_watch.go:70 | watchDesktopLogins, on "changed" | the watch's ctx, exclusive | skips that event (`continue`); the loop ends with the ctx anyway |
| mobile_cli_http.go:180 | continuePausedTerminal | request ctx, exclusive | 503 with the ctx error, as `runCLIChannel` answers a canceled ctx |
| host_cli_project.go:105 | releaseCLIProcess | `lifetimeContext()`, exclusive | skipped at shutdown (`closeProjectShares` closes everything) |
| host_tools.go:377 | restartPluginsAfterUnlock goroutine | `lifetimeContext()`, exclusive | skipped at shutdown |
| session_metadata.go:77 | setSessionArchived (phone archive/restore, desktop archive, terminal close) | request ctx, or `lifetimeContext()` when none, **shared** | returns the ctx error; nothing changed |
| code_terminal_login.go:80 | startCodeLogin follow-up | the login's ctx, shared or exclusive as admitted | returns; the login terminal stays as it ended |
| lifecycle.go:139 | closeService | — | unchanged: a blocking `Lock()`, shutdown waits on purpose (commented) |

The lifetime context ends only in `beginClose` (shutdown). Today (before) all of these waited without limit.

### 6.3 R2: the install path's implicit users of the running job

Name-based call graph over the package (go/ast, builtins and local names pruned) from `installClaudeDesktop`,
`keepNetworkAliveDuringInstall`, `monitorSafety`/`monitorSafetyWithProbe`, `desktopInstallFailure`, `describeFailure`:
`operationContext`, `setMessage` and `jobs.execution` are reached only inside `installClaudeDesktop` itself.

| Function | Before | Now |
|---|---|---|
| installClaudeDesktop | `ctx := s.operationContext()`; `s.setMessage(…)`; `s.jobs.execution().setSetupProgress(…)`; `RunMaintenanceScript(ctx, …, s.jobs.execution(), s.jobs.execution())` | `e := s.jobs.ownExecution()` once; `ctx := e.ctx`; `e.message`, `e.setSetupProgress`, `RunMaintenanceScript(ctx, …, e, e)` |
| keepNetworkAliveDuringInstall(parent) | explicit parent = the install's ctx | unchanged; gets `e.ctx` |
| monitorSafety → monitorSafetyWithProbe | own ctx: 45 s timeout off `s.lifetimeContext()`; `monitorSafetyOp`; probe `cage.ProbeExitIP(ctx, cfg)` (another package, explicit ctx); writes no job message or log | unchanged; it never used the job's execution |
| RunMaintenanceScript / runMaintenanceScript | explicit ctx and writers | `e.ctx`, `e` |
| stopMaintenanceUnit | `context.Background()` + 5 s on a new `Server{profile}` | unchanged |
| claudeDesktopHooks.maintenance (tests) | explicit ctx | `e.ctx` |
| desktopInstallFailure / describeFailure | read `s.jobs.snapshot().Log` | unchanged; that log now holds only the install's own lines |

Shared operations that read the running job implicitly now get the empty execution, as when no job runs:
`ensureProjectShare` (15 s off `operationContext()` = the lifetime ctx), and `setMessage`/`execution().Write` anywhere on their
paths are dropped instead of landing in the install's message, log or progress. `runDesktopScript` (BrowserProfile sign-in) is
not reachable in shared mode.

### 6.4 Closing terminals (Q2)

- A plain shell: `DELETE /api/terminals/{id}` → `closeTerminal` → `terminals.remove`. No `s.op`, unchanged; only the UI gate
  moved to `lockBusy`.
- A live Claude Code terminal: the desktop closes it with `POST /api/cli/sessions/{id}/archive` (`mobileArchiveSession` →
  `changeSessionArchive` → `setSessionArchived(r.Context())`), or `DELETE /api/terminals/{id}` → `archiveSessionWaiting(r.Context())`.
  Both now hold the lock shared (poll, no busy check, as before there was none).
- What `setSessionArchived` touches: `conversationMu`; with a request ctx, `account.mu` + `mobileAuthorized`; under
  `mobileCLI.mu` the session record (`mobileRecordPath(profile, id)`, `writePrivate`), the catalog entry, the active phone run
  (`cancel`, then waits for `done` after releasing the record lock); then `terminals.remove` of its terminal. No guest command,
  mount, preference, account file or Desktop file; nothing the install writes. Holding the lock shared while waiting for the
  phone run's end is the same wait as before under the exclusive lock (the run's end takes no blocking `s.op`).
- `closeTerminal` now waits on the request ctx (before: without limit) and returns silently when the client went meanwhile.
- UI: the pane header's 关闭当前标签, the close key and a live terminal's sidebar close/归档 follow `lockBusy`; history-session
  rows keep `busy`. The phone's archive/restore and a history row's archive are shared on the backend too (same function).

### 6.5 UI (built)

| Control | Built |
|---|---|
| `lockBusy` / `sharedLockJob` | desktop-install-job.mjs; main.jsx `lockBusy = jobLockBusy(status.job)`, `installRunning = sharedLockJob(status.job)` |
| 添加项目, per-project 新建终端, folder editor buttons, project menu 打开文件/重命名/编辑项目/移除项目 | `lockBusy` (sidebar prop `lockBusy`, also true during storage recovery) |
| TerminalMenu, home start button, open-project and new-terminal keys, `terminalKey` (close-tab included), pane header split/close, 恢复编辑器 | `lockBusy` |
| TerminalMenu during the install | BrowserProfile accounts that need a sign-in (`browserSignIn`: `browser_profile && (status !== "ready" \|\| code_unlinked)`) disabled; 创建 disabled while one is chosen |
| ProjectDialog | `busy = submitting \|\| lockBusy(job)`; the job message shows only when busy (never the install's); 共享本机项目 keeps any job (`shareBusy`) |
| Workspace tabs | live terminal close/归档 `closeBusy = lockBusy`; history rows `busy` |
| Unchanged | `environmentBusy` (置顶/外观, progress), `busy` everywhere else |

Button audit (cage-6d 12-12): the main surface now asks one rule per action, ui/src/action-availability.mjs, instead of
`busy` / `lockBusy` / `environmentBusy` per control. For this design: a session's or a Claude Code terminal's 置顶 and 重命名
(sidebar row, rename dialog's 保存名称) follow `lockBusy` (`canEditSession`), a history row's open keeps any job
(`canOpenSession`), a plain shell's close needs no job gate (`canCloseTerminal`), a project's 置顶/外观 are always offered and
the project menu always opens.

### 6.6 Tests added

Go (op_shared_test.go): `TestSharedOperationsRunBesideTheInstallOnly` (install vs update / opening / settings: rename 200 vs 409,
remove 200 vs 409, open 400 vs 409, editor 400 vs 409, shell terminal passes the lock vs `errTerminalBusy`, `claude-login` and a
BrowserProfile sign-in always `errTerminalBusy`, `tryLockShared` vs exclusive `TryLock`), `TestStopDuringTheInstallWaitsForSharedOperations`
(the stop waits as a writer, shuts new shared ops out, runs after the shared op; the install is recorded canceled),
`TestSharedOperationKeepsItsOwnContextAndLog` (a shared op's ctx outlives the install; its message/log/progress never reach
the install's; a settings job's execution is still reached), `TestPollingWaiterDoesNotShutSharedOperations` (`releaseCLIProcess`
and an exclusive `waitOpLock` issued during the install leave `tryLockShared` working; neither finishes before the release; a
60 ms ctx gives up), `TestClosingClaudeTerminalRunsBesideTheInstall` (archive completes during the install, waits during an
update), `TestSessionMetadataRunsBesideTheInstallOnly` (button audit B5: 置顶 + 重命名 saved during the install, `errTerminalBusy`
during an update or settings job and while another shared op holds its turn). Teeth: a blocking `Lock()` in place of the poll fails the polling test; `execution()` returning the shared execution
fails the context/log test. `desktop_install_progress_test.go` uses `ownExecution()`.

UI: desktop-install-job.test.mjs (`lockBusy`, `sharedLockJob`), terminal-menu-state.test.mjs (`browserSignIn`);
desktop-install-progress-smoke flipped and extended (requests seen during the install: POST /terminals, DELETE /terminals/{id},
POST /cli/sessions/{id}/archive, /browser/editor, /browser/editor-restart, /projects/save ×3, /projects/open, /projects/remove;
the install runs on; disabled during the update, the opening and another job).

## 7. The install's confirmation (user 12-12, separate commits)

Before every `claude-desktop-install` started from the app: one sentence 「安装过程中部分功能将暂时不可用。」 (en "Some features
will be unavailable during the install."), 取消 + the action's button. desktop-install-confirm.mjs `desktopInstallConfirm(installed)`:
first install 「安装 Claude Desktop？」 / 下载并安装; repair (更新 / 修复安装, or the Desktop is installed) 「修复安装 Claude Desktop？」 /
修复安装; state unreadable 「安装 Claude Desktop？」 / 继续. Wired in claude-desktop.jsx `run("install")` and the page's failure tool
`install-desktop`, and main.jsx `failureTool("install-desktop")` (home card, settings carry-on; reads `/claude-desktop` for the
installed state). Not on the update (its own `CLAUDE_DESKTOP_UPDATE_CONFIRM`, shown only when the Desktop runs; the update
event's prompt uses the same; the failure tool `update-desktop` has none). Screenshots: install-confirm-{light,dark}.png,
repair-confirm-{light,dark}.png.
