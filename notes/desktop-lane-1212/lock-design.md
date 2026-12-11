# 方案 2：Claude Desktop 安装期间放行的短操作 — 锁设计（phase 1b，未实现）

Base: 0c8b1b13 + phase 1a (5d2c134e, e49d8c8b, afb3257c). Line numbers are at afb3257c.
Scope: only the job kind `claude-desktop-install` (also run by 更新 / 修复安装). `claude-desktop-update` keeps the
exclusive lock (it closes and reopens windows; restoreUpdatedDesktops gives up on a canceled context).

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
| claude_accounts_http.go:125/126 | mutateClaudeAccounts (update/scheduling with ProxyNodeID) | Lock **W** | user action on the accounts page |
| claude_accounts_http.go:249/252, 342/345, 857/860 | cancelClaudeDraft, deleteClaudeAccount, recoverClaudeLogin | TryLock X | |
| claude_accounts_http.go:796/801 | runClaudeRefresh (finished login) | TryLock X | means "no terminal admission in progress"; shared admissions hold RLock, so a successful exclusive TryLock still proves it; during the install it never succeeds → pending login ID kept (conservative, as today) |
| claude_history.go:202/205 | setClaudeHistory | TryLock X | |
| claude_switch.go:84/88, 153/156, 342/345 | mobileSessionAccount, switchClaudeAccount, cancelClaudeSwitch | TryLock X | :320 calls `createTerminalLocked` exclusive |
| cli_channel.go:740/743 | terminalConversationAction | TryLock X | |
| cloud_guest_share.go:144/160 | guestClientShare (共享本机项目) | TryLock X | + `busy()` :152; ProjectDialog must keep it disabled (§4) |
| code_terminal_login.go:80/85/89 | startCodeLogin goroutine | Lock **W → S** | hand-rolled two-path unlock; becomes poll `tryLockShared` + `unlockShared` on both paths |
| code_terminal_login.go:219/223 | observeCodeLogin | TryLock X | background; skips when busy |
| control_lifecycle.go:65 → 97/118/128/140, 152/169/179 | handoff → handoffWithVMOwnerLocked / handoffPreservingVMLocked | TryLock X | hand-rolled multi-path Unlock (7 paths, all exclusive, unchanged); checks `jobs.snapshot().Running`, `terminals.hasLive()` under the exclusive lock — still consistent because shared ops cannot hold RLock then |
| desktop_local_control.go:90/96/101/113, :131 submit(&s.op,"stop") | desktopLocalControl release | TryLock X | hand-rolled; :113 `defer` after two early Unlocks and two handoff tail calls; unchanged. The stop it submits takes `&s.op` exclusive |
| desktop_registry.go:237/241, 332/336, 375/379 | restoreDefaultDesktop, updateAccountDesktopMetadata, deleteAccountDesktop | TryLock X | |
| desktop_registry.go:291/292 | newAccountDesktop | Lock **W** | |
| desktop_registry.go:650/652 | desktopCatalog reconcile | TryLock X | "only the lock holder may change an instance's owner or service": still never during the install |
| desktop_watch.go:70/79 | watchDesktopLogins (on "changed") | Lock **W** | background, fires on Desktop login changes |
| device_check.go:271/275 | deviceCheck | TryLock X | |
| device_reset.go:1687/1695/1704, 2021/2025 | deviceResetRestoreHandler, deleteArchive | TryLock X | hand-rolled two Unlocks, unchanged |
| file_input.go:518 (lockProjectOperation)/522 | fileInputAction "directory" | X | + `busy()` :523; stays exclusive (not 「打开文件」) |
| guest_disk_recovery.go:40/44 | registerGuestDiskRecovery | TryLock X | |
| guest_install.go:114/122 | guestInstallation reselect | TryLock X | + `busy()` |
| host_cli.go:296 (lockCompletion)/299 | hostCLIStart | X | + `busy()` :303 |
| host_cli_login.go:104/107 | hostCLILogin | TryLock X | :135 `createTerminal` stays exclusive |
| host_cli_project.go:105/106 | releaseCLIProcess | Lock **W** | host CLI process end |
| host_tools.go:377/378 | restartPluginsAfterUnlock | Lock **W** | after account unlock |
| host_tools_api.go:457/461 | setHostTools | TryLock X | |
| initialization.go:221 (lockCompletion)/225/232 | initialization | X | + `busy()` :247 |
| jobs.go:168/169 | job worker `operation.Lock()` | Locker; **S** for the install via RLocker | other kinds exclusive |
| jobs_service.go:24 | lockCompletion (poll TryLock) | X | + `busy()` :21 = "no job"; precedent for poll-acquire |
| jobs_service.go:55 | submitJobWithInitiator(&s.op) | **S** for install kind only | |
| lifecycle.go:139/140 | closeService | Lock W | shutdown; waiting is intended |
| mobile_cli.go:161/164, mobile_cli_adopt.go:17/20 | submitMobileTurn, promoteMobileConversation | TryLock X | + `busy()` mobile_cli.go:98 |
| mobile_cli_http.go:180/181 | continuePausedTerminal | Lock **W** | phone/paused session |
| plugin_drafts.go:619/623, remote_plugin_sync.go:129/133 | installHostPluginDraft, syncHostPlugin | TryLock X | |
| project_groups.go:132 (lockProjectOperation)/136 | saveProject | → **S** | + `busy()` :140 → `busyForShared` |
| project_operation.go:21/24, 65/72 | lockProjectOperation | → shared variant | hand-rolled: early Unlock on ctx/epoch cancel (:24, :72); waits for the network monitor via `networkMonitorDone` + `projectOperationWaiters`; its `busy()` :30, :64 → `busyForShared`. Keep the exclusive variant for file_input.go |
| project_remove.go:20/24 | removeProject | TryLock → **S** | + `busy()` :28 → `busyForShared` |
| projects.go:78 (lockProjectOperation)/83 | openProject | → **S** | + `busy()` :87 → `busyForShared` |
| proxy_interface.go:419/422 | verifyProxyInterfaceBeforeUse | TryLock X | VM stopped only |
| resources.go:204/209, restart_pending.go:130/134 | applyResources, restoreAppliedSettings | TryLock X | |
| runtime.go:308/325 | runEnvironmentMonitorTick (attach/health) | TryLock X | + `busy()` :310; skipped during the install, as today |
| runtime.go:1023/1033 | withNetworkMonitorLock | TryLock X | hand-rolled: publishes `networkMonitorDone` under `s.mu`; skipped during the install, as today |
| session_metadata.go:18/21, 210/213 | updateSessionMetadata, purgeSession | TryLock X | |
| session_metadata.go:77/78 | setSessionArchived (also `closeTerminal` of a CLI terminal) | Lock **W** | §5 R1/R3 |
| terminal_login_link.go:70/74 | terminalLoginLink (BrowserProfile only) | TryLock X | |
| terminal_service.go:308/311 | createTerminal | TryLock → **S** only via `POST /api/terminals` | `busy()` :388 → `busyForShared` only when `input.shared` |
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
| 新建终端 per project :622; home start button main.jsx:2856; TerminalMenu main.jsx:1086 (terminal-menu.jsx 141–177); terminal split buttons pane-headers.jsx:68/71; shortcut new-terminal main.jsx:1907 (`terminalKey`) | `busy` | `lockBusy`; close-tab (pane-headers.jsx:57, the `close-tab` key) stays `busy` (Q2) |
| Project menu 打开文件 :166, per-folder editor buttons :650, 重命名 :184, 编辑项目 :202, 移除项目 :213 | `busy` | `lockBusy` (置顶/外观 already `environmentBusy`) |
| 恢复编辑器 pane-headers.jsx:238 (`jobBusy`, main.jsx:2262) | `busy` | `lockBusy` |
| ProjectDialog project-dialog.jsx:116 `busy = submitting || status.job.running`; :139/:232 show `status.job.message` | any job | `lockBusy`; never show the install's message there (its progress is the Desktop page's); the 共享本机项目 controls (:261/:264) keep `busy` (stays exclusive) |
| desktop-install-job.mjs / main.jsx comments; desktop-install-progress-smoke.mjs | "terminals, projects and the editor wait" | rewrite: they run during the install, wait during update/opening/other jobs |

