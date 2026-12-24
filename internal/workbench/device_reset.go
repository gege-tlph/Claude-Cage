package workbench

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"al.essio.dev/pkg/shellescape"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/containerenv"
	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/guestprofile"
	"github.com/Lee-xeo/Claude-Cage/internal/host"
	"github.com/Lee-xeo/Claude-Cage/internal/paths"
	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
	"github.com/Lee-xeo/Claude-Cage/internal/vm"
	"github.com/Lee-xeo/Claude-Cage/internal/vmname"
	"github.com/lima-vm/lima/v2/pkg/guestidentity"
)

//go:embed device_reset.py
var deviceResetScript string

var deviceResetIDPattern = regexp.MustCompile(`^[0-9a-f]{8,32}$`)

type deviceResetSummary struct {
	Hostname              string `json:"hostname,omitempty"`
	MACSuffix             string `json:"mac_suffix,omitempty"`
	UUIDPrefix            string `json:"uuid_prefix,omitempty"`
	MachineIDPrefix       string `json:"machine_id_prefix,omitempty"`
	CPUName               string `json:"cpu_name,omitempty"`
	SystemSerialSuffix    string `json:"system_serial_suffix,omitempty"`
	Username              string `json:"username,omitempty"`
	BrowserUsername       string `json:"browser_username,omitempty"`
	AudioDescription      string `json:"audio_description,omitempty"`
	DisplaySize           string `json:"display_size,omitempty"`
	BrowserSize           string `json:"browser_size,omitempty"`
	RuntimeKind           string `json:"runtime_kind,omitempty"`
	SMBIOSSupported       bool   `json:"smbios_supported"`
	VZIdentifierSupported bool   `json:"vz_identifier_supported"`
}

type deviceResetTarget struct {
	ID              string `json:"id"`
	Title           string `json:"title"`
	Description     string `json:"description"`
	AffectsIdentity bool   `json:"affects_identity"`
	DefaultSelected bool   `json:"default_selected"`
	Present         bool   `json:"present"`
	Bytes           int64  `json:"bytes"`
	Files           int    `json:"files"`
}

type deviceResetBatch struct {
	ID               string   `json:"id"`
	CreatedAt        int64    `json:"created_at"`
	Count            int      `json:"count"`
	ItemIDs          []string `json:"item_ids,omitempty"`
	Bytes            int64    `json:"bytes"`
	PreviousHostname string   `json:"previous_hostname,omitempty"`
	// Kind "restore": what a restore found in the original places.
	Kind string `json:"kind,omitempty"`
}

type deviceResetArchive struct {
	ID                 string                `json:"id"`
	State              string                `json:"state"`
	CreatedAt          int64                 `json:"created_at"`
	RuntimeKind        string                `json:"runtime_kind"`
	PreviousHostname   string                `json:"previous_hostname,omitempty"`
	PreviousUsername   string                `json:"previous_username,omitempty"`
	Bytes              int64                 `json:"bytes"`
	InstanceName       string                `json:"instance_name,omitempty"`
	HasInstance        bool                  `json:"has_instance,omitempty"`
	HasBaseTemplate    bool                  `json:"has_base_template,omitempty"`
	HasBaseVersion     bool                  `json:"has_base_version,omitempty"`
	HasBaseBuiltBy     bool                  `json:"has_base_built_by,omitempty"`
	HasGuestProfile    bool                  `json:"has_guest_profile,omitempty"`
	ContainerArchiveID string                `json:"container_archive_id,omitempty"`
	PreviousProfile    *guestprofile.Profile `json:"previous_profile,omitempty"`
	// InPlace names pieces (archivePieces) of this environment that are not
	// in the archive because they are back in their places: a rollback put
	// them back before another piece failed. A restore leaves them there.
	InPlace []string `json:"in_place,omitempty"`
	// RestoreSwap, while a restore moves this archive's pieces back, names
	// the folder holding the environment it replaces (审查 N3c). Startup
	// recovery reads it if the restore stopped part way.
	RestoreSwap string `json:"restore_swap,omitempty"`
	// ClearSignIns: the environment has sign-ins that a keyless password
	// reset or a deletion of the account cleared elsewhere (account_reset.go).
	// Restoring it clears them before the network opens. Missing in manifests
	// of earlier versions.
	ClearSignIns bool `json:"clear_sign_ins,omitempty"`
}

// Archive states. A rebuild or restore writes staging while it moves files;
// ready archives are listed and restored; deleting ones are listed and can
// only be deleted again; incomplete ones were found in staging at startup
// without everything their manifest names, and can only be deleted.
const (
	archiveStaging    = "staging"
	archiveReady      = "ready"
	archiveDeleting   = "deleting"
	archiveIncomplete = "incomplete"
)

type archivePiece struct {
	name string
	has  *bool
}

// archivePieces are the files and folders an archive of a's environment can
// hold, by their names in the archive directory.
func (a *deviceResetArchive) archivePieces() []archivePiece {
	return []archivePiece{
		{"lima-instance", &a.HasInstance},
		{"lima-base", &a.HasBaseTemplate},
		{"base-version", &a.HasBaseVersion},
		{"base-built-by", &a.HasBaseBuiltBy},
		{"guest-profile.json", &a.HasGuestProfile},
	}
}

func (a *deviceResetArchive) inPlace() map[string]bool {
	out := make(map[string]bool, len(a.InPlace))
	for _, name := range a.InPlace {
		out[name] = true
	}
	return out
}

func pathExists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

type deviceResetResult struct {
	Mode              string             `json:"mode"`
	CompletedAt       int64              `json:"completed_at"`
	Incomplete        bool               `json:"incomplete,omitempty"`
	Stage             string             `json:"stage,omitempty"`
	Irreversible      bool               `json:"irreversible"`
	ArchiveID         string             `json:"archive_id,omitempty"`
	BatchID           string             `json:"batch_id,omitempty"`
	BatchState        string             `json:"batch_state,omitempty"`
	Before            deviceResetSummary `json:"before"`
	After             deviceResetSummary `json:"after"`
	CleanedItems      []string           `json:"cleaned_items"`
	SkippedItems      []string           `json:"skipped_items,omitempty"`
	VZIdentifierReset bool               `json:"vz_identifier_reset,omitempty"`
	SMBIOSRotated     bool               `json:"smbios_rotated,omitempty"`
	OSRotated         bool               `json:"os_rotated,omitempty"`
	// Excluded: what an import (Mode "import") did not take over from the
	// package's device (importedDevice.excluded).
	Excluded []string `json:"excluded,omitempty"`
}

type deviceResetStatus struct {
	Supported         bool                      `json:"supported"`
	UnsupportedReason string                    `json:"unsupported_reason,omitempty"`
	RuntimeKind       string                    `json:"runtime_kind"`
	HostOS            string                    `json:"host_os"`
	Container         bool                      `json:"container"`
	VMRunning         bool                      `json:"vm_running"`
	Ready             bool                      `json:"ready"`
	LegacyProfile     bool                      `json:"legacy_profile"`
	Current           deviceResetSummary        `json:"current"`
	Targets           []deviceResetTarget       `json:"targets"`
	Protected         []string                  `json:"protected"`
	Archives          []deviceResetArchive      `json:"archives"`
	RecoveryBatches   []deviceResetBatch        `json:"recovery_batches"`
	LastResult        *deviceResetResult        `json:"last_result,omitempty"`
	AudioModels       []guestprofile.AudioModel `json:"audio_models"`
}

type guestResetInspectResponse struct {
	Version         int                 `json:"version"`
	Hostname        string              `json:"hostname"`
	MachineIDPrefix string              `json:"machine_id_prefix"`
	CPUName         string              `json:"cpu_name"`
	Items           []deviceResetTarget `json:"items"`
	Batches         []deviceResetBatch  `json:"batches"`
}

type guestResetActionResponse struct {
	Status          string `json:"status"`
	BatchID         string `json:"batch_id"`
	Irreversible    bool   `json:"irreversible"`
	OSRotated       bool   `json:"os_rotated"`
	Hostname        string `json:"hostname"`
	MachineIDPrefix string `json:"machine_id_prefix"`
	Outcomes        []struct {
		ID     string `json:"id"`
		Status string `json:"status"`
		Reason string `json:"reason"`
	} `json:"outcomes"`
}

type deviceResetHooks struct {
	runGuestReset  func(context.Context, map[string]any) ([]byte, error)
	stopEnv        func(context.Context) error
	startEnv       func(bool) error
	currentLima    func(context.Context, string) (vm.IdentityInfo, error)
	rotateLima     func(context.Context, string, *guestidentity.Identity) (*guestidentity.Identity, bool, error)
	defaultDesktop func(context.Context) ([]byte, error)
	archiveDirSize func(string) int64
	// archivedContainers stands in for the container engine in tests.
	archivedContainers func() (archivedContainers, error)
	// afterRestoreMove runs after each piece a Lima restore moves, named
	// "current:<piece>" or "archive:<piece>"; tests stop the restore there.
	afterRestoreMove func(string)
}

// archivedContainers: what archive recovery, restore and deletion ask the
// container engine about the containers device-reset archives hold.
type archivedContainers interface {
	HasArchive(context.Context, string) (bool, error)
	DeleteArchive(context.Context, string) error
	CurrentIdentity(context.Context) (*guestidentity.Identity, error)
	ArchiveCurrent(context.Context, string) (string, error)
	RestoreArchive(context.Context, string) error
}

func (s *Server) loadArchivedContainers() (archivedContainers, error) {
	if s.deviceReset.archivedContainers != nil {
		return s.deviceReset.archivedContainers()
	}
	return containerenv.Load(s.profile)
}

// mayHoldArchivedContainer: an archive whose old container, if a container
// rebuild archived one, is under the archive's own ID. One without a manifest
// does not say its runtime; this profile's runtime does.
func (s *Server) mayHoldArchivedContainer(manifest *deviceResetArchive) bool {
	return manifest.RuntimeKind == "container" || manifest.RuntimeKind == "" && containerenv.Configured(s.profile)
}

func defaultDeviceResetTargets() []deviceResetTarget {
	return []deviceResetTarget{
		{
			ID:              "browser_profile",
			Title:           "浏览器完整资料与登录态",
			Description:     "Cookie、LocalStorage、IndexedDB、浏览器设备 ID（Local State）、历史与登录配置",
			AffectsIdentity: true,
			DefaultSelected: true,
		},
		{
			ID:              "claude_code",
			Title:           "Claude Code 登录与设备状态",
			Description:     "CLI 认证凭据、用户/设备标识与本地缓存",
			AffectsIdentity: true,
			DefaultSelected: true,
		},
		{
			ID:              "claude_desktop",
			Title:           "Claude Desktop 登录与应用数据",
			Description:     "桌面端 Cookie、存储、GPU 缓存与本地设备状态",
			AffectsIdentity: true,
			DefaultSelected: true,
		},
		{
			ID:              "editor_state",
			Title:           "内置编辑器状态与缓存",
			Description:     "工作区界面布局、最近打开记录与编辑器缓存（不影响项目文件）",
			AffectsIdentity: false,
			DefaultSelected: true,
		},
		{
			ID:              "system_traces",
			Title:           "终端历史与系统临时痕迹",
			Description:     "Shell 命令历史、临时状态与旧控制扩展目录",
			AffectsIdentity: false,
			DefaultSelected: true,
		},
	}
}

func validDeviceResetTarget(id string) bool {
	for _, t := range defaultDeviceResetTargets() {
		if t.ID == id {
			return true
		}
	}
	return false
}

func protectedDeviceResetItems() []string {
	return []string{
		"宿主机上所有项目文件夹（双向共享，绝不删除或修改）",
		"代理订阅、节点配置与出口规则",
		"密码库、收藏与 Cage lite 应用通用设置",
	}
}

