package cage

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

// guestMemoryProgram returns the program that the memory section of a start
// installs under name.
func guestMemoryProgram(t *testing.T, name string) string {
	t.Helper()
	_, body, ok := strings.Cut(guestMemory, "sudo tee /usr/local/libexec/"+name+" >/dev/null <<'SCRIPT'\n")
	if !ok {
		t.Fatalf("a start does not install %s", name)
	}
	body, _, ok = strings.Cut(body, "\nSCRIPT\n")
	if !ok {
		t.Fatalf("%s has no end", name)
	}
	return body + "\n"
}

// memoryGuest is a folder with a guest's files and stand-ins for its programs.
// run runs a program of the guest in it, after what standIns defines.
func memoryGuest(t *testing.T, standIns string, files map[string]string) (dir string, run func(program string) string) {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("sh unavailable")
	}
	dir = t.TempDir()
	for name, text := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return dir, func(program string) string {
		t.Helper()
		at := shellPath(dir)
		script := strings.NewReplacer("/run/", at+"/run/", "/proc/", at+"/proc/", "/sys/", at+"/sys/", "/usr/local/libexec/", at+"/libexec/").Replace(standIns + guestMemoryProgram(t, program))
		if err := os.WriteFile(filepath.Join(dir, program), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(sh, "-c", "cd '"+at+"' && PATH=\"$PWD/bin:/usr/bin:/bin\" exec sh ./"+program)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v\n%s", program, err, out)
		}
		return strings.TrimSpace(string(out))
	}
}

// What becomes of freed guest memory depends on the host. A Mac keeps it, but
// that is not the same as a VM that took all its memory at start.
func TestGuestMemoryModeFollowsTheHost(t *testing.T) {
	for _, c := range []struct{ name, features, virt, want string }{
		{"the host takes freed memory back", "1111010000", "echo qemu", "returned"},
		{"all memory was taken at start", "1111000000", "echo qemu", "kept"},
		{"a Mac", "1110000000", "echo apple", "compressed"},
		{"a Mac that takes freed memory back", "1111010000", "echo apple", "returned"},
		{"a Mac without a balloon", "", "echo apple", "compressed"},
		{"an unknown host", "1110000000", "echo none; exit 1", "kept"},
	} {
		t.Run(c.name, func(t *testing.T) {
			files := map[string]string{"bin/modprobe": "#!/bin/sh\n", "bin/systemd-detect-virt": "#!/bin/sh\n[ \"$*\" = --vm ] || exit 9\n" + c.virt + "\n"}
			if c.features != "" {
				files["sys/bus/virtio/drivers/virtio_balloon/virtio5/features"] = c.features + "\n"
			}
			_, run := memoryGuest(t, "", files)
			if mode := run("memory-mode"); mode != c.want {
				t.Errorf("the mode is %q, want %q", mode, c.want)
			}
		})
	}
}

