//go:build !windows && !linux

package managedproxy

import (
	"encoding/json"
	"errors"
)

var errBindRelayUnsupported = errors.New("网卡绑定转发只在 Windows 和 Linux 上使用")

func spawnBindRelay(string) (json.RawMessage, error) { return nil, errBindRelayUnsupported }
func stopBindRelayProcess(json.RawMessage) error     { return errBindRelayRecordInvalid }
func bindRelayProcessRunning(json.RawMessage) bool   { return false }