func (s *Server) registerDeviceReset(mux *discoverableMux) {
	mux.HandleFunc("GET /api/environment/device-reset", s.deviceResetStatusHandler)
	mux.HandleFunc("POST /api/environment/device-reset/preview", s.deviceResetPreviewHandler)
	mux.HandleFunc("POST /api/environment/device-reset/execute", s.deviceResetExecuteHandler)
	mux.HandleFunc("POST /api/environment/device-reset/import", s.deviceImportHandler)
	mux.HandleFunc("POST /api/environment/device-reset/restore", s.deviceResetRestoreHandler)
	mux.HandleFunc("POST /api/environment/device-reset/delete-archive", s.deviceResetDeleteArchiveHandler)
}

func (s *Server) deviceResetArchivesRoot() string {
	return filepath.Join(s.profile, "state", "device-reset-archives")
}

func (s *Server) deviceResetLastResultPath() string {
	return filepath.Join(s.profile, "state", "device-reset-last.json")
}

func (s *Server) deviceResetLimaHome() string {
	return filepath.Join(s.profile, "state", "lima")
}

func (s *Server) hookCurrentLima(ctx context.Context, name string) (vm.IdentityInfo, error) {
	if s.deviceReset.currentLima != nil {
		return s.deviceReset.currentLima(ctx, name)
	}
	home, logical := s.commandLimaHome()
	return vm.CurrentIdentityAt(ctx, home, logical, name)
}

func (s *Server) hookRotateLima(ctx context.Context, name string, next *guestidentity.Identity) (*guestidentity.Identity, bool, error) {
	if s.deviceReset.rotateLima != nil {
		return s.deviceReset.rotateLima(ctx, name, next)
	}
	home, logical := s.commandLimaHome()
	return vm.RotateIdentityAt(ctx, home, logical, name, next)
}

// hookStopEnv stops the environment with its commands under ctx: the
// operation's context, or one a cancel does not end (rollbackContext).
func (s *Server) hookStopEnv(ctx context.Context) error {
	if s.deviceReset.stopEnv != nil {
		return s.deviceReset.stopEnv(ctx)
	}
	return s.stopEnvironmentContext(ctx)
}

// rollbackStopTimeout bounds a rollback's stop, which a cancel does not end:
// the Windows stop gives the VM 3 minutes 10 seconds (internal/vm).
const rollbackStopTimeout = 5 * time.Minute

// rollbackContext is ctx without its cancel: a rebuild canceled by 停止环境,
// a sign-out or closing Cage lite must still stop the new environment and
// put the old one back, or its archive stays behind (审查 A1, 2026-12-03).
func rollbackContext(ctx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), timeout)
}

func (s *Server) hookStartEnv(syncTimezone bool) error {
	if s.deviceReset.startEnv != nil {
		return s.deviceReset.startEnv(syncTimezone)
	}
	return s.startEnvironment(syncTimezone)
}

func (s *Server) runGuestDeviceReset(ctx context.Context, request map[string]any) ([]byte, error) {
	if s.deviceReset.runGuestReset != nil {
		return s.deviceReset.runGuestReset(ctx, request)
	}
	p, err := guestprofile.Load(s.profile)
	if err != nil {
		return nil, err
	}
	input, err := json.Marshal(request)
	if err != nil {
		return nil, err
	}
	return s.guest(ctx, deviceResetCommand(p.WorkHomePath(), p.BrowserHomePath(), input))
}

var deviceResetProgram = sync.OnceValue(func() string { return inlinePython("device_reset.py", deviceResetScript) })

// deviceResetCommand runs the reset helper for one request, which it reads
// from standard input.
func deviceResetCommand(workHome, browserHome string, input []byte) string {
	python := []string{"sudo", "-n", "/usr/bin/python3", "-I", "-c", deviceResetProgram(), workHome, browserHome}
	return "exec " + shellescape.QuoteCommand(python) + " <<'DEVICE_RESET_INPUT'\n" + string(input) + "\nDEVICE_RESET_INPUT\n"
}

func macSuffix(mac string) string {
	parts := strings.Split(mac, ":")
	if len(parts) == 6 {
		return "..:" + parts[4] + ":" + parts[5]
	}
	return ""
}

func prefixOf(text string, n int) string {
	if len(text) < n {
		return text
	}
	return text[:n]
}

func suffixOf(text string, n int) string {
	if len(text) <= n {
		return text
	}
	return ".." + text[len(text)-n:]
}

func buildDeviceSummary(profile *guestprofile.Profile, id *guestidentity.Identity, runtimeKind, guestHostname, guestMachineIDPrefix string) deviceResetSummary {
	summary := deviceResetSummary{
		RuntimeKind:           runtimeKind,
		SMBIOSSupported:       runtimeKind == "qemu",
		VZIdentifierSupported: runtimeKind == "vz",
		MachineIDPrefix:       guestMachineIDPrefix,
	}
	if profile != nil {
		summary.Hostname = profile.Hostname
		summary.Username = profile.Username
		summary.BrowserUsername = profile.BrowserUsername
		summary.AudioDescription = profile.AudioDescription
		if profile.DisplayWidth > 0 && profile.DisplayHeight > 0 {
			summary.DisplaySize = fmt.Sprintf("%dx%d", profile.DisplayWidth, profile.DisplayHeight)
		}
		if profile.BrowserWidth > 0 && profile.BrowserHeight > 0 {
			summary.BrowserSize = fmt.Sprintf("%dx%d", profile.BrowserWidth, profile.BrowserHeight)
		}
	} else {
		summary.Username = "cage"
		summary.BrowserUsername = "cage-browser"
	}
	if id != nil {
		if id.Hostname != "" {
			summary.Hostname = id.Hostname
		}
		summary.MACSuffix = macSuffix(id.MACAddress)
		summary.UUIDPrefix = prefixOf(id.UUID, 8)
		if id.SystemSerial != "" {
			summary.SystemSerialSuffix = suffixOf(id.SystemSerial, 4)
		}
		if summary.MachineIDPrefix == "" && len(id.MachineID()) >= 8 {
			summary.MachineIDPrefix = id.MachineID()[:8]
		}
	}
	if guestHostname != "" {
		summary.Hostname = guestHostname
	}
	return summary
}

func (s *Server) detectRuntimeAndIdentity(ctx context.Context) (runtimeKind string, id *guestidentity.Identity, err error) {
	if containerenv.Configured(s.profile) {
		env, loadErr := containerenv.Load(s.profile)
		if loadErr != nil {
			return "container", nil, loadErr
		}
		cid, idErr := env.CurrentIdentity(ctx)
		return "container", cid, idErr
	}
	instName := cage.InstanceName(s.profile, s.environmentDir())
	info, infoErr := s.hookCurrentLima(ctx, instName)
	if infoErr != nil {
		if runtime.GOOS == "darwin" {
			return "vz", nil, infoErr
		}
		return "qemu", nil, infoErr
	}
	kind := info.VMType
	if kind == "" {
		if runtime.GOOS == "darwin" {
			kind = "vz"
		} else {
			kind = "qemu"
		}
	}
	return kind, info.Identity, nil
}

func (s *Server) loadLastDeviceResetResult() *deviceResetResult {
	data, err := os.ReadFile(s.deviceResetLastResultPath())
	if err != nil {
		return nil
	}
	var result deviceResetResult
	if json.Unmarshal(data, &result) != nil || result.Mode == "" {
		return nil
	}
	return &result
}

func (s *Server) saveLastDeviceResetResult(result *deviceResetResult) error {
	if result == nil {
		return nil
	}
	path := s.deviceResetLastResultPath()
	location, err := cage.GetStorageLocation(s.profile)
	if err != nil {
		return err
	}
	if location.Custom {
		// The managed state junction is valid storage, but the private writer
		// must protect its real directory rather than the reparse point.
		dir, err := paths.Resolve(filepath.Dir(path))
		if err != nil {
			return err
		}
		path = filepath.Join(dir, filepath.Base(path))
	}
	if err := host.EnsurePrivateDir(filepath.Dir(path)); err != nil {
		return err
	}
	return writePrivate(path, result)
}

func (s *Server) listDeviceResetArchives() []deviceResetArchive {
	root := s.deviceResetArchivesRoot()
	entries, err := os.ReadDir(root)
	if err != nil {
		return []deviceResetArchive{}
	}
	archives := make([]deviceResetArchive, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() || !deviceResetIDPattern.MatchString(entry.Name()) {
			continue
		}
		manifestPath := filepath.Join(root, entry.Name(), "manifest.json")
		data, err := os.ReadFile(manifestPath)
		if err != nil {
			continue
		}
		var archive deviceResetArchive
		if json.Unmarshal(data, &archive) != nil || !listedArchiveState(archive.State) || archive.ID != entry.Name() {
			continue
		}
		archives = append(archives, archive)
	}
	sort.Slice(archives, func(i, j int) bool {
		return archives[i].CreatedAt > archives[j].CreatedAt
	})
	return archives
}

// markDeviceArchives marks every old environment kept on this computer that
// can be restored, now or once startup has sorted it out, to have its
// sign-ins cleared then (ClearSignIns).
func (s *Server) markDeviceArchives() error {
	root := s.deviceResetArchivesRoot()
	entries, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		// None, unless they are on a disk that is not connected.
		_, err = cage.GetStorageLocation(s.profile)
		return err
	}
	if err != nil {
		return err
	}
	var failures []error
	for _, entry := range entries {
		if !entry.IsDir() || !deviceResetIDPattern.MatchString(entry.Name()) {
			continue
		}
		dir := filepath.Join(root, entry.Name())
		path := filepath.Join(dir, "manifest.json")
		var manifest deviceResetArchive
		data, err := os.ReadFile(path)
		switch {
		case err == nil:
			// Anything else is never restored.
			if json.Unmarshal(data, &manifest) != nil || manifest.ID != entry.Name() || manifest.State != archiveReady && manifest.State != archiveStaging {
				continue
			}
		case errors.Is(err, os.ErrNotExist):
			// Startup may find its old container (recoverStagingArchive).
			manifest = deviceResetArchive{ID: entry.Name(), State: archiveStaging}
			if info, err := entry.Info(); err == nil {
				manifest.CreatedAt = info.ModTime().Unix()
			}
		default:
			failures = append(failures, err)
			continue
		}
		if manifest.ClearSignIns {
			continue
		}
		manifest.ClearSignIns = true
		if err := writePrivate(path, manifest); err != nil {
			failures = append(failures, fmt.Errorf("archive %s: %w", manifest.ID, err))
		}
	}
	return errors.Join(failures...)
}

// listedArchiveState: the states the archive list shows, and delete accepts.
func listedArchiveState(state string) bool {
	return state == archiveReady || state == archiveDeleting || state == archiveIncomplete
}

// keepDeviceArchive makes an archive a rollback could not empty a ready one
// the list shows and restores: its flags say what it still holds, InPlace
// names the pieces of the old environment that existed before (had) and are
// back in their places. An archive left holding nothing is removed (kept is
// false then).
func (s *Server) keepDeviceArchive(dir string, manifest *deviceResetArchive, had map[string]bool) (kept bool, err error) {
	manifest.InPlace = nil
	holds := manifest.ContainerArchiveID != ""
	for _, piece := range manifest.archivePieces() {
		*piece.has = pathExists(filepath.Join(dir, piece.name))
		holds = holds || *piece.has
		if !*piece.has && had[piece.name] {
			manifest.InPlace = append(manifest.InPlace, piece.name)
		}
	}
	manifestPath := filepath.Join(dir, "manifest.json")
	if !holds {
		_ = os.Remove(manifestPath)
		return false, os.Remove(dir)
	}
	manifest.State = archiveReady
	manifest.Bytes = s.measureDirBytes(dir)
	return true, writePrivate(manifestPath, manifest)
}

// rebuildArchiveKept ends a rebuild's rollback that could not put the old
// environment back: the archive is kept as a ready one (keepDeviceArchive)
// and the failure names it in reason. A cancel is left out of the failure's
// causes: a job shows a canceled one as 「已取消」 alone, without the archive.
func (s *Server) rebuildArchiveKept(dir string, manifest *deviceResetArchive, had map[string]bool, cause, rollbackErr error, reason, next string, tools ...string) error {
	kept, keepErr := s.keepDeviceArchive(dir, manifest, had)
	diagnostics.Log("error", "device-reset", fmt.Sprintf("rebuild rollback incomplete archive=%s kept=%v cause=%v rollback=%v keep=%v", manifest.ID, kept, cause, rollbackErr, keepErr))
	if !kept && keepErr == nil {
		// Nothing had been moved into the archive: the old environment is
		// all in its places.
		return fmt.Errorf("已回滚到原有环境：%w", cause)
	}
	detail := errors.Join(rollbackErr, keepErr)
	if !errors.Is(cause, context.Canceled) {
		detail = errors.Join(cause, detail)
	}
	return usererror.Fail("彻底换新机", reason, next, detail, tools...)
}

