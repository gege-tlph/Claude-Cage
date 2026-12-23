package workbench

import "testing"

func TestIoregPlatformUUID(t *testing.T) {
	out := `+-o J316sAP  <class IOPlatformExpertDevice, id 0x100000243, registered, matched, active, busy 0 (12 ms), retain 39>
    {
      "IOPlatformSerialNumber" = "C02XXXXXXXXX"
      "IOPlatformUUID" = "5B1E0F8A-3C2D-4E6F-9A1B-2C3D4E5F6A7B"
      "manufacturer" = <"Apple Inc.">
    }
`
	if got := ioregPlatformUUID(out); got != "5B1E0F8A-3C2D-4E6F-9A1B-2C3D4E5F6A7B" {
		t.Fatalf("got %q", got)
	}
	for _, out := range []string{"", `"IOPlatformSerialNumber" = "C02"`, `"IOPlatformUUID" = <00>`, `"IOPlatformUUID" = ""`} {
		if got := ioregPlatformUUID(out); got != "" {
			t.Fatalf("%q gave %q", out, got)
		}
	}
}