// Freed memory is cleared once it stayed free for 30 s, only as much as was
// freed, and only while nothing waits for memory. Memory that was used for as
// little as one read counts too.
func TestFreedMemoryIsClearedOnAMac(t *testing.T) {
	const total = 8192
	type phase struct {
		used, reads int // MiB in use, and how many reads of it, 2 s apart
		stall       string
		// MiB the host took with the balloon and gave back, since boot. What
		// it holds counts as used.
		taken, back int
	}
	for _, c := range []struct {
		name, mode string
		phases     []phase
		clear      string // what memory-clear does
		want       string // read:MiB cleared, in order
	}{
		{name: "nothing was freed", phases: []phase{{1000, 40, "0.00", 0, 0}}},
		{name: "too little to matter", phases: []phase{{1255, 1, "0.00", 0, 0}, {1000, 40, "0.00", 0, 0}}},
		{name: "used for one read, then free", phases: []phase{{4000, 1, "0.00", 0, 0}, {1000, 40, "0.00", 0, 0}}, want: "17:3000"},
		{name: "freed twice", phases: []phase{{4000, 1, "0.00", 0, 0}, {1000, 20, "0.00", 0, 0}, {3000, 1, "0.00", 0, 0}, {1000, 40, "0.00", 0, 0}}, want: "17:3000 38:2000"},
		{name: "a little freed, later more", phases: []phase{{1200, 1, "0.00", 0, 0}, {1000, 30, "0.00", 0, 0}, {4000, 1, "0.00", 0, 0}, {1000, 40, "0.00", 0, 0}}, want: "48:3000"},
		{name: "used again within 30 s, each time", phases: []phase{{4000, 1, "0.00", 0, 0}, {1000, 15, "0.00", 0, 0}, {4000, 1, "0.00", 0, 0}, {1000, 15, "0.00", 0, 0}, {4000, 1, "0.00", 0, 0}, {1000, 15, "0.00", 0, 0}}},
		{name: "partly used again", phases: []phase{{4000, 1, "0.00", 0, 0}, {1000, 8, "0.00", 0, 0}, {2000, 40, "0.00", 0, 0}}, want: "17:2000"},
		{name: "partly used again for a moment", phases: []phase{{4000, 1, "0.00", 0, 0}, {1000, 8, "0.00", 0, 0}, {3000, 1, "0.00", 0, 0}, {1000, 10, "0.00", 0, 0}}, want: "17:1000"},
		{name: "the guest waits for memory", phases: []phase{{4000, 1, "0.00", 0, 0}, {1000, 15, "0.00", 0, 0}, {1000, 5, "12.50", 0, 0}, {1000, 5, "0.11", 0, 0}, {1000, 10, "0.10", 0, 0}}, want: "27:3000"},
		{name: "an eighth stays free, the rest waits its turn", phases: []phase{{7600, 1, "0.00", 0, 0}, {4000, 50, "0.00", 0, 0}}, want: "17:3168 33:432"},
		{name: "ended by the kernel, tried again", phases: []phase{{4000, 1, "0.00", 0, 0}, {1000, 40, "0.00", 0, 0}}, clear: "[ $(wc -l < cleared) -gt 1 ] || exit 137", want: "17:3000 33:3000"},
		{name: "back from the balloon", phases: []phase{{1000, 5, "0.00", 0, 0}, {4000, 20, "0.00", 3000, 0}, {1000, 40, "0.00", 3000, 3000}}},
		{name: "freed, and partly back from the balloon", phases: []phase{{3000, 1, "0.00", 0, 0}, {1000, 5, "0.00", 0, 0}, {2000, 10, "0.00", 1000, 0}, {1000, 40, "0.00", 1000, 1000}}, want: "33:1000"},
		{name: "the balloon was used before", phases: []phase{{4000, 1, "0.00", 500, 500}, {1000, 40, "0.00", 500, 500}}, want: "17:3000"},
		{name: "the host is short of memory", phases: []phase{{4000, 1, "0.00", 0, 0}, {1500, 40, "0.00", 500, 0}}},
		{name: "pressure unknown", phases: []phase{{used: 4000, reads: 1}, {used: 1000, reads: 40}}},
		{name: "all memory was taken at start", mode: "kept", phases: []phase{{4000, 1, "0.00", 0, 0}, {1000, 40, "0.00", 0, 0}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			mode, runs := c.mode, c.phases[0].stall != ""
			if mode == "" {
				mode = "compressed"
			} else {
				runs = false
			}
			files := map[string]string{
				"run/memory-mode": mode + "\n", "proc/meminfo": "", "cleared": "",
				"proc/vmstat": fmt.Sprintf("balloon_inflate %d\nballoon_deflate %d\n", c.phases[0].taken<<8, c.phases[0].back<<8), "read": "0\n",
				"libexec/memory-clear": "#!/bin/sh\nread -r n < read\necho \"$n:$*\" >> cleared\n" + c.clear + "\n",
			}
			if c.phases[0].stall != "" {
				files["proc/pressure/memory"] = ""
			}
			reads := 0
			for _, p := range c.phases {
				for range p.reads {
					reads++
					files[fmt.Sprintf("reads/%d", reads)] = fmt.Sprintf("%d %d %d %d %s\n", total<<10, (total-p.used)<<10, p.taken<<8, p.back<<8, p.stall)
				}
			}
			// Each pause ends with the next read's figures in place; after the
			// last one there is none, and the loop ends.
			dir, run := memoryGuest(t, `getconf() { echo 4096; }
sleep() {
  [ "$*" = 2 ] || exit 9
  read -r n < read
  n=$((n + 1))
  echo "$n" > read
  [ -e "reads/$n" ] || return 1
  read -r all left out in stall < "reads/$n"
  printf 'MemTotal: %s kB\nMemFree: %s kB\nMemAvailable: %s kB\n' "$all" "$left" "$all" > proc/meminfo
  printf 'nr_free_pages 1\nballoon_inflate %s\nballoon_deflate %s\noom_kill 0\n' "$out" "$in" > proc/vmstat
  printf 'some avg10=%s avg60=9.00 avg300=9.00 total=1000\nfull avg10=9.00 avg60=9.00 avg300=9.00 total=400\n' "$stall" > proc/pressure/memory
}
`, files)
			run("memory-trim")
			text := func(name string) string {
				data, err := os.ReadFile(filepath.Join(dir, name))
				if err != nil {
					t.Fatal(err)
				}
				return strings.Join(strings.Fields(string(data)), " ")
			}
			if got := text("cleared"); got != c.want {
				t.Errorf("cleared %q, want %q", got, c.want)
			}
			if want := reads + 1; runs && text("read") != strconv.Itoa(want) || !runs && text("read") != "0" {
				t.Errorf("ended at read %s of %d, runs %t", text("read"), reads, runs)
			}
		})
	}
}

// memory-clear takes the memory it is asked for, also on a kernel that cannot
// do so in one call.
func TestMemoryClearTakesTheMemory(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("takes memory as the Linux guest does")
	}
	python := findPythonForTest(t)
	program := guestMemoryProgram(t, "memory-clear") + "import resource\nprint(resource.getrusage(resource.RUSAGE_SELF).ru_maxrss >> 10)\n"
	for name, script := range map[string]string{
		"in one call":  program,
		"page by page": replaceOnce(t, program, "MADV_POPULATE_WRITE = 23 ", "MADV_POPULATE_WRITE = 9999 "),
	} {
		out, err := exec.Command(python, "-I", "-c", script, "96").CombinedOutput()
		if err != nil {
			t.Errorf("%s: %v\n%s", name, err, out)
			continue
		}
		if most, err := strconv.Atoi(strings.TrimSpace(string(out))); err != nil || most < 96 || most > 96+64 {
			t.Errorf("%s: took %s MiB at most, want about 96", name, out)
		}
	}
}