A BrowserProfile account login chosen in TerminalMenu during the install is refused by the backend (409 `环境正在执行其他操作`) and shows as today's error.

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
- **R2 — the install's context and log leak to shared ops (plan gap).** `operationContext()`, `setMessage`, `jobs.execution()`
  return the running job's execution to any goroutine. Today short ops never run while a job is active, so they always get the
  lifetime context. With sharing, `ensureProjectShare` (projects.go:229) and `runDesktopScript` would bind to the install's
  context (canceled at its end or by 停止安装) and write into its log/progress. The §0 `execution()` change is required.
- **R3 — closing terminals is not in the list.** New terminals open during the install, but the close button and the close key
  stay disabled (a CLI terminal's close takes the blocking exclusive lock). A plain shell's close takes no `s.op`. Q2.
- **R4 — BrowserProfile logins must wait** (§1), so a terminal-menu choice can fail during the install; plain logins are fine.
- **R5 —** RWMutex is not reentrant; any future shared op that acquires again while a writer waits deadlocks. Rule: Try only.
- **R6 —** A stop during the install also waits for in-flight shared ops (a mount has a 15 s budget; editor open a guestAPI call).
- **R7 —** Guest: user `apt` in a new terminal fails on the dpkg lock while the install runs.
- **R8 (phase 1a, kept) —** a cancel that lands after the install's `run()` returned nil but before `finishLocked` records the job
  as canceled although Desktop is installed; the page re-reads the real state, so it shows installed. A half-unpacked package after
  停止安装 reads as not installed (下载并安装); the next maintenance run replays dpkg (apt-bootstrap.sh).

Open questions: **Q1** accept R1's poll-acquire change? **Q2** add closing terminals (at least plain shells) to the list?
**Q3** also allow the accounts page's plain 添加账号 (no node), shown safe in §1?