// recoverDeviceResetArchives runs at startup, before any job can move an
// archive: one a rebuild or restore left in staging (Cage lite closed or
// killed while it ran, or a rollback that ended early before 2026-12-03,
// 审查 A1) is listed again. If it holds exactly what its manifest names it
// becomes ready; other content becomes incomplete, listed and deletable but
// never restored. A folder without a manifest but with content is recorded
// as incomplete; an empty leftover is removed.
//
// A container rebuild names its archived container in the manifest only
// after the rename, and a stop in between leaves the old container under the
// archive's own ID without the name (审查 N3): the engine is asked, and a
// container found there is the archive's.
func (s *Server) recoverDeviceResetArchives() {
	root := s.deviceResetArchivesRoot()
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	// A restore that stopped part way is sorted out first: it may move the
	// replaced environment back out of its swap folder (审查 N3c).
	for _, entry := range entries {
		if entry.IsDir() && deviceResetIDPattern.MatchString(entry.Name()) {
			s.recoverInterruptedRestore(filepath.Join(root, entry.Name()))
		}
	}
	probe := &archiveProbe{s: s}
	for _, entry := range entries {
		if !entry.IsDir() || !deviceResetIDPattern.MatchString(entry.Name()) {
			continue
		}
		s.recoverStagingArchive(filepath.Join(root, entry.Name()), probe)
	}
}

// missingArchivePieces names, as the archive list does (archiveContents in
// device-reset-restore.mjs), the pieces manifest says dir holds that are not
// there.
func missingArchivePieces(dir string, manifest *deviceResetArchive) []string {
	names := map[string]string{
		"lima-instance":      "虚拟机磁盘",
		"lima-base":          "基础模板",
		"base-version":       "模板标记",
		"base-built-by":      "模板标记",
		"guest-profile.json": "设备配置",
	}
	var missing []string
	for _, piece := range manifest.archivePieces() {
		if *piece.has && !pathExists(filepath.Join(dir, piece.name)) && !slices.Contains(missing, names[piece.name]) {
			missing = append(missing, names[piece.name])
		}
	}
	return missing
}

// archiveInstanceName is the Lima instance an archive's environment runs as.
func (s *Server) archiveInstanceName(manifest *deviceResetArchive) string {
	if manifest.InstanceName != "" {
		return manifest.InstanceName
	}
	return cage.InstanceName(s.profile, s.environmentDir())
}

// limaPiecePlaces maps each archive piece (archivePieces) to where it lives
// while its environment is the current one.
func (s *Server) limaPiecePlaces(instName string) map[string]string {
	limaHome := s.deviceResetLimaHome()
	stateDir := filepath.Join(s.profile, "state")
	return map[string]string{
		"lima-instance":      filepath.Join(limaHome, instName),
		"lima-base":          filepath.Join(limaHome, vmname.Template),
		"base-version":       filepath.Join(stateDir, ".agent-vm-base-version"),
		"base-built-by":      filepath.Join(stateDir, ".agent-vm-base-built-by"),
		"guest-profile.json": filepath.Join(s.profile, guestprofile.Filename),
	}
}

// recoverInterruptedRestore sorts out a Lima restore that stopped part way:
// Cage lite closed or killed between two moves (审查 N3c). The archive being
// restored is staging and names the swap folder that holds the environment
// it replaces (RestoreSwap).
//   - None of the archive's pieces went back yet: the replaced environment's
//     pieces return from the swap folder to their places, as the restore's
//     own undo does. The archive is whole again, and a clearing of sign-ins
//     recorded for its environment alone is dropped.
//   - Some went back: those are recorded in InPlace, so restoring the archive
//     again moves the rest. The swap folder keeps the replaced environment.
//
// Either way the archive stays staging, without RestoreSwap, and
// recoverStagingArchive then makes both folders ready or incomplete by what
// they hold. Nothing is deleted here, and a place already taken is left alone.
func (s *Server) recoverInterruptedRestore(dir string) {
	manifestPath := filepath.Join(dir, "manifest.json")
	data, err := os.ReadFile(manifestPath)
	if err != nil {
		return
	}
	var manifest deviceResetArchive
	if json.Unmarshal(data, &manifest) != nil || manifest.ID != filepath.Base(dir) || manifest.State != archiveStaging ||
		manifest.RestoreSwap == "" || !deviceResetIDPattern.MatchString(manifest.RestoreSwap) || manifest.RestoreSwap == manifest.ID {
		return
	}
	swapDir := filepath.Join(s.deviceResetArchivesRoot(), manifest.RestoreSwap)
	places := s.limaPiecePlaces(s.archiveInstanceName(&manifest))
	var back []string
	for _, piece := range manifest.archivePieces() {
		if *piece.has && !pathExists(filepath.Join(dir, piece.name)) {
			back = append(back, piece.name)
		}
	}
	if len(back) == 0 {
		for _, piece := range (&deviceResetArchive{}).archivePieces() {
			src, place := filepath.Join(swapDir, piece.name), places[piece.name]
			if !pathExists(src) || pathExists(place) {
				continue
			}
			if err := movePath(src, place); err != nil {
				diagnostics.Log("warn", "device-reset", fmt.Sprintf("interrupted restore of %s: %s not put back: %v", manifest.ID, piece.name, err))
			}
		}
		s.dropRestoredGuestWipe(&manifest, swapDir)
	} else {
		inPlace := manifest.inPlace()
		for _, piece := range manifest.archivePieces() {
			if !slices.Contains(back, piece.name) || !pathExists(places[piece.name]) {
				continue
			}
			*piece.has = false
			if !inPlace[piece.name] {
				manifest.InPlace = append(manifest.InPlace, piece.name)
			}
		}
	}
	manifest.RestoreSwap = ""
	if err := writePrivate(manifestPath, manifest); err != nil {
		diagnostics.Log("warn", "device-reset", fmt.Sprintf("interrupted restore of %s not recovered: %v", manifest.ID, err))
		return
	}
	diagnostics.Log("info", "device-reset", fmt.Sprintf("interrupted restore of %s recovered: %d pieces had gone back", manifest.ID, len(back)))
}

// dropRestoredGuestWipe takes back the clearing a restore of manifest
// recorded for its environment (restoreDeviceArchive), when the environment
// in swapDir is back in its place instead and owes none. Without that
// environment's manifest, or with its disk still in swapDir, the record stays.
func (s *Server) dropRestoredGuestWipe(manifest *deviceResetArchive, swapDir string) {
	if !manifest.ClearSignIns || pathExists(filepath.Join(swapDir, "lima-instance")) {
		return
	}
	var swap deviceResetArchive
	data, err := os.ReadFile(filepath.Join(swapDir, "manifest.json"))
	if err != nil || json.Unmarshal(data, &swap) != nil || swap.ClearSignIns {
		return
	}
	if err := s.setGuestWipe(false); err != nil {
		diagnostics.Log("warn", "device-reset", "the replaced environment is back, but its sign-ins will be cleared: "+diagnostics.Redact(err.Error()))
	}
}

// archiveProbe asks the container engine about archived containers, loading
// it once. One that timed out is not asked again: startup waits for these.
type archiveProbe struct {
	s      *Server
	engine archivedContainers
	err    error
	loaded bool
}

// find: checked is false when the engine could not answer.
func (p *archiveProbe) find(id string) (found, checked bool) {
	if !p.loaded {
		p.engine, p.err = p.s.loadArchivedContainers()
		p.loaded = true
	}
	err := p.err
	if err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		found, err = p.engine.HasArchive(ctx, id)
		if err != nil && ctx.Err() != nil {
			p.err = err
		}
		cancel()
	}
	if err != nil {
		diagnostics.Log("warn", "device-reset", fmt.Sprintf("staging archive %s: archived container not checked: %v", id, err))
		return false, false
	}
	return found, true
}

// recoverStagingArchive makes one archive folder left in staging, or without
// a manifest, ready or incomplete by what it holds (recoverDeviceResetArchives).
// Other states are left alone.
func (s *Server) recoverStagingArchive(dir string, probe *archiveProbe) {
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return
	}
	manifestPath := filepath.Join(dir, "manifest.json")
	var manifest deviceResetArchive
	data, err := os.ReadFile(manifestPath)
	switch {
	case err == nil:
		if json.Unmarshal(data, &manifest) != nil || manifest.ID != filepath.Base(dir) || manifest.State != archiveStaging {
			return
		}
	case errors.Is(err, os.ErrNotExist):
		manifest = deviceResetArchive{ID: filepath.Base(dir), CreatedAt: info.ModTime().Unix()}
	default:
		return
	}
	// The engine's answer decides the container, named or not: a rollback
	// or a restore renames the container back before it moves the profile,
	// and a stop in between leaves a manifest that names a container no
	// longer there (审查 N3a, N3b). The folder decides the profile: the
	// rebuild moves it before the container and names both only after.
	// Without the container the archive holds the profile alone, which a
	// restore puts back.
	named := manifest.ContainerArchiveID != ""
	unchecked := false
	if s.mayHoldArchivedContainer(&manifest) {
		found, checked := probe.find(manifest.ID)
		unchecked = !checked
		if checked {
			manifest.RuntimeKind = "container"
			manifest.ContainerArchiveID = ""
			if found {
				manifest.ContainerArchiveID = manifest.ID
			}
			manifest.HasGuestProfile = pathExists(filepath.Join(dir, "guest-profile.json"))
		}
	}
	claimed := manifest.ContainerArchiveID != ""
	exact := true
	holds := manifest.ContainerArchiveID != ""
	for _, piece := range manifest.archivePieces() {
		present := pathExists(filepath.Join(dir, piece.name))
		claimed = claimed || *piece.has
		exact = exact && present == *piece.has
		holds = holds || present
		*piece.has = present
	}
	// A folder the engine could not be asked about is kept even when empty:
	// its old container may still be there, and a delete removes it too.
	if !holds && !unchecked {
		if others, _ := os.ReadDir(dir); len(others) <= 1 {
			_ = os.Remove(manifestPath)
			_ = os.Remove(dir)
			return
		}
	}
	// Without the container's name and without the engine's answer, where
	// the old container is cannot be told: not restored (审查 A1). A named
	// one the engine did not answer about keeps its manifest.
	if unchecked && !named {
		exact = false
	}
	manifest.State = archiveIncomplete
	if claimed && exact {
		manifest.State = archiveReady
	}
	manifest.Bytes = s.measureDirBytes(dir)
	if err := writePrivate(manifestPath, manifest); err != nil {
		diagnostics.Log("warn", "device-reset", fmt.Sprintf("staging archive %s not recovered: %v", manifest.ID, err))
		return
	}
	diagnostics.Log("info", "device-reset", fmt.Sprintf("staging archive %s recovered as %s", manifest.ID, manifest.State))
}

func (s *Server) measureDirBytes(dir string) int64 {
	if s.deviceReset.archiveDirSize != nil {
		return s.deviceReset.archiveDirSize(dir)
	}
	var total int64
	_ = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if info, e := d.Info(); e == nil {
			total += cage.HostBytes(path, info)
		}
		return nil
	})
	return total
}

