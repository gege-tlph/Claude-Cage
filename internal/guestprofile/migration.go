package guestprofile

import (
	"errors"
	"regexp"

	"github.com/lima-vm/lima/v2/pkg/guestidentity"
)

// Migration is the identity an environment takes to another computer: its
// virtual hardware and its system identifier, which need not follow from the
// hardware's UUID. It is never kept in guest-profile.json: an earlier version
// refuses that file with a field it does not know.
type Migration struct {
	Hardware  guestidentity.Identity `json:"hardware"`
	MachineID string                 `json:"machineId"`
}

var machineID = regexp.MustCompile(`^[0-9a-f]{32}$`)

// Validate's errors repeat no value: they identify a device.
func (m Migration) Validate() error {
	if err := m.Hardware.Validate(); err != nil {
		return err
	}
	if !machineID.MatchString(m.MachineID) || m.MachineID == "00000000000000000000000000000000" {
		return errors.New("invalid guest machine-id")
	}
	return nil
}
