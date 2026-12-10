package remotehost

import (
	"path/filepath"
	"testing"
)

func TestClearCredentialsKeepsHostsAndHostKeys(t *testing.T) {
	store := NewStore(t.TempDir())
	if err := store.ClearCredentials(); err != nil {
		t.Fatalf("no saved hosts: %v", err)
	}
	key := &HostKey{Algorithm: "ssh-ed25519", Fingerprint: "SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"}
	saved, err := store.Upsert(HostProfile{Name: "build", Host: "build.example", User: "dev",
		Auth: AuthConfig{Kind: "key_file", IdentityFile: filepath.Join(t.TempDir(), "id_ed25519")}, HostKey: key})
	if err != nil {
		t.Fatal(err)
	}
	if err = store.ClearCredentials(); err != nil {
		t.Fatal(err)
	}
	after, err := store.Get(saved.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.Auth.Kind != "agent" || after.Auth.IdentityFile != "" || after.Auth.AgentSocket != "" {
		t.Fatalf("sign-in kept: %+v", after.Auth)
	}
	if after.Name != "build" || after.Host != "build.example" || after.HostKey == nil || after.HostKey.Fingerprint != key.Fingerprint {
		t.Fatalf("host or its key lost: %+v", after)
	}
	if err = store.Clear(); err != nil {
		t.Fatal(err)
	}
	if list, _ := store.List(); len(list) != 0 {
		t.Fatalf("hosts left: %+v", list)
	}
}