func (s *Server) deviceResetStatusHandler(w http.ResponseWriter, r *http.Request) {
	if !s.hasTrustedView(r) {
		http.Error(w, "请在已信任的 Cage lite 窗口管理环境换机", http.StatusForbidden)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	status := deviceResetStatus{
		Supported:       !s.clientOnly,
		HostOS:          runtime.GOOS,
		Container:       containerenv.Configured(s.profile),
		Targets:         defaultDeviceResetTargets(),
		Protected:       protectedDeviceResetItems(),
		Archives:        s.listDeviceResetArchives(),
		RecoveryBatches: []deviceResetBatch{},
		LastResult:      s.loadLastDeviceResetResult(),
		AudioModels:     guestprofile.AudioModels(),
	}
	if s.clientOnly {
		status.UnsupportedReason = "远程客户端暂不支持直接重置宿主虚拟机，请在虚拟机所在电脑上操作。"
		jsonReply(w, status)
		return
	}

	s.mu.Lock()
	ready := s.ready && !s.closing
	s.mu.Unlock()
	status.Ready = ready
	status.VMRunning = ready || s.vmRunning()

	profile, err := guestprofile.Load(s.profile)
	if err != nil {
		requestError(w, err)
		return
	}
	status.LegacyProfile = profile == nil

	runtimeKind, id, _ := s.detectRuntimeAndIdentity(ctx)
	status.RuntimeKind = runtimeKind

	var guestHostname, guestMidPrefix, guestCPUName string
	if ready {
		if data, inspectErr := s.runGuestDeviceReset(ctx, map[string]any{"action": "inspect"}); inspectErr == nil {
			var inspected guestResetInspectResponse
			if json.Unmarshal(data, &inspected) == nil && inspected.Version == 1 {
				guestHostname = inspected.Hostname
				guestMidPrefix = inspected.MachineIDPrefix
				guestCPUName = inspected.CPUName
				if len(inspected.Items) > 0 {
					status.Targets = inspected.Items
				}
				if inspected.Batches != nil {
					status.RecoveryBatches = inspected.Batches
				}
			}
		}
	}
	status.Current = buildDeviceSummary(profile, id, runtimeKind, guestHostname, guestMidPrefix)
	status.Current.CPUName = guestCPUName
	jsonReply(w, status)
}

func (s *Server) deviceResetPreviewHandler(w http.ResponseWriter, r *http.Request) {
	if !s.hasTrustedView(r) {
		http.Error(w, "请在已信任的 Cage lite 窗口预览新机配置", http.StatusForbidden)
		return
	}
	var options guestprofile.Options
	if !readJSON(w, r, &options) {
		return
	}
	if err := options.ValidatePlatform("linux"); err != nil {
		requestError(w, err)
		return
	}
	if options.GPUBackend == "virgl" && (runtime.GOOS != "linux" || containerenv.Configured(s.profile)) {
		requestError(w, errors.New("VirGL 目前仅支持 Linux 主机上的 QEMU 环境"))
		return
	}
	p, err := guestprofile.New(options)
	if err != nil {
		requestError(w, err)
		return
	}
	jsonReply(w, p.Options)
}

func (s *Server) deviceResetExecuteHandler(w http.ResponseWriter, r *http.Request) {
	if !s.hasTrustedView(r) {
		http.Error(w, "请在已信任的 Cage lite 窗口执行环境换机", http.StatusForbidden)
		return
	}
	if s.clientOnly {
		http.Error(w, "请在虚拟机所在电脑上执行换机操作", http.StatusConflict)
		return
	}
	var input struct {
		Mode                string                `json:"mode"`
		Items               []string              `json:"items"`
		Irreversible        bool                  `json:"irreversible"`
		ConfirmIrreversible bool                  `json:"confirm_irreversible"`
		CustomProfile       *guestprofile.Options `json:"custom_profile,omitempty"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&input) != nil || decoder.Decode(new(any)) != io.EOF {
		http.Error(w, "换机请求参数无效", http.StatusBadRequest)
		return
	}
	if input.Mode != "quick" && input.Mode != "rebuild" {
		http.Error(w, "换机模式无效，请选择快速换机或彻底换新机", http.StatusBadRequest)
		return
	}
	if input.Irreversible && !input.ConfirmIrreversible {
		http.Error(w, "勾选彻底清理（不可恢复）后必须明确二次确认", http.StatusBadRequest)
		return
	}
	seen := make(map[string]bool)
	cleanedItems := make([]string, 0, len(input.Items))
	for _, id := range input.Items {
		if !validDeviceResetTarget(id) || seen[id] {
			http.Error(w, "清理目标选择无效", http.StatusBadRequest)
			return
		}
		seen[id] = true
		cleanedItems = append(cleanedItems, id)
	}
	var customOpts guestprofile.Options
	if input.Mode == "rebuild" && input.CustomProfile != nil {
		customOpts = *input.CustomProfile
		if err := customOpts.Validate(); err != nil {
			requestError(w, err)
			return
		}
		if err := customOpts.ValidatePlatform("linux"); err != nil {
			requestError(w, err)
			return
		}
		if customOpts.GPUBackend == "virgl" && (runtime.GOOS != "linux" || containerenv.Configured(s.profile)) {
			requestError(w, errors.New("VirGL 目前仅支持 Linux 主机上的 QEMU 环境"))
			return
		}
	}
	if input.Mode == "quick" {
		s.mu.Lock()
		ready := s.ready && !s.closing
		s.mu.Unlock()
		if !ready {
			http.Error(w, "快速换机需要当前环境处于运行就绪状态；请先启动环境，或改用「彻底换新机」", http.StatusConflict)
			return
		}
	}

	s.launch(w, "device-reset", func() error {
		if input.Mode == "quick" {
			return s.executeQuickDeviceReset(cleanedItems, input.Irreversible)
		}
		return s.executeRebuildDeviceReset(customOpts, input.Irreversible)
	})
}

func (s *Server) executeQuickDeviceReset(items []string, irreversible bool) error {
	return s.switchDeviceInPlace(items, irreversible, nil)
}

// switchDeviceInPlace gives the environment another identity and keeps its
// disk: a random one, the quick switch, or with imported the one of a
// migration package (importDevice).
func (s *Server) switchDeviceInPlace(items []string, irreversible bool, imported *importedDevice) error {
	ctx := s.operationContext()
	mode := "quick"
	if imported != nil {
		mode = "import"
	}
	say := func(quick, importing string) {
		if imported != nil {
			quick = importing
		}
		s.setMessage(quick)
	}
	say("正在读取当前环境身份并生成新硬件与系统指纹…", "正在读取当前环境身份…")

	oldProfile, err := guestprofile.Load(s.profile)
	if err != nil {
		return err
	}
	runtimeKind, oldIdentity, err := s.detectRuntimeAndIdentity(ctx)
	switch {
	case err != nil && runtimeKind != "container":
		// A virtual machine's identity is rewritten in its instance, and set
		// back from it when a later step fails: without it nothing starts.
		return usererror.Fail("快速换机", "原因是无法读取环境的虚拟机身份", "导出诊断包后重试", err, usererror.ToolDiagnostics, usererror.ToolLog)
	case err != nil:
		// A container's identity is set in the guest only; the old one serves
		// the summary alone, which then lacks its old values.
		diagnostics.Log("warn", "device-reset", "container identity not read: "+usererror.Causes(err))
		oldIdentity = nil
	}

	var beforeHostname, beforeMidPrefix string
	if data, inspectErr := s.runGuestDeviceReset(ctx, map[string]any{"action": "inspect"}); inspectErr == nil {
		var inspected guestResetInspectResponse
		if json.Unmarshal(data, &inspected) == nil && inspected.Version == 1 {
			beforeHostname = inspected.Hostname
			beforeMidPrefix = inspected.MachineIDPrefix
		}
	}
	beforeSummary := buildDeviceSummary(oldProfile, oldIdentity, runtimeKind, beforeHostname, beforeMidPrefix)

	nextIdentity, err := guestidentity.New()
	if err != nil {
		return fmt.Errorf("生成新机器身份失败：%w", err)
	}
	nextProfile, err := guestprofile.RotateInPlace(oldProfile, guestprofile.Options{})
	if err != nil {
		return fmt.Errorf("生成新设备配置失败：%w", err)
	}
	if nextProfile != nil {
		nextIdentity.Hostname = nextProfile.Hostname
	}
	machineID := nextIdentity.MachineID()
	if imported != nil {
		nextIdentity, nextProfile, machineID = &imported.hardware, imported.profile, imported.machineID
	}

	say("正在环境内停止客户端、轮换系统标识并清理所选数据…", "正在更新环境内的系统标识…")
	guestReq := map[string]any{
		"action":       "reset",
		"items":        items,
		"irreversible": false, // Retain the batch until restart and verification have succeeded.
		"rotate_os":    true,
		"rotate_ssh":   runtimeKind != "container",
		"hostname":     nextIdentity.Hostname,
		"machine_id":   machineID,
	}
	if oldIdentity != nil && oldIdentity.MACAddress != "" && runtimeKind != "container" {
		guestReq["old_mac"] = oldIdentity.MACAddress
		guestReq["new_mac"] = nextIdentity.MACAddress
	}
	if oldProfile != nil && oldProfile.ExtensionSuffix != "" {
		guestReq["old_extension_suffix"] = oldProfile.ExtensionSuffix
	}
	if imported != nil {
		// The package names neither: the keys and the control extension stay.
		guestReq["rotate_ssh"] = false
		delete(guestReq, "old_extension_suffix")
		if err := s.recordDeviceImport(beforeSummary); err != nil {
			return err
		}
	}
	release := s.holdClaudeData(ctx)
	rawOutcome, err := s.runGuestDeviceReset(ctx, guestReq)
	release()
	if err != nil {
		// The guest may have moved data already: its services stay stopped
		// until a restart, and the batch shows what it moved.
		return usererror.Fail("快速换机", "原因是环境内重置未完成", "重启环境后核对恢复批次", err, usererror.ToolRestart, usererror.ToolLog)
	}
	var outcome guestResetActionResponse
	if json.Unmarshal(rawOutcome, &outcome) != nil || outcome.Irreversible || (outcome.Status != "ok" && outcome.Status != "partial") ||
		(outcome.BatchID != "" && (len(outcome.BatchID) != 32 || !deviceResetIDPattern.MatchString(outcome.BatchID))) ||
		imported != nil && (outcome.Status != "ok" || !outcome.OSRotated || outcome.BatchID != "") {
		return usererror.Fail("快速换机", "原因是环境内重置返回了无效结果", "重启环境后核对恢复批次", nil, usererror.ToolRestart, usererror.ToolLog)
	}
	if outcome.BatchID == "" {
		for _, item := range outcome.Outcomes {
			if item.Status == "cleaned" {
				return usererror.Fail("快速换机", "原因是资料已移动但没有收到恢复批次编号", "重启环境后核对恢复批次", nil, usererror.ToolRestart, usererror.ToolLog)
			}
		}
	}
	// Each stage is recorded before it runs, so an interrupted reset is shown
	// as unfinished at that stage, never as completed.
	result := &deviceResetResult{
		Mode: mode, Incomplete: true, Stage: "停止环境",
		BatchID: outcome.BatchID, Before: beforeSummary, OSRotated: outcome.OSRotated,
		CleanedItems: []string{}, SkippedItems: []string{}, Excluded: imported.excluded(runtimeKind),
	}
	for _, o := range outcome.Outcomes {
		if o.Status == "cleaned" {
			result.CleanedItems = append(result.CleanedItems, o.ID)
		} else if o.Status == "error" {
			result.SkippedItems = append(result.SkippedItems, o.ID)
		}
	}
	if slices.Contains(result.CleanedItems, "claude_code") || slices.Contains(result.CleanedItems, "claude_desktop") {
		s.importsGone()
	}
	if result.BatchID != "" {
		result.BatchState = "retained"
	}
	if outcome.Status == "partial" || len(result.SkippedItems) > 0 {
		// Data left behind would follow the new identity: stop before rotating.
		// The guest keeps its system identity then (os_rotated false).
		result.Stage = "清理所选资料"
		if err := s.saveLastDeviceResetResult(result); err != nil {
			return fmt.Errorf("保存换机结果失败：%w", err)
		}
		if outcome.OSRotated {
			diagnostics.Log("warn", "device-reset", "the guest rotated its system identity although the cleanup was partial")
		}
		return s.restartAfterPartialReset(ctx)
	}
	if err := s.saveLastDeviceResetResult(result); err != nil {
		if result.BatchID != "" {
			return fmt.Errorf("无法记录已保留的恢复批次 %s：%w", result.BatchID, err)
		}
		return fmt.Errorf("保存换机结果失败：%w", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	s.setMessage("正在停止环境以应用新硬件身份…")
	if err := s.hookStopEnv(ctx); err != nil {
		return quickResetFailure(err, "原因是停止环境失败", "重启环境后重试快速换机", usererror.ToolRestart, usererror.ToolLog)
	}

	vzReset := false
	smbiosRotated := false
	if runtimeKind != "container" {
		result.Stage = "写入硬件身份"
		s.saveLastDeviceResetResult(result)
		instName := cage.InstanceName(s.profile, s.environmentDir())
		var rotErr error
		_, vzReset, rotErr = s.hookRotateLima(ctx, instName, nextIdentity)
		if rotErr != nil && imported != nil {
			return usererror.Fail(deviceImportAction, "原因是写入硬件身份失败", "启动环境后，用同一个环境包重试", rotErr, usererror.ToolStart, usererror.ToolLog)
		}
		if rotErr != nil {
			return fmt.Errorf("写入新虚拟机硬件身份失败：%w", rotErr)
		}
		smbiosRotated = runtimeKind == "qemu" && nextIdentity.SystemSerial != ""
	}
	result.VZIdentifierReset = vzReset
	result.SMBIOSRotated = smbiosRotated
	if nextProfile != nil {
		result.Stage = "保存设备配置"
		s.saveLastDeviceResetResult(result)
		if err := guestprofile.Replace(s.profile, nextProfile); err != nil {
			return s.quickProfileNotSaved(ctx, runtimeKind, oldIdentity, err)
		}
	}

	result.Stage = "重新启动环境"
	result.After = buildDeviceSummary(nextProfile, nextIdentity, runtimeKind, nextIdentity.Hostname, prefixOf(machineID, 8))
	s.saveLastDeviceResetResult(result)
	say("正在以全新身份重新启动环境…", "正在以包内的设备信息重新启动环境…")
	if err := s.hookStartEnv(false); err != nil {
		return quickResetFailure(err, "原因是环境重新启动后的验证未通过", "启动环境后核对恢复批次", usererror.ToolStart, usererror.ToolLog)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if imported != nil {
		result.Stage = "核对设备信息"
		s.saveLastDeviceResetResult(result)
		s.setMessage("正在核对设备信息…")
		if err := s.verifyImportedDevice(ctx, imported); err != nil {
			return err
		}
	}
	if irreversible && result.BatchID != "" {
		// A lost reply cannot certify whether the guest completed deletion.
		// Keep the reference until the guest acknowledges this exact batch.
		result.Stage = "删除恢复批次"
		result.BatchState = "cleanup_unconfirmed"
		if err := s.saveLastDeviceResetResult(result); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			result.BatchState = "retained"
			return errors.Join(err, s.saveLastDeviceResetResult(result))
		}
		data, err := s.runGuestDeviceReset(ctx, map[string]any{"action": "delete_batch", "batch": result.BatchID})
		if err != nil {
			return fmt.Errorf("恢复批次 %s 的删除结果未确认：%w", result.BatchID, err)
		}
		var deleted guestResetActionResponse
		if json.Unmarshal(data, &deleted) != nil || deleted.Status != "ok" || deleted.BatchID != result.BatchID {
			return fmt.Errorf("恢复批次 %s 的删除结果未确认", result.BatchID)
		}
		result.BatchState = "deleted"
		result.BatchID = ""
		result.Irreversible = true
	}

	result.CompletedAt = time.Now().Unix()
	result.Incomplete = false
	result.Stage = ""
	if err := s.saveLastDeviceResetResult(result); err != nil {
		return fmt.Errorf("保存换机结果失败：%w", err)
	}
	diagnostics.Log("info", "device-reset", fmt.Sprintf("quick reset completed mode=%s runtime=%s irreversible=%v", mode, runtimeKind, irreversible))
	return nil
}

// quickResetFailure is a quick switch's failure at a step that has its own:
// a stop or a start already says what failed (the network check included),
// anything else gets reason and next.
func quickResetFailure(err error, reason, next string, tools ...string) error {
	if _, ok := usererror.AsFailure(err); ok {
		return err
	}
	return usererror.Fail("快速换机", reason, next, err, tools...)
}

// quickProfileNotSaved ends a quick switch whose new device profile could not
// be saved: the hardware identity written before goes back to the old one,
// which the profile still matches. A cancel does not stop that, and a
// failed rollback is reported, not dropped (审查 A3).
func (s *Server) quickProfileNotSaved(ctx context.Context, runtimeKind string, oldIdentity *guestidentity.Identity, err error) error {
	// The failure names no step: the log keeps which one and Windows' own
	// error, for the next time it happens (cage-13, 12-03).
	diagnostics.Log("error", "device-reset", fmt.Sprintf("profile not saved: %v", err))
	if runtimeKind != "container" && oldIdentity != nil {
		rollbackCtx, cancel := rollbackContext(ctx, time.Minute)
		_, _, rollbackErr := s.hookRotateLima(rollbackCtx, cage.InstanceName(s.profile, s.environmentDir()), oldIdentity)
		cancel()
		if rollbackErr != nil {
			diagnostics.Log("error", "device-reset", fmt.Sprintf("hardware identity not rolled back after the profile was not saved: %v", rollbackErr))
			return usererror.Fail("快速换机", "原因是保存新设备配置失败，硬件身份也未能改回", "导出诊断包后重试快速换机", errors.Join(err, rollbackErr), usererror.ToolDiagnostics, usererror.ToolLog)
		}
	}
	return usererror.Fail("快速换机", "原因是保存新设备配置失败", "启动环境后重试快速换机", err, usererror.ToolStart, usererror.ToolLog)
}

// restartAfterPartialReset ends a quick switch that left selected data
// behind. The guest stopped the browser, Desktop and editor services and
// released the account folders' mounts for the cleanup; they start again as
// after a batch restore (restartAfterRestore), or the environment stays
// without them (审查 A2). The environment keeps running: only its services
// start, inside this job.
func (s *Server) restartAfterPartialReset(ctx context.Context) error {
	partial := usererror.Fail("快速换机", "原因是部分所选资料未清理", "检查未清理项目后重试快速换机", nil, usererror.ToolLog, usererror.ToolDiagnostics).WithLevel(usererror.LevelWarn)
	if ctx.Err() != nil {
		// Stopped or signed out meanwhile: nothing is left to start.
		return partial
	}
	defer func() { go s.afterClaudeDataRestore() }()
	s.connectingBrowser()
	err := s.prepareEnvironment()
	if err == nil {
		err = s.hookStartEnv(true)
	}
	var network networkCheckError
	switch {
	case err == nil:
		return partial
	case errors.As(err, &network):
		return usererror.Fail("快速换机", "原因是部分所选资料未清理，且联网检查未通过", "检查未清理项目和网络设置后重试快速换机", err, usererror.ToolRecheck, usererror.ToolLog).WithLevel(usererror.LevelWarn)
	}
	return usererror.Fail("快速换机", "原因是部分所选资料未清理，且浏览器与共享文件未能重新启动", "重启环境后检查未清理项目", err, usererror.ToolRestart, usererror.ToolLog)
}

func randomArchiveID() (string, error) {
	var b [8]byte
	if _, err := io.ReadFull(rand.Reader, b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// renameForDeviceReset is replaced in tests to simulate moves across volumes.
var renameForDeviceReset = os.Rename

// errNotSameDevice is Windows ERROR_NOT_SAME_DEVICE, returned by MoveFileEx
// when the target is on another volume.
const errNotSameDevice = syscall.Errno(17)

func isCrossDeviceError(err error) bool {
	if errors.Is(err, syscall.EXDEV) {
		return true
	}
	return runtime.GOOS == "windows" && errors.Is(err, errNotSameDevice)
}

// movePath renames src to dst. guest-profile.json lives in the config
// directory while archives live under state, which storage migration may turn
// into a symlink or junction to another volume. A regular file that cannot be
// renamed across volumes is copied, synced and then removed from its source.
// The copy is restricted to the current user because a new file on Windows
// inherits its owner and access from the target directory, not from src.
func movePath(src, dst string) error {
	err := renameForDeviceReset(src, dst)
	if err == nil || !isCrossDeviceError(err) {
		return err
	}
	info, statErr := os.Lstat(src)
	if statErr != nil || !info.Mode().IsRegular() {
		return err
	}
	if err := copyPrivateFileSynced(src, dst); err != nil {
		_ = os.Remove(dst)
		return err
	}
	if err := os.Remove(src); err != nil {
		// Keep exactly one copy so callers can treat the move as not done.
		_ = os.Remove(dst)
		return err
	}
	return nil
}

func copyPrivateFileSynced(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	if err := host.ProtectFile(dst); err != nil {
		_ = out.Close()
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func moveIfExists(src, dst string) (bool, error) {
	if _, err := os.Lstat(src); os.IsNotExist(err) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	if err := movePath(src, dst); err != nil {
		return false, err
	}
	return true, nil
}

func (s *Server) executeRebuildDeviceReset(customOpts guestprofile.Options, irreversible bool) error {
	ctx := s.operationContext()
	s.setMessage("正在准备新机配置与安全归档…")

	oldProfile, err := guestprofile.Load(s.profile)
	if err != nil {
		return err
	}
	runtimeKind, oldIdentity, _ := s.detectRuntimeAndIdentity(ctx)
	beforeSummary := buildDeviceSummary(oldProfile, oldIdentity, runtimeKind, "", "")

	nextProfile, err := guestprofile.New(customOpts)
	if err != nil {
		return fmt.Errorf("生成新机配置失败：%w", err)
	}
	archiveID, err := randomArchiveID()
	if err != nil {
		return err
	}

	s.setMessage("正在停止当前环境…")
	if err := s.hookStopEnv(ctx); err != nil {
		return fmt.Errorf("停止当前环境失败，原环境未改动：%w", err)
	}
	if err := s.awaitTemplate(ctx); err != nil {
		return err
	}

	archivesRoot := s.deviceResetArchivesRoot()
	if err := host.EnsurePrivateDir(archivesRoot); err != nil {
		return err
	}
	archiveDir := filepath.Join(archivesRoot, archiveID)
	if err := host.EnsurePrivateDir(archiveDir); err != nil {
		return err
	}

	manifest := deviceResetArchive{
		ID:               archiveID,
		State:            archiveStaging,
		CreatedAt:        time.Now().Unix(),
		RuntimeKind:      runtimeKind,
		PreviousHostname: beforeSummary.Hostname,
		PreviousUsername: beforeSummary.Username,
		PreviousProfile:  oldProfile,
		ClearSignIns:     s.guestWipeOwed(),
	}
	if manifest.ClearSignIns {
		// On record before anything moves: a rebuild cut short leaves an
		// archive that still says so.
		if err := writePrivate(filepath.Join(archiveDir, "manifest.json"), manifest); err != nil {
			_ = os.RemoveAll(archiveDir)
			return fmt.Errorf("写入旧环境归档的记录失败，原环境未改动：%w", err)
		}
	}

	if runtimeKind == "container" {
		env, err := containerenv.Load(s.profile)
		if err != nil {
			_ = os.RemoveAll(archiveDir)
			return err
		}
		return s.executeContainerRebuild(ctx, env, nextProfile, beforeSummary, archiveDir, manifest, irreversible)
	}
	return s.executeLimaRebuild(ctx, nextProfile, beforeSummary, archiveDir, manifest, irreversible)
}

func (s *Server) executeLimaRebuild(ctx context.Context, nextProfile *guestprofile.Profile, beforeSummary deviceResetSummary, archiveDir string, manifest deviceResetArchive, irreversible bool) error {
	limaHome := s.deviceResetLimaHome()
	instName := cage.InstanceName(s.profile, s.environmentDir())
	manifest.InstanceName = instName
	stateDir := filepath.Join(s.profile, "state")

	instSrc := filepath.Join(limaHome, instName)
	baseSrc := filepath.Join(limaHome, vmname.Template)
	baseVerSrc := filepath.Join(stateDir, ".agent-vm-base-version")
	baseBuiltSrc := filepath.Join(stateDir, ".agent-vm-base-built-by")
	profileSrc := filepath.Join(s.profile, guestprofile.Filename)

	instDst := filepath.Join(archiveDir, "lima-instance")
	baseDst := filepath.Join(archiveDir, "lima-base")
	baseVerDst := filepath.Join(archiveDir, "base-version")
	baseBuiltDst := filepath.Join(archiveDir, "base-built-by")
	profileDst := filepath.Join(archiveDir, "guest-profile.json")

	// existed records what was really present before any change. Rollback only
	// deletes a source path it replaced or that did not exist before; a path
	// whose archive move failed is still the user's original and must stay.
	exists := func(path string) bool {
		_, err := os.Lstat(path)
		return err == nil
	}
	hadInst, hadBase, hadVer, hadBuilt, hadProf := exists(instSrc), exists(baseSrc), exists(baseVerSrc), exists(baseBuiltSrc), exists(profileSrc)
	had := map[string]bool{"lima-instance": hadInst, "lima-base": hadBase, "base-version": hadVer, "base-built-by": hadBuilt, "guest-profile.json": hadProf}
	var restoreErr error
	restoreOne := func(moved bool, dst, src string) bool {
		if !moved {
			return true
		}
		err := movePath(dst, src)
		restoreErr = errors.Join(restoreErr, err)
		return err == nil
	}
	rollback := func(cause error) error {
		s.setMessage("新机构建未完成，正在自动回滚原环境…")
		stopCtx, cancel := rollbackContext(ctx, rollbackStopTimeout)
		defer cancel()
		if err := s.hookStopEnv(stopCtx); err != nil {
			return s.rebuildArchiveKept(archiveDir, &manifest, had, cause, err,
				"原因是回滚时未能停止新环境，旧环境保留在归档 "+manifest.ID, "停止环境后在「旧环境归档与恢复」中回滚到此旧机", usererror.ToolStop, usererror.ToolLog)
		}
		if err := s.oweRolledBackWipe(&manifest); err != nil {
			return s.rebuildArchiveKept(archiveDir, &manifest, had, cause, err,
				"原因是回滚时未能记录待清除的登录，旧环境保留在归档 "+manifest.ID, "确认 Cage lite 配置目录可以读写，再在「旧环境归档与恢复」中回滚到此旧机", usererror.ToolLog, usererror.ToolDiagnostics)
		}
		removeNew := func(had, moved bool, path string, remove func(string) error) {
			if !had || moved {
				_ = remove(path)
			}
		}
		removeNew(hadInst, manifest.HasInstance, instSrc, host.RemoveAllWritable)
		removeNew(hadBase, manifest.HasBaseTemplate, baseSrc, host.RemoveAllWritable)
		_ = host.RemoveAllWritable(filepath.Join(limaHome, "base-building"))
		removeNew(hadVer, manifest.HasBaseVersion, baseVerSrc, os.Remove)
		removeNew(hadBuilt, manifest.HasBaseBuiltBy, baseBuiltSrc, os.Remove)
		removeNew(hadProf, manifest.HasGuestProfile, profileSrc, os.Remove)
		ok := restoreOne(manifest.HasInstance, instDst, instSrc)
		ok = restoreOne(manifest.HasBaseTemplate, baseDst, baseSrc) && ok
		ok = restoreOne(manifest.HasBaseVersion, baseVerDst, baseVerSrc) && ok
		ok = restoreOne(manifest.HasBaseBuiltBy, baseBuiltDst, baseBuiltSrc) && ok
		ok = restoreOne(manifest.HasGuestProfile, profileDst, profileSrc) && ok
		if !ok {
			// Never delete the archive when any piece could not be put back.
			return s.rebuildArchiveKept(archiveDir, &manifest, had, cause, restoreErr,
				"原因是回滚时有旧环境文件未能放回，旧环境保留在归档 "+manifest.ID, "在「旧环境归档与恢复」中回滚到此旧机", usererror.ToolLog, usererror.ToolDiagnostics)
		}
		_ = host.RemoveAllWritable(archiveDir)
		return fmt.Errorf("已回滚到原有环境：%w", cause)
	}

	var err error
	if manifest.HasInstance, err = moveIfExists(instSrc, instDst); err != nil {
		return rollback(fmt.Errorf("归档旧工作实例失败：%w", err))
	}
	if manifest.HasBaseTemplate, err = moveIfExists(baseSrc, baseDst); err != nil {
		return rollback(fmt.Errorf("归档旧基础模板失败：%w", err))
	}
	if manifest.HasBaseVersion, err = moveIfExists(baseVerSrc, baseVerDst); err != nil {
		return rollback(fmt.Errorf("归档模板版本标记失败：%w", err))
	}
	if manifest.HasBaseBuiltBy, err = moveIfExists(baseBuiltSrc, baseBuiltDst); err != nil {
		return rollback(fmt.Errorf("归档模板构建标记失败：%w", err))
	}
	if manifest.HasGuestProfile, err = moveIfExists(profileSrc, profileDst); err != nil {
		return rollback(fmt.Errorf("归档旧环境配置失败：%w", err))
	}
	if err := writePrivate(filepath.Join(archiveDir, "manifest.json"), manifest); err != nil {
		return rollback(err)
	}

	if err := guestprofile.Replace(s.profile, nextProfile); err != nil {
		return rollback(fmt.Errorf("写入新机配置失败：%w", err))
	}

	s.setMessage("正在从本地缓存镜像重建全新环境，可能需要数分钟…")
	if startErr := s.hookStartEnv(false); startErr != nil {
		return rollback(fmt.Errorf("重建新机失败：%w", startErr))
	}
	if err := ctx.Err(); err != nil {
		return rollback(err)
	}

	s.importsGone()
	newRuntime, newIdentity, _ := s.detectRuntimeAndIdentity(ctx)
	finalArchiveID := manifest.ID
	var cleanupErr error
	if irreversible {
		s.setMessage("新机已验证就绪，正在彻底清理旧环境归档…")
		cleanupErr = removeDeviceArchive(archiveDir, manifest, nil)
		if cleanupErr == nil {
			finalArchiveID = ""
		}
	} else {
		manifest.State = archiveReady
		manifest.Bytes = s.measureDirBytes(archiveDir)
		if err := writePrivate(filepath.Join(archiveDir, "manifest.json"), manifest); err != nil {
			return rollback(err)
		}
	}

	afterSummary := buildDeviceSummary(nextProfile, newIdentity, newRuntime, nextProfile.Hostname, "")
	allIDs := make([]string, 0, len(defaultDeviceResetTargets()))
	for _, t := range defaultDeviceResetTargets() {
		allIDs = append(allIDs, t.ID)
	}
	recordErr := s.saveLastDeviceResetResult(&deviceResetResult{
		Mode:              "rebuild",
		CompletedAt:       time.Now().Unix(),
		Irreversible:      irreversible,
		ArchiveID:         finalArchiveID,
		Before:            beforeSummary,
		After:             afterSummary,
		CleanedItems:      allIDs,
		VZIdentifierReset: newRuntime == "vz",
		SMBIOSRotated:     newRuntime == "qemu",
		OSRotated:         true,
	})
	if cleanupErr == nil && recordErr == nil {
		diagnostics.Log("info", "device-reset", fmt.Sprintf("rebuild completed runtime=%s irreversible=%v archive=%s", newRuntime, irreversible, finalArchiveID))
	}
	return errors.Join(cleanupErr, recordErr)
}

// oweRolledBackWipe records that the old environment a rollback puts back
// still has sign-ins to clear, if it had: the new one's start may have cleared
// its own and closed the record.
func (s *Server) oweRolledBackWipe(manifest *deviceResetArchive) error {
	if !manifest.ClearSignIns {
		return nil
	}
	return s.setGuestWipe(true)
}

type rebuildContainer interface {
	ArchiveCurrent(context.Context, string) (string, error)
	PrepareFresh(context.Context, *guestprofile.Profile, *guestidentity.Identity, io.Writer) error
	RestoreArchive(context.Context, string) error
	DeleteArchive(context.Context, string) error
}

func (s *Server) executeContainerRebuild(ctx context.Context, env rebuildContainer, nextProfile *guestprofile.Profile, beforeSummary deviceResetSummary, archiveDir string, manifest deviceResetArchive, irreversible bool) error {
	profileSrc := filepath.Join(s.profile, guestprofile.Filename)
	profileDst := filepath.Join(archiveDir, "guest-profile.json")
	archivedContainer := false
	hadProfile := pathExists(profileSrc)
	had := map[string]bool{"guest-profile.json": hadProfile}

	rollback := func(cause error) error {
		s.setMessage("新容器重建未完成，正在自动回滚原容器…")
		stopCtx, cancelStop := rollbackContext(ctx, rollbackStopTimeout)
		defer cancelStop()
		stopErr := s.hookStopEnv(stopCtx)
		if archivedContainer {
			// The archive keeps the old container until it is renamed back.
			manifest.ContainerArchiveID = manifest.ID
			if stopErr != nil {
				return s.rebuildArchiveKept(archiveDir, &manifest, had, cause, stopErr,
					"原因是回滚时未能停止新环境，旧环境保留在归档 "+manifest.ID, "停止环境后在「旧环境归档与恢复」中回滚到此旧机", usererror.ToolStop, usererror.ToolLog)
			}
			if err := s.oweRolledBackWipe(&manifest); err != nil {
				return s.rebuildArchiveKept(archiveDir, &manifest, had, cause, err,
					"原因是回滚时未能记录待清除的登录，旧环境保留在归档 "+manifest.ID, "确认 Cage lite 配置目录可以读写，再在「旧环境归档与恢复」中回滚到此旧机", usererror.ToolLog, usererror.ToolDiagnostics)
			}
			recoveryCtx, cancel := rollbackContext(ctx, 2*time.Minute)
			defer cancel()
			if err := env.RestoreArchive(recoveryCtx, manifest.ID); err != nil {
				return s.rebuildArchiveKept(archiveDir, &manifest, had, cause, err,
					"原因是回滚时未能恢复旧容器，旧环境保留在归档 "+manifest.ID, "在「旧环境归档与恢复」中回滚到此旧机", usererror.ToolLog, usererror.ToolDiagnostics)
			}
			archivedContainer = false
		} else if stopErr != nil {
			// Without a container archive no new container was made: the old
			// one is still the current, stopped before the rebuild began, and
			// only its profile has to go back.
			diagnostics.Log("warn", "device-reset", "stop during a container rollback: "+stopErr.Error())
		}
		manifest.ContainerArchiveID = ""
		if manifest.HasGuestProfile {
			if err := movePath(profileDst, profileSrc); err != nil {
				// Keep the archive directory when anything could not be put back.
				return s.rebuildArchiveKept(archiveDir, &manifest, had, cause, err,
					"原因是回滚时有旧环境文件未能放回，旧环境保留在归档 "+manifest.ID, "在「旧环境归档与恢复」中回滚到此旧机", usererror.ToolLog, usererror.ToolDiagnostics)
			}
		} else if !hadProfile {
			_ = os.Remove(profileSrc)
		}
		_ = os.RemoveAll(archiveDir)
		return fmt.Errorf("已回滚到原有环境：%w", cause)
	}

	var err error
	if manifest.HasGuestProfile, err = moveIfExists(profileSrc, profileDst); err != nil {
		return rollback(err)
	}
	if _, err := env.ArchiveCurrent(ctx, manifest.ID); err != nil {
		return rollback(err)
	}
	archivedContainer = true
	manifest.ContainerArchiveID = manifest.ID
	if err := writePrivate(filepath.Join(archiveDir, "manifest.json"), manifest); err != nil {
		return rollback(err)
	}

	nextIdentity, err := guestidentity.New()
	if err != nil {
		return rollback(err)
	}
	nextIdentity.Hostname = nextProfile.Hostname
	s.setMessage("正在基于固定基础镜像创建全新容器环境…")
	if err := env.PrepareFresh(ctx, nextProfile, nextIdentity, nil); err != nil {
		return rollback(fmt.Errorf("创建新容器失败：%w", err))
	}
	if startErr := s.hookStartEnv(false); startErr != nil {
		return rollback(fmt.Errorf("启动新容器失败：%w", startErr))
	}
	if err := ctx.Err(); err != nil {
		return rollback(err)
	}

	s.importsGone()
	finalArchiveID := manifest.ID
	var cleanupErr error
	if irreversible {
		cleanupErr = removeDeviceArchive(archiveDir, manifest, func() error { return env.DeleteArchive(ctx, manifest.ID) })
		if cleanupErr == nil {
			finalArchiveID = ""
		}
	} else {
		manifest.State = archiveReady
		if err := writePrivate(filepath.Join(archiveDir, "manifest.json"), manifest); err != nil {
			return rollback(err)
		}
	}

	afterSummary := buildDeviceSummary(nextProfile, nextIdentity, "container", nextProfile.Hostname, prefixOf(nextIdentity.MachineID(), 8))
	allIDs := make([]string, 0, len(defaultDeviceResetTargets()))
	for _, t := range defaultDeviceResetTargets() {
		allIDs = append(allIDs, t.ID)
	}
	recordErr := s.saveLastDeviceResetResult(&deviceResetResult{
		Mode:         "rebuild",
		CompletedAt:  time.Now().Unix(),
		Irreversible: irreversible,
		ArchiveID:    finalArchiveID,
		Before:       beforeSummary,
		After:        afterSummary,
		CleanedItems: allIDs,
		OSRotated:    true,
	})
	return errors.Join(cleanupErr, recordErr)
}

func (s *Server) deviceResetRestoreHandler(w http.ResponseWriter, r *http.Request) {
	if !s.hasTrustedView(r) {
		http.Error(w, "请在已信任的 Cage lite 窗口恢复旧环境", http.StatusForbidden)
		return
	}
	if s.clientOnly {
		http.Error(w, "请在虚拟机所在电脑上恢复旧环境", http.StatusConflict)
		return
	}
	var input struct {
		Kind string `json:"kind"`
		ID   string `json:"id"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&input) != nil || decoder.Decode(new(any)) != io.EOF {
		http.Error(w, "恢复请求无效", http.StatusBadRequest)
		return
	}
	if (input.Kind != "archive" && input.Kind != "batch") || !deviceResetIDPattern.MatchString(input.ID) {
		http.Error(w, "恢复目标标识无效", http.StatusBadRequest)
		return
	}
	if input.Kind == "batch" {
		if !s.op.TryLock() {
			http.Error(w, "环境正在执行其他操作，请稍后重试", http.StatusConflict)
			return
		}
		s.mu.Lock()
		ready := s.ready && !s.closing
		s.mu.Unlock()
		if !ready {
			s.op.Unlock()
			http.Error(w, "请先启动当前环境后再恢复数据批次", http.StatusConflict)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
		defer cancel()
		release := s.holdClaudeData(ctx)
		data, err := s.runGuestDeviceReset(ctx, map[string]any{"action": "restore", "batch": input.ID})
		release()
		s.op.Unlock()
		s.restartAfterRestore()
		if err != nil {
			requestError(w, errors.New("恢复批次失败，已有数据与恢复副本均保留"))
			return
		}
		s.importsGone()
		if err := s.recordBatchAction(input.ID, "restore", data); err != nil {
			requestError(w, err)
			return
		}
		jsonReply(w, json.RawMessage(data))
		return
	}

	s.launch(w, "device-reset-restore", func() error {
		return s.restoreDeviceArchive(input.ID)
	})
}

// restartAfterRestore starts the environment's services again, as
// 「恢复浏览器」 does: a batch restore stops the browser, Desktop and editor
// first (stop_guest_services), and nothing started them again, so the
// environment stayed 「浏览器待恢复」 with the network closed (cage-4d,
// 2026-11-30). The restored accounts are read after the start, when their
// shared history can be mounted again. A pause of the network stays: a
// restore of data does not ask for the network back.
func (s *Server) restartAfterRestore() {
	_, err := s.submitJobKeepingPause(jobInitiatorDesktop, "start", func() error {
		defer func() { go s.afterClaudeDataRestore() }()
		if err := s.prepareEnvironment(); err != nil {
			return err
		}
		return s.hookStartEnv(true)
	})
	if err != nil {
		diagnostics.Log("warn", "device-reset", "start after a restore: "+err.Error())
		go s.afterClaudeDataRestore()
	}
}

// restoreDeviceArchive puts an old environment back in place of the current
// one, which becomes an archive itself. The sign-ins a reset or a deletion of
// the account cleared go the way of their disk: an archive that has them
// (ClearSignIns) records the clearing before its disk is back, so that the
// start clears them before the network opens, and the replaced environment's
// archive takes over what that one still owed.
func (s *Server) restoreDeviceArchive(archiveID string) error {
	ctx := s.operationContext()
	unmarked := s.archivesUnmarked()
	archiveDir := filepath.Join(s.deviceResetArchivesRoot(), archiveID)
	data, err := os.ReadFile(filepath.Join(archiveDir, "manifest.json"))
	if err != nil {
		return errors.New("未找到指定的旧环境归档")
	}
	var manifest deviceResetArchive
	if json.Unmarshal(data, &manifest) != nil || manifest.State != archiveReady || manifest.ID != archiveID {
		return errors.New("旧环境归档元数据无效，已停止恢复以保护现有数据")
	}
	manifest.ClearSignIns = manifest.ClearSignIns || unmarked
	// Every piece the archive names must be there: a stopped restore is
	// recovered by which of them left the folder (recoverInterruptedRestore).
	if manifest.RuntimeKind != "container" {
		if missing := missingArchivePieces(archiveDir, &manifest); len(missing) > 0 {
			reason := "原因是归档里缺少" + missing[0]
			if len(missing) > 1 {
				reason = fmt.Sprintf("原因是归档里缺少%s等 %d 项", missing[0], len(missing))
			}
			return usererror.Fail("恢复旧环境", reason, "删除归档", nil)
		}
	}

	s.setMessage("正在停止当前环境以回滚旧环境归档…")
	if err := s.hookStopEnv(ctx); err != nil {
		return fmt.Errorf("停止当前环境失败：%w", err)
	}
	if err := s.awaitTemplate(ctx); err != nil {
		return err
	}

	// The environment being replaced is never discarded: it is kept as a new
	// ready archive so the rollback itself can be undone.
	swapID, err := randomArchiveID()
	if err != nil {
		return err
	}
	swapDir := filepath.Join(s.deviceResetArchivesRoot(), swapID)

	// The replaced environment's own debt, and whether the archive brings a
	// disk that changes it: its profile alone does not.
	owed := s.guestWipeOwed()
	bringsDisk := manifest.HasInstance || manifest.RuntimeKind == "container" && manifest.ContainerArchiveID != ""
	oweRestored := func() error {
		if !bringsDisk || !manifest.ClearSignIns {
			return nil
		}
		if err := s.setGuestWipe(true); err != nil {
			return usererror.Fail("恢复旧环境", "原因是无法记录待清除的登录（"+diagnostics.Redact(err.Error())+"），当前环境已还原", "确认 Cage lite 配置目录可以读写，再重新恢复", err, usererror.ToolLog)
		}
		return nil
	}
	// settle: the restored environment owes nothing, the replaced one's
	// archive says what it owed. Left on record, its sign-ins are cleared.
	settle := func() {
		if bringsDisk {
			s.importsGone()
		}
		if owed && bringsDisk && !manifest.ClearSignIns {
			if err := s.setGuestWipe(false); err != nil {
				diagnostics.Log("warn", "device-reset", "the restored environment owes no clearing, but its sign-ins will be cleared: "+diagnostics.Redact(err.Error()))
			}
		}
	}

	// Pieces a rollback already put back stay where they are (InPlace).
	inPlace := manifest.inPlace()
	if manifest.RuntimeKind == "container" {
		env, err := s.loadArchivedContainers()
		if err != nil {
			return err
		}
		if err := host.EnsurePrivateDir(swapDir); err != nil {
			return err
		}
		// The archive is staging while its pieces move: a restore stopped
		// after the container went back but before the profile did would
		// otherwise leave a ready archive naming a container no longer
		// there (审查 N3b). A failure, or the next startup, recovers both
		// folders by what they hold.
		staged := manifest
		staged.State = archiveStaging
		if err := writePrivate(filepath.Join(archiveDir, "manifest.json"), staged); err != nil {
			_ = os.Remove(swapDir)
			return err
		}
		fail := func(err error) error {
			probe := &archiveProbe{s: s}
			s.recoverStagingArchive(archiveDir, probe)
			s.recoverStagingArchive(swapDir, probe)
			return err
		}
		// An archive without a container holds the profile alone: a rollback
		// renamed the old container back but could not move its profile.
		withContainer := manifest.ContainerArchiveID != ""
		swap := deviceResetArchive{ID: swapID, State: archiveStaging, CreatedAt: time.Now().Unix(), RuntimeKind: "container", InPlace: manifest.InPlace, ClearSignIns: owed}
		if cur, _ := env.CurrentIdentity(ctx); cur != nil {
			swap.PreviousHostname = cur.Hostname
		}
		if owed {
			// Before the container is under the swap's ID: startup lists it
			// from there without this restore's own record.
			if err := writePrivate(filepath.Join(swapDir, "manifest.json"), swap); err != nil {
				_ = os.Remove(swapDir)
				return fail(err)
			}
		}
		profileSrc := filepath.Join(s.profile, guestprofile.Filename)
		var movedProfile bool
		if !inPlace["guest-profile.json"] {
			if movedProfile, err = moveIfExists(profileSrc, filepath.Join(swapDir, "guest-profile.json")); err != nil {
				_ = os.Remove(swapDir + "/guest-profile.json")
				_ = os.Remove(filepath.Join(swapDir, "manifest.json"))
				_ = os.Remove(swapDir)
				return fail(err)
			}
		}
		swap.HasGuestProfile = movedProfile
		undoSwap := func(archivedCurrent bool) {
			if archivedCurrent {
				if env.RestoreArchive(ctx, swapID) != nil {
					return
				}
				if !owed && bringsDisk && manifest.ClearSignIns {
					// The replaced container is back and owes nothing.
					if err := s.setGuestWipe(false); err != nil {
						diagnostics.Log("warn", "device-reset", "the replaced environment is back, but its sign-ins will be cleared: "+diagnostics.Redact(err.Error()))
					}
				}
			}
			if movedProfile && movePath(filepath.Join(swapDir, "guest-profile.json"), profileSrc) != nil {
				return
			}
			_ = os.Remove(filepath.Join(swapDir, "manifest.json"))
			_ = os.Remove(swapDir)
		}
		archivedCurrent := false
		if withContainer {
			if cur, _ := env.CurrentIdentity(ctx); cur != nil {
				if _, err := env.ArchiveCurrent(ctx, swapID); err != nil {
					undoSwap(false)
					return fail(err)
				}
				archivedCurrent = true
			}
			if err := oweRestored(); err != nil {
				undoSwap(archivedCurrent)
				return fail(err)
			}
			if err := env.RestoreArchive(ctx, manifest.ContainerArchiveID); err != nil {
				undoSwap(archivedCurrent)
				return fail(err)
			}
		}
		if manifest.HasGuestProfile {
			if err := movePath(filepath.Join(archiveDir, "guest-profile.json"), profileSrc); err != nil {
				return fail(err)
			}
		}
		if archivedCurrent || !withContainer && movedProfile {
			if archivedCurrent {
				swap.ContainerArchiveID = swapID
			}
			swap.State = archiveReady
			_ = writePrivate(filepath.Join(swapDir, "manifest.json"), swap)
		} else {
			_ = os.Remove(swapDir + "/guest-profile.json")
			_ = os.Remove(filepath.Join(swapDir, "manifest.json"))
			_ = os.Remove(swapDir)
		}
		_ = os.RemoveAll(archiveDir)
		settle()
		s.setMessage("正在启动恢复后的容器环境…")
		return s.hookStartEnv(false)
	}

	instName := s.archiveInstanceName(&manifest)
	if err := host.EnsurePrivateDir(swapDir); err != nil {
		return err
	}
	places := s.limaPiecePlaces(instName)
	instSrc := places["lima-instance"]
	baseSrc := places["lima-base"]
	baseVerSrc := places["base-version"]
	baseBuiltSrc := places["base-built-by"]
	profileSrc := places["guest-profile.json"]

	swap := deviceResetArchive{ID: swapID, State: archiveStaging, CreatedAt: time.Now().Unix(), RuntimeKind: manifest.RuntimeKind, InstanceName: instName, InPlace: manifest.InPlace, ClearSignIns: owed}
	if cur, _ := guestprofile.Load(s.profile); cur != nil {
		swap.PreviousProfile = cur
		swap.PreviousHostname = cur.Hostname
		swap.PreviousUsername = cur.Username
	}
	type pair struct {
		src, dst string
		moved    *bool
	}
	curPairs := []pair{
		{instSrc, filepath.Join(swapDir, "lima-instance"), &swap.HasInstance},
		{baseSrc, filepath.Join(swapDir, "lima-base"), &swap.HasBaseTemplate},
		{baseVerSrc, filepath.Join(swapDir, "base-version"), &swap.HasBaseVersion},
		{baseBuiltSrc, filepath.Join(swapDir, "base-built-by"), &swap.HasBaseBuiltBy},
		{profileSrc, filepath.Join(swapDir, "guest-profile.json"), &swap.HasGuestProfile},
	}
	archPairs := []pair{
		{filepath.Join(archiveDir, "lima-instance"), instSrc, &manifest.HasInstance},
		{filepath.Join(archiveDir, "lima-base"), baseSrc, &manifest.HasBaseTemplate},
		{filepath.Join(archiveDir, "base-version"), baseVerSrc, &manifest.HasBaseVersion},
		{filepath.Join(archiveDir, "base-built-by"), baseBuiltSrc, &manifest.HasBaseBuiltBy},
		{filepath.Join(archiveDir, "guest-profile.json"), profileSrc, &manifest.HasGuestProfile},
	}
	// Persist the intent first so an interrupted swap leaves a self-describing
	// staging directory instead of unexplained files.
	_ = writePrivate(filepath.Join(swapDir, "manifest.json"), swap)
	// The archive is staging while its pieces move and names the swap folder:
	// a restore stopped part way (Cage lite closed or killed) would otherwise
	// leave a ready archive missing pieces and a swap folder that only reads
	// as incomplete (审查 N3c). The next startup, or a failure here, sorts
	// both out (recoverInterruptedRestore).
	staged := manifest
	staged.State = archiveStaging
	staged.RestoreSwap = swapID
	if err := writePrivate(filepath.Join(archiveDir, "manifest.json"), staged); err != nil {
		_ = os.Remove(filepath.Join(swapDir, "manifest.json"))
		_ = os.Remove(swapDir)
		return err
	}
	moved := func(name string) {
		if hook := s.deviceReset.afterRestoreMove; hook != nil {
			hook(name)
		}
	}

	// undo puts every moved piece back. Nothing is deleted: the only removals
	// are of the (empty) swap directory after all pieces returned. Both
	// folders are then recovered by what they hold, which makes the archive
	// ready again.
	var restoredFromArchive []pair
	undo := func() {
		for i := len(restoredFromArchive) - 1; i >= 0; i-- {
			p := restoredFromArchive[i]
			_ = movePath(p.dst, p.src)
		}
		ok := true
		for _, p := range curPairs {
			if *p.moved && movePath(p.dst, p.src) != nil {
				ok = false
			}
		}
		// It reads the swap folder's manifest, so that goes after.
		s.recoverInterruptedRestore(archiveDir)
		if ok {
			_ = os.Remove(filepath.Join(swapDir, "manifest.json"))
			_ = os.Remove(swapDir)
		}
		probe := &archiveProbe{s: s}
		s.recoverStagingArchive(archiveDir, probe)
		s.recoverStagingArchive(swapDir, probe)
	}

	for _, p := range curPairs {
		if inPlace[filepath.Base(p.dst)] {
			continue
		}
		wasMoved, err := moveIfExists(p.src, p.dst)
		if err != nil {
			undo()
			return fmt.Errorf("暂存当前环境失败，未做任何改动：%w", err)
		}
		*p.moved = wasMoved
		if wasMoved {
			moved("current:" + filepath.Base(p.dst))
		}
	}
	// The swap folder now holds the replaced environment: its manifest says
	// so before any of the archive's pieces move, so a stop from here on
	// leaves it ready (审查 N3c).
	if err := writePrivate(filepath.Join(swapDir, "manifest.json"), swap); err != nil {
		undo()
		return fmt.Errorf("暂存当前环境失败，未做任何改动：%w", err)
	}
	if err := oweRestored(); err != nil {
		undo()
		return err
	}
	for _, p := range archPairs {
		if !*p.moved {
			continue
		}
		if err := movePath(p.src, p.dst); err != nil {
			undo()
			return fmt.Errorf("恢复旧环境失败，已还原当前环境：%w", err)
		}
		restoredFromArchive = append(restoredFromArchive, p)
		moved("archive:" + filepath.Base(p.src))
	}

	// Keep the replaced environment as a normal rollback target.
	if swap.HasInstance || swap.HasBaseTemplate || swap.HasGuestProfile {
		swap.State = archiveReady
		swap.Bytes = s.measureDirBytes(swapDir)
		_ = writePrivate(filepath.Join(swapDir, "manifest.json"), swap)
	} else {
		_ = os.Remove(filepath.Join(swapDir, "manifest.json"))
		_ = os.Remove(swapDir)
	}
	_ = host.RemoveAllWritable(archiveDir)
	settle()
	s.setMessage("正在启动恢复后的旧环境…")
	return s.hookStartEnv(false)
}

func (s *Server) deviceResetDeleteArchiveHandler(w http.ResponseWriter, r *http.Request) {
	if !s.hasTrustedView(r) {
		http.Error(w, "请在已信任的 Cage lite 窗口管理旧环境归档", http.StatusForbidden)
		return
	}
	if s.clientOnly {
		http.Error(w, "请在虚拟机所在电脑上管理旧环境归档", http.StatusConflict)
		return
	}
	var input struct {
		Kind string `json:"kind"`
		ID   string `json:"id"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&input) != nil || decoder.Decode(new(any)) != io.EOF {
		http.Error(w, "删除归档请求无效", http.StatusBadRequest)
		return
	}
	if (input.Kind != "archive" && input.Kind != "batch") || !deviceResetIDPattern.MatchString(input.ID) {
		http.Error(w, "归档标识无效", http.StatusBadRequest)
		return
	}
	if !s.op.TryLock() {
		http.Error(w, "环境正在执行其他操作，请稍后重试", http.StatusConflict)
		return
	}
	defer s.op.Unlock()

	if input.Kind == "batch" {
		s.mu.Lock()
		ready := s.ready && !s.closing
		s.mu.Unlock()
		if !ready {
			http.Error(w, "请先启动当前环境后再删除恢复批次", http.StatusConflict)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		data, err := s.runGuestDeviceReset(ctx, map[string]any{"action": "delete_batch", "batch": input.ID})
		if err != nil {
			requestError(w, errors.New("删除恢复批次失败"))
			return
		}
		if err := s.recordBatchAction(input.ID, "delete_batch", data); err != nil {
			requestError(w, err)
			return
		}
		jsonReply(w, json.RawMessage(data))
		return
	}

	archiveDir := filepath.Join(s.deviceResetArchivesRoot(), input.ID)
	data, err := os.ReadFile(filepath.Join(archiveDir, "manifest.json"))
	if err != nil {
		http.Error(w, "未找到指定的旧环境归档", http.StatusNotFound)
		return
	}
	var manifest deviceResetArchive
	if json.Unmarshal(data, &manifest) != nil || manifest.ID != input.ID || !listedArchiveState(manifest.State) {
		http.Error(w, "旧环境归档状态无效", http.StatusConflict)
		return
	}
	if err := removeDeviceArchive(archiveDir, manifest, s.archivedContainerRemoval(r.Context(), &manifest)); err != nil {
		requestError(w, err)
		return
	}
	jsonReply(w, map[string]any{"status": "ok", "id": input.ID})
}

// archivedContainerRemoval deletes the container an archive holds, for
// removeDeviceArchive; nil when it holds none. An archive that is not ready
// and names no container may still have the old container under its own ID
// (审查 N3): it goes too, and an engine that cannot answer stops the delete.
func (s *Server) archivedContainerRemoval(ctx context.Context, manifest *deviceResetArchive) func() error {
	containerID := manifest.ContainerArchiveID
	if containerID == "" && manifest.State != archiveReady && s.mayHoldArchivedContainer(manifest) {
		containerID = manifest.ID
	}
	if containerID == "" || manifest.RuntimeKind != "container" && manifest.RuntimeKind != "" {
		return nil
	}
	return func() error {
		env, err := s.loadArchivedContainers()
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		return env.DeleteArchive(ctx, containerID)
	}
}

// removeDeviceArchives deletes the old environments a device reset kept whose
// folder chosen names, whatever their state: 删除账户 with all data. One that
// cannot be deleted stays listed and the others still go; deleting again goes
// on with it. Links are removed, never followed.
func (s *Server) removeDeviceArchives(ctx context.Context, chosen func(name string) bool) error {
	root := s.deviceResetArchivesRoot()
	info, err := os.Lstat(root)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		// A link in its place: only with all of them, which "" stands for.
		if !chosen("") {
			return nil
		}
		return host.RemoveAllWritable(root)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	var failures []error
	left := false
	for _, entry := range entries {
		if !chosen(entry.Name()) {
			left = true
			continue
		}
		dir := filepath.Join(root, entry.Name())
		if !entry.IsDir() || !deviceResetIDPattern.MatchString(entry.Name()) {
			failures = append(failures, host.RemoveAllWritable(dir))
			continue
		}
		manifest := deviceResetArchive{ID: entry.Name()}
		if data, err := os.ReadFile(filepath.Join(dir, "manifest.json")); err == nil {
			var saved deviceResetArchive
			if json.Unmarshal(data, &saved) == nil && saved.ID == entry.Name() {
				manifest = saved
			}
		}
		failures = append(failures, removeDeviceArchive(dir, manifest, s.archivedContainerRemoval(ctx, &manifest)))
	}
	if err := errors.Join(failures...); err != nil || left {
		return err
	}
	return os.Remove(root)
}

// Reconcile a user-initiated restore or delete with the saved receipt.
func (s *Server) recordBatchAction(id, action string, data []byte) error {
	var reply guestResetActionResponse
	if json.Unmarshal(data, &reply) != nil || reply.BatchID != id || (reply.Status != "ok" && !(action == "restore" && reply.Status == "partial")) {
		return errors.New("恢复批次操作结果未确认，请刷新状态后核对")
	}
	last := s.loadLastDeviceResetResult()
	if last == nil || last.BatchID != id || reply.Status == "partial" {
		return nil
	}
	last.BatchID = ""
	last.BatchState = ""
	if action == "delete_batch" {
		last.BatchState = "deleted"
	}
	return s.saveLastDeviceResetResult(last)
}

// Keep the manifest until the other contents are gone. A partially deleted
// archive can be cleaned up again, but is no longer a valid restore source.
func removeDeviceArchive(dir string, manifest deviceResetArchive, removeContainer func() error) error {
	manifest.State = archiveDeleting
	path := filepath.Join(dir, "manifest.json")
	if err := writePrivate(path, manifest); err != nil {
		return fmt.Errorf("无法标记待清理的归档 %s：%w", manifest.ID, err)
	}
	if removeContainer != nil {
		if err := removeContainer(); err != nil {
			return fmt.Errorf("清理旧容器归档 %s 失败：%w", manifest.ID, err)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.Name() != "manifest.json" {
			if err := host.RemoveAllWritable(filepath.Join(dir, entry.Name())); err != nil {
				return fmt.Errorf("清理旧环境归档 %s 失败：%w", manifest.ID, err)
			}
		}
	}
	if err := os.Remove(path); err != nil {
		return err
	}
	if err := os.Remove(dir); err != nil {
		return errors.Join(err, writePrivate(path, manifest))
	}
	return nil
}
