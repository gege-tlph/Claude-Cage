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

// buddies lists free memory as /proc/buddyinfo does: the number of free blocks
// of 1, 2, 4 ... 1024 pages.
func buddies(mib int) string {
	blocks := [11]int{8: mib}
	if mib >= 12 {
		for order := 0; order < 8; order++ {
			blocks[order] = 256 >> order
		}
		blocks[8], blocks[9], blocks[10] = mib%4, 2, mib/4-3
	}
	return strings.Trim(fmt.Sprint(blocks), "[]")
}

// Freed memory is cleared, all of it at once, when at least 256 MiB stayed free
// for 30 s and nothing waits for memory. The peak of a program that runs for a
// moment counts too, if memory use was changing before.
func TestFreedMemoryIsClearedOnAMac(t *testing.T) {
	for _, c := range []struct {
		name string
		// Phases, each "<MiB in use> <seconds>" and what differs from: no
		// waiting for memory (stall=0.00), nothing that the host took with the
		// balloon or gave back since boot, which also counts as in use, and no
		// free memory in the zone that the kernel takes from last (next=0).
		phases string
		want   string // second:MiB cleared, in order
		mode   string
		clear  string // what memory-clear does
		total  int    // MiB, if not 8192
	}{
		{name: "nothing was freed", phases: "1000 80"},
		{name: "too little to matter", phases: "1255 2, 1000 80"},
		{name: "used for a moment, then free", phases: "4000 2, 1000 80", want: "33:3000"},
		{name: "a peak of half a second", phases: "1000 11, 1020 2.5, 4000 0.5, 1000 80", want: "45:3000"},
		{name: "a peak of half a second out of the blue", phases: "1000 11, 1010 2.5, 4000 0.5, 1000 80"},
		{name: "a peak of half a second, 5 s after a change", phases: "1000 11, 1100 5.5, 4000 0.5, 1000 80", want: "48:3000"},
		{name: "freed in two steps", phases: "4000 2, 2000 16, 1000 80", want: "32:3000"},
		{name: "freed in two steps, the first too small", phases: "4000 2, 3800 60, 1000 80", want: "92:3000"},
		{name: "freed twice", phases: "4000 2, 1000 40, 3000 2, 1000 80 stall=0.05", want: "33:3000 75:2000"},
		{name: "a little freed, later more", phases: "1200 2, 1000 60, 4000 2, 1000 80", want: "95:3000"},
		{name: "used again within 30 s, each time", phases: "4000 2, 1000 29, 4000 2, 1000 28, 4000 2, 1000 28"},
		{name: "partly used again", phases: "4000 2, 1000 16, 2000 80", want: "32:2000"},
		{name: "partly used again for a moment", phases: "4000 2, 1000 16, 3000 2, 1000 80", want: "33:3000"},
		{name: "the guest waits for memory", phases: "4000 2, 1000 28, 1000 10 stall=12.50, 1000 10 stall=0.11, 1000 20 stall=0.10", want: "51:3000"},
		{name: "an eighth stays free, and is not tried again", phases: "7600 2, 4000 120", want: "33:3168"},
		{name: "at least 512 MiB stay free", total: 3920, phases: "3700 2, 1300 80", want: "33:2108"},
		{name: "almost nothing to spare", phases: "7600 2, 7068 80"},
		{name: "ended by the kernel, tried again", phases: "4000 2, 1000 80", clear: "[ $(wc -l < cleared) -gt 1 ] || exit 137", want: "33:3000 65:3000"},
		{name: "back from the balloon", phases: "1000 10, 4000 40 taken=3000, 1000 80 taken=3000 back=3000"},
		{name: "back from the balloon, over what programs freed", phases: "3000 2, 1000 10, 2000 20 taken=1000, 1000 80 taken=1000 back=1000", want: "63:2000"},
		{name: "back from the balloon, used, and freed", phases: "1000 10, 4000 20 taken=3000, 1000 20 taken=3000 back=3000, 3900 60 taken=3000 back=3000, 1000 80 taken=3000 back=3000", want: "141:2900"},
		{name: "back from the balloon, and something else later", phases: "1000 10, 4000 20 taken=3000, 1000 40 taken=3000 back=3000, 1500 20 taken=3000 back=3000, 1000 80 taken=3000 back=3000", want: "121:500"},
		{name: "back from the balloon, over what programs freed, and used again", phases: "3000 2, 1000 10, 2000 20 taken=1000, 1000 30 taken=1000 back=1000, 2900 20 taken=1000 back=1000, 1000 80 taken=1000 back=1000", want: "111:2000"},
		{name: "back from the balloon, used by another program at once", phases: "4000 10, 6500 20 taken=2500, 3500 4 taken=2500, 1000 6 taken=2500 back=2500, 4000 60 taken=2500 back=2500, 1000 80 taken=2500 back=2500", want: "129:5500"},
		{name: "the balloon moves twice over what programs freed", phases: "4000 10, 6500 20 taken=2500, 3500 4 taken=2500, 1000 16 taken=2500 back=2500, 3900 20 taken=2500 back=2500, 4900 30 taken=3500 back=2500, 3900 30 taken=3500 back=3500, 1000 80 taken=3500 back=3500", want: "159:5500"},
		{name: "the balloon took all that was freed", phases: "4000 10, 1000 10, 4500 60 taken=3500, 1000 100 taken=3500 back=3500"},
		{name: "the balloon took nearly all that was freed", phases: "6000 10, 8000 10 taken=3000, 7900 10 taken=3000, 4900 80 taken=3000 back=3000"},
		{name: "freed in the moment the balloon comes back", phases: "1000 5, 3000 5, 4500 10 taken=1500, 1000 80 taken=1500 back=1500", want: "52:3500"},
		{name: "freed bit by bit while the balloon comes back", phases: "3000 10, 5000 10 taken=2000, 4300 3 taken=2000 back=500, 3600 3 taken=2000 back=1000, 2900 3 taken=2000 back=1500, 2200 80 taken=2000 back=2000", want: "60:2800"},
		{name: "back from the balloon bit by bit, and something else later", phases: "1000 10, 1600 10 taken=600, 1480 3 taken=600 back=120, 1360 3 taken=600 back=240, 1240 3 taken=600 back=360, 1120 3 taken=600 back=480, 1000 20 taken=600 back=600, 1300 10 taken=600 back=600, 1000 80 taken=600 back=600", want: "91:300"},
		{name: "freed while the balloon holds memory", phases: "2500 10, 4000 10 taken=1500, 2500 40 taken=1500, 1000 80 taken=1500 back=1500", want: "92:3000"},
		{name: "back from the balloon, and used at once", phases: "3000 2, 1000 10, 2000 10 taken=1000, 2000 80 taken=1000 back=1000", want: "64:1000"},
		{name: "the balloon was used before", phases: "4000 2 taken=500 back=500, 1000 80 taken=500 back=500", want: "33:3000"},
		{name: "the host is short of memory", phases: "4000 2, 1500 80 taken=500"},
		{name: "freed in the next zone, under clean memory", phases: "7102 2 next=1000, 6102 40 next=1000, 5102 80 next=2000", want: "33:1000 72:2000"},
		{name: "freed in both zones, tried again", phases: "7102 2 next=1000, 5102 80 next=2000", clear: "[ $(wc -l < cleared) -gt 1 ] || exit 137", want: "33:2000 65:2000"},
		{name: "freed in both zones, later only in the first", phases: "1000 10 next=2000, 7102 4 next=1000, 5102 40 next=2000, 5602 2 next=2000, 5102 80 next=2000", want: "45:2000 87:500"},
		{name: "a little in the next zone can wait", phases: "7102 2 next=1000, 6102 40 next=1100, 6602 4 next=1100, 6052 80 next=1150", want: "33:900 77:1050"},
		// 219 and 38 MiB more were freed: used between two readings.
		{name: "one program ends as another starts, in the next zone", total: 3900, phases: "400 10 next=2160, 1869 12 next=1941, 1792 20 next=768, 400 80 next=2160", want: "72:2642"},
		{name: "the first zone was used up between two readings", total: 3900, phases: "400 9.5 next=2160, 1200 12.5 next=2160, 2700 1 next=1110, 1900 20 next=1110, 400 77 next=2160", want: "74:2262"},
		{name: "freed in both zones, and the balloon took all of it", total: 3900, phases: "2400 10 next=1410, 400 10 next=2160, 2600 20 next=1210 taken=2200, 400 40 next=2160 taken=2200 back=2200, 800 20 next=2160 taken=2200 back=2200, 400 80 next=2160 taken=2200 back=2200", want: "130:400"},
		{name: "freed in the next zone, and the balloon took part of it", total: 3900, phases: "1650 10 next=2160, 2850 4 next=960, 1650 10 next=2160, 2150 20 next=1660 taken=500, 1650 80 next=2160 taken=500 back=500", want: "75:1200"},
		{name: "freed in both zones in the moment the balloon comes back", total: 3900, phases: "400 5 next=2160, 2400 5 next=1410, 3200 10 next=610 taken=800, 400 80 next=2160 taken=800 back=800", want: "52:2800"},
		{name: "pressure unknown", phases: "4000 2 stall=, 1000 80 stall="},
		{name: "all memory was taken at start", mode: "kept", phases: "4000 2, 1000 80"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			mode, total, runs := "compressed", 8192, !strings.Contains(c.phases, "stall=,")
			if c.mode != "" {
				mode, runs = c.mode, false
			}
			if c.total != 0 {
				total = c.total
			}
			// Each line of phases: until when, in half seconds, and the figures
			// until then.
			until, phases, vmstat, zones := 0, "", "", ""
			for _, text := range strings.Split(c.phases, ", ") {
				var used, taken, back, next int
				var seconds float64
				stall := "0.00"
				fields := strings.Fields(text)
				if _, err := fmt.Sscan(text, &used, &seconds); err != nil {
					t.Fatal(err)
				}
				for _, field := range fields[2:] {
					key, value, _ := strings.Cut(field, "=")
					if key == "stall" {
						stall = value
						continue
					}
					number, err := strconv.Atoi(value)
					if err != nil {
						t.Fatal(err)
					}
					*map[string]*int{"taken": &taken, "back": &back, "next": &next}[key] = number
				}
				until += int(seconds * 2)
				v := fmt.Sprintf("balloon_inflate %d|balloon_deflate %d", taken<<8, back<<8)
				z := "DMA " + buddies(next) + "|Normal " + buddies(total-used-next)
				phases += fmt.Sprintf("%d/%d/%d/%s/%s/%s\n", until, total<<10, (total-used)<<10, v, z, stall)
				if vmstat == "" {
					vmstat, zones = strings.ReplaceAll(v, "|", "\n")+"\n", "Node 0, zone "+strings.ReplaceAll(z, "|", "\nNode 0, zone ")+"\n"
				}
			}
			files := map[string]string{
				"run/memory-mode": mode + "\n", "proc/meminfo": "", "proc/vmstat": vmstat, "proc/buddyinfo": zones,
				"cleared": "", "now": "0\n", "phases": phases,
				// It is told how much to leave of what is free now.
				"libexec/memory-clear": `#!/bin/sh
read -r n < now
while read -r key value unit; do
  [ "$key" != MemFree: ] || echo "$((n / 2)):$((value / 1024 - $1))" >> cleared
done < proc/meminfo
` + c.clear + "\n",
			}
			if runs || c.mode != "" {
				files["proc/pressure/memory"] = ""
			}
			// Time passes only here. After the last phase the loop ends.
			dir, run := memoryGuest(t, `getconf() { echo 4096; }
sleep() {
  case "$*" in 2) t_step=4 ;; 0.5) t_step=1 ;; *) exit 9 ;; esac
  read -r t_now < now
  t_now=$((t_now + t_step))
  echo "$t_now" > now
  while IFS=/ read -r t_until t_all t_left t_balloon t_zones t_stall; do
    [ "$t_now" -le "$t_until" ] || continue
    printf 'MemTotal: %s kB\nMemFree: %s kB\nMemAvailable: %s kB\n' "$t_all" "$t_left" "$t_all" > proc/meminfo
    printf 'nr_free_pages 1\n%s\n%s\noom_kill 0\n' "${t_balloon%|*}" "${t_balloon#*|}" > proc/vmstat
    printf 'Node 0, zone %s\nNode 0, zone %s\n' "${t_zones%|*}" "${t_zones#*|}" > proc/buddyinfo
    printf 'some avg10=%s avg60=9.00 avg300=9.00 total=1000\nfull avg10=9.00 avg60=9.00 avg300=9.00 total=400\n' "$t_stall" > proc/pressure/memory
    return 0
  done < phases
  return 1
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
			if now, err := strconv.Atoi(text("now")); err != nil || runs != (now > until) || !runs && now != 0 {
				t.Errorf("ended after %s of %d half seconds, runs %t", text("now"), until, runs)
			}
		})
	}
}

// memory-clear takes free memory until only so much is left, also when other
// programs free or take some meanwhile.
func TestMemoryClearLeavesWhatItShould(t *testing.T) {
	python := findPythonForTest(t)
	for _, c := range []struct {
		name   string
		free   int    // MiB
		others string // MiB that others free (or take) after so many pieces
		calls  string // what the kernel can do
		want   string // MiB taken, to leave 1000
	}{
		{"nothing else happens", 3000, "", "23, 15", "2000"},
		{"others free memory", 3000, "5: 1500", "23, 15", "3500"},
		{"others take memory", 3000, "5: -800", "23, 15", "1200"},
		{"others take more than there is to clear", 3000, "5: -2500", "23, 15", "320"},
		{"others free more and more", 3000, "1: 2000, 20: 2000, 50: 2000", "23, 15", "4096"},
		{"no more is free than that", 1000, "", "23, 15", "0"},
		{"a kernel without huge pages", 3010, "", "23", "2010"},
		{"a kernel before 5.14", 3010, "", "15", "2010"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := filepath.ToSlash(t.TempDir())
			// Stands in for the kernel: what is taken is no longer free.
			kernel := fmt.Sprintf(`import sys

class Kernel:
    MAP_PRIVATE, MAP_ANONYMOUS, MADV_NOHUGEPAGE = 2, 32, 15
    free, others, calls, taken, pieces = %d, {%s}, {%s}, 0, 0

    def show(self):
        with open('%s/meminfo', 'w') as f:
            f.write(f'MemTotal: {4096 << 10} kB\nMemFree: {self.free << 10} kB\n')

    def mmap(self, fd, size, flags):
        self.size = size
        return self

    def __enter__(self):
        return self

    def __exit__(self, *error):
        print(self.taken)

    def take(self, start, size):
        assert start == self.taken << 20 and start + size <= self.size
        self.taken += size >> 20
        self.pieces += 1
        self.free += self.others.get(self.pieces, 0) - (size >> 20)
        self.show()

    def madvise(self, advice, start=0, size=0):
        if advice not in self.calls:
            raise OSError(22, 'Invalid argument')
        if advice == 23:
            self.take(start, size)

    def __setitem__(self, at, value):
        assert at.step == 4096 and value == bytes((at.stop - at.start) // 4096)
        self.take(at.start, at.stop - at.start)

sys.modules['mmap'] = Kernel()
sys.modules['mmap'].show()
`, c.free, c.others, c.calls, dir)
			program := strings.NewReplacer("/proc/meminfo", dir+"/meminfo", "/proc/self/oom_score_adj", dir+"/score").Replace(guestMemoryProgram(t, "memory-clear"))
			out, err := exec.Command(python, "-I", "-c", kernel+program, "1000").CombinedOutput()
			if got := strings.TrimSpace(string(out)); err != nil || got != c.want {
				t.Errorf("took %s MiB, want %s (%v)", got, c.want, err)
			}
			// The kernel ends it before any other program.
			if score, err := os.ReadFile(dir + "/score"); err != nil || string(score) != "1000" {
				t.Errorf("score %q, %v", score, err)
			}
		})
	}
}

// memory-clear really takes the memory, also on a kernel that cannot do so in
// one call.
func TestMemoryClearTakesTheMemory(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("takes memory as the Linux guest does")
	}
	python := findPythonForTest(t)
	// It never takes more than there is: 96 MiB.
	meminfo := filepath.Join(t.TempDir(), "meminfo")
	if err := os.WriteFile(meminfo, []byte("MemTotal: 98304 kB\nMemFree: 1048576 kB\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	program := replaceOnce(t, guestMemoryProgram(t, "memory-clear"), "/proc/meminfo", meminfo) + "print(int(open('/proc/self/status').read().split('VmHWM:')[1].split()[0]) >> 10)\n"
	for name, script := range map[string]string{
		"in one call":  program,
		"page by page": replaceOnce(t, program, "MADV_POPULATE_WRITE = 23 ", "MADV_POPULATE_WRITE = 9999 "),
	} {
		out, err := exec.Command(python, "-I", "-c", script, "0").CombinedOutput()
		if err != nil {
			t.Errorf("%s: %v\n%s", name, err, out)
			continue
		}
		if most, err := strconv.Atoi(strings.TrimSpace(string(out))); err != nil || most < 96 || most > 96+64 {
			t.Errorf("%s: took %s MiB at most, want about 96", name, out)
		}
	}
}
