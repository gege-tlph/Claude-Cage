package workbench

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
)

// packageEnvironment is browserAppEnvironment with a package manager that
// keeps dpkg's state between its commands, and can be stopped in the middle
// of one. A package is a file in packages/ with dpkg's abbreviation and the
// version; an unpack cut off leaves "iHR" with a version, files named
// .dpkg-new, dpkg's journal and no list of files, as dpkg does. APT refuses
// every installation while such a package is in none of the sources its
// configuration selects.
type packageEnvironment struct{ *browserAppEnvironment }

// Google Chrome, Firefox and Claude Desktop by their repositories, and the
// vendor file of an application that comes as a .deb.
const vendorPackages = `declare -A host=([google-chrome-stable]=dl.google.com [firefox]=packages.mozilla.org [claude-desktop]=downloads.claude.ai [acme-app]=none)
declare -A tree=([google-chrome-stable]=opt/google/chrome [firefox]=usr/lib/firefox [claude-desktop]=usr/lib/claude-desktop [acme-app]=opt/Acme/lib)
declare -A program=([google-chrome-stable]=usr/bin/google-chrome-stable [firefox]=usr/lib/firefox/firefox [claude-desktop]=usr/bin/claude-desktop [acme-app]=usr/bin/acme)
sources=$ROOT/etc/apt/sources.list.d
# has PACKAGE CONFIG: a source that the configuration selects has it.
has() {
  local file line folder=$sources
  while IFS= read -r line; do
    if [[ $line == 'Dir::Etc::sourceparts "'* ]]; then folder=${line#*\"}; folder=${folder%%\"*}; fi
  done < "$2"
  for file in "$folder"/*; do
    [[ -e $file ]] || continue
    line=$(<"$file")
    # A link, where the test cannot make one, is a file with its text.
    if [[ -e $line ]]; then line=$(<"$line"); fi
    if [[ $line == *"${host[$1]:-debian}"* ]]; then return 0; fi
  done
  return 1
}
# twice CONFIG: the configuration selects two entries of Google Chrome's.
twice() {
  local file line folder=$sources count=0
  while IFS= read -r line; do
    if [[ $line == 'Dir::Etc::sourceparts "'* ]]; then folder=${line#*\"}; folder=${folder%%\"*}; fi
  done < "$1"
  for file in "$folder"/*; do
    [[ -e $file ]] || continue
    line=$(<"$file")
    if [[ -e $line ]]; then line=$(<"$line"); fi
    if [[ $line == *dl.google.com* ]]; then count=$((count + 1)); fi
  done
  (( count > 1 ))
}
# reach STAGE: the test stops the operation here.
reach() {
  if [[ ${STOP_AT:-} == "$1" && ! -e $ROOT/reached ]]; then stop-here; fi
}
`

func newPackageEnvironment(t *testing.T) *packageEnvironment {
	t.Helper()
	e := &packageEnvironment{newBrowserAppEnvironment(t)}
	for name, body := range map[string]string{
		"dpkg": `package=${!#}
case $1 in
  --print-architecture) echo amd64 ;;
  --compare-versions) exit 1 ;;
  --purge|--remove)
    printf '%s\n' "$*" >> "$ROOT/dpkg-requests"
    read -r state version < "$ROOT/packages/$package" || exit 2
    if [[ $state == ?HR && $2 != --force-remove-reinstreq ]]; then echo 'dpkg: error: package is in a very bad inconsistent state' >&2; exit 1; fi
    echo "Removing $package ($version) ..."
    if [[ -n ${STOP_AT:-} ]]; then sleep 1; fi
    if [[ -e $ROOT/var/lib/dpkg/info/$package.list ]]; then
      while IFS= read -r file; do
        rm -f "$ROOT/$file"
        (cd "$ROOT" && rmdir -p --ignore-fail-on-non-empty "${file%/*}")
      done < "$ROOT/var/lib/dpkg/info/$package.list"
    fi
    rm -f "$ROOT/var/lib/dpkg/info/$package.list" "$ROOT/packages/$package" "$ROOT"/var/lib/dpkg/updates/* ;;
  *) exit 2 ;;
esac
`,
		"dpkg-deb": "case $1 in -f) echo acme-app ;; *) exit 2 ;; esac\n",
		"dpkg-query": `format=$2
show() {
  local state version
  read -r state version < "$ROOT/packages/$1" || return 1
  case $format in
    *binary:Package*) printf '%s %s\n' "$1" "$state" ;;
    *Status-Abbrev*) printf '%s ' "$state" ;;
    *Status-Status*) printf 'installed\t%s\tamd64\n' "$version" ;;
    *'{Status}'*) if [[ $state == ii ]]; then printf 'install ok installed'; else printf 'install ok unpacked'; fi ;;
    *) printf '%s' "$version" ;;
  esac
}
if [[ -n ${3:-} ]]; then [[ -e $ROOT/packages/$3 ]] && show "$3"; exit; fi
for file in "$ROOT"/packages/*; do if [[ -e $file ]]; then show "${file##*/}"; fi; done
`,
		"apt-cache": vendorPackages + `read -r state version < "$ROOT/packages/$2"
printf '%s:\n  Installed: %s\n  Candidate: %s\n  Version table:\n *** %s 100\n' "$2" "$version" "$version" "$version"
if has "$2" "$APT_CONFIG"; then echo '        500 https://packages.example.net stable/main amd64 Packages'; fi
echo '        100 /var/lib/dpkg/status'
`,
		"apt-get": vendorPackages + `config=$2
printf '%s\n' "$*" >> "$ROOT/apt-requests"
shift 2
while [[ $1 == -o ]]; do shift 2; done
if [[ $1 == update ]]; then
  key=$ROOT/usr/share/keyrings/claude-desktop-archive-keyring.asc
  if [[ -e $key && $(<"$key") == old ]] && has claude-desktop "$config"; then
    echo 'E: The repository is not signed.' >&2
    exit 100
  fi
  # The vendor's entry and the application's own have different keyrings.
  if [[ -e $sources/google-chrome.sources ]] && twice "$config"; then
    echo 'E: Conflicting values set for option Signed-By regarding source https://dl.google.com/linux/chrome-stable/deb/ stable' >&2
    exit 100
  fi
  if [[ -e $ROOT/refreshed && -e $ROOT/packages/google-chrome-stable ]]; then reach after; fi
  exit 0
fi
again=
targets=()
for argument in "$@"; do
  case $argument in
    --reinstall) again=1 ;;
    */app.deb) targets+=(acme-app) ;;
    google-chrome-stable|firefox|claude-desktop) targets+=("$argument") ;;
  esac
done
if [[ -n $(ls -A "$ROOT/var/lib/dpkg/updates") ]]; then
  echo "E: dpkg was interrupted, you must manually run 'dpkg --configure -a' to correct the problem." >&2
  exit 100
fi
for file in "$ROOT"/packages/*; do
  [[ -e $file ]] || continue
  read -r state version < "$file"
  name=${file##*/}
  if [[ $state != ?HR || " ${targets[*]} " == *" $name "* ]]; then continue; fi
  if ! has "$name" "$config"; then
    echo "E: The package $name needs to be reinstalled, but I can't find an archive for it." >&2
    exit 100
  fi
  targets=("$name" "${targets[@]}")
done
for name in "${targets[@]}"; do
  state='' version=''
  if [[ -e $ROOT/packages/$name ]]; then read -r state version < "$ROOT/packages/$name"; fi
  if [[ $state == ii && -z $again && -z ${NEWER:-} ]]; then continue; fi
  if [[ $name != acme-app ]] && ! has "$name" "$config"; then echo "E: Unable to locate package $name" >&2; exit 100; fi
  if [[ -n ${MEANWHILE:-} ]]; then
    mkdir -p "$ROOT/etc/apt/keyrings"
    echo key > "$ROOT/etc/apt/keyrings/docker.asc"
    echo "deb [signed-by=$ROOT/etc/apt/keyrings/docker.asc] https://download.docker.com/linux/debian trixie stable" > "$sources/docker.list"
  fi
  reach download
  : > "$ROOT/var/lib/dpkg/updates/0001"
  printf 'iHR 2.0\n' > "$ROOT/packages/$name"
  mkdir -p "$ROOT/${tree[$name]}/locales" "$ROOT/usr/bin"
  file=$ROOT/${program[$name]}
  if [[ -e $file ]]; then cp -P "$file" "$file.dpkg-tmp"; fi
  printf '#!/bin/sh\n' > "$file.dpkg-new"
  echo data > "$ROOT/${tree[$name]}/locales/en.pak.dpkg-new"
  reach unpack
  chmod 0755 "$file.dpkg-new"
  mv -f "$file.dpkg-new" "$file"
  mv -f "$ROOT/${tree[$name]}/locales/en.pak.dpkg-new" "$ROOT/${tree[$name]}/locales/en.pak"
  rm -f "$file.dpkg-tmp"
  printf '%s\n' "${program[$name]}" "${tree[$name]}/locales/en.pak" > "$ROOT/var/lib/dpkg/info/$name.list"
  printf 'iU 2.0\n' > "$ROOT/packages/$name"
  if [[ $name == google-chrome-stable ]]; then
    printf 'Types: deb\nURIs: https://dl.google.com/linux/chrome-stable/deb/\nSigned-By: %s\n' "$ROOT/usr/share/keyrings/google-chrome.gpg" > "$sources/google-chrome.sources"
    echo keyring > "$ROOT/usr/share/keyrings/google-chrome.gpg"
  fi
  reach configure
  if [[ ${FAIL_AT:-} == configure ]]; then
    printf 'iF 2.0\n' > "$ROOT/packages/$name"
    rm -f "$ROOT"/var/lib/dpkg/updates/*
    echo "dpkg: error processing package $name (--configure): installed $name package post-installation script subprocess returned error exit status 1" >&2
    echo 'E: Sub-process /usr/bin/dpkg returned an error code (1)' >&2
    exit 100
  fi
  printf 'ii 2.0\n' > "$ROOT/packages/$name"
  rm -f "$ROOT"/var/lib/dpkg/updates/*
  : > "$ROOT/refreshed"
done
`,
		"apt-config": "printf \"%s='%s'\\n\" \"$2\" \"$ROOT/var/cache/apt/archives/\"\n",
		// The operation is where the test stops it, for as long as it takes.
		"stop-here": "sleep 60 &\nsleep 0.3\n: > \"$ROOT/reached\"\nwait\n",
		"gpg":       "case \"$*\" in *--list-keys*|*--show-keys*) echo \"fpr:::::::::$FINGERPRINT:\" ;; *--export*) echo keyring ;; esac\n",
		"xdg-mime":  "if [[ ${STOP_AT:-} == record ]]; then : > \"$ROOT/reached\"; sleep 1; fi\nprintf '%s\\n' \"$*\" >> \"$ROOT/xdg-mime\"\n",
		// An archive that takes its time to unpack.
		"tar": `if [[ $1 == -xf && ${STOP_AT:-} == archive ]]; then echo half > "$4/half"; stop-here; fi
exec /usr/bin/tar "$@"
`,
	} {
		if err := os.WriteFile(filepath.Join(e.stubs, name), []byte("#!/bin/bash\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, dir := range []string{"packages", "var/lib/dpkg/info", "var/lib/dpkg/updates", "var/cache/apt/archives", "tmp"} {
		if err := os.MkdirAll(filepath.Join(e.root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	e.write("etc/apt/sources.list.d/debian.sources", "Types: deb\nURIs: https://deb.debian.org/debian\n")
	// The release's resolver runs with the environment's Python and nothing
	// of the caller's environment.
	e.write("usr/bin/python3", "#!/bin/bash\nset -o pipefail\n'"+e.python+"' \"$@\" | tr -d '\\r'\n")
	for _, alias := range chromiumNames {
		if e.emulated {
			e.write(alias, e.root+"/usr/bin/chromium")
		} else if err := os.Symlink(e.root+"/usr/bin/chromium", filepath.Join(e.root, alias)); err != nil {
			t.Fatal(err)
		}
	}
	return e
}

var chromiumNames = []string{"usr/bin/google-chrome", "usr/bin/google-chrome-stable", "opt/google/chrome/chrome"}

// installed puts version 1.0 of a package on the system.
func (e *packageEnvironment) installed(name string, files ...string) {
	e.t.Helper()
	for _, file := range files {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(e.root, file)), 0o755); err != nil {
			e.t.Fatal(err)
		}
		_ = os.Remove(filepath.Join(e.root, file))
		e.write(file, "#!/bin/sh\n# 1.0\n")
	}
	e.write("packages/"+name, "ii 1.0\n")
	e.write("var/lib/dpkg/info/"+name+".list", strings.Join(files, "\n")+"\n")
}

// read is a file's content, "" when there is none.
func (e *packageEnvironment) read(name string) string {
	data, _ := os.ReadFile(filepath.Join(e.root, name))
	return string(data)
}

// tree is every file outside the user's own folder and the test's records,
// and every folder in /opt but the one all applications share.
func (e *packageEnvironment) tree() string {
	e.t.Helper()
	var files []string
	for _, top := range []string{"etc", "opt", "usr", "packages", "var/lib/dpkg"} {
		err := filepath.Walk(filepath.Join(e.root, top), func(path string, info os.FileInfo, err error) error {
			name, _ := filepath.Rel(e.root, path)
			name = filepath.ToSlash(name)
			if err != nil || info.IsDir() && top != "opt" || name == "opt/desktop-apps" {
				return err
			}
			files = append(files, name)
			return nil
		})
		if err != nil {
			e.t.Fatal(err)
		}
	}
	return strings.Join(files, "\n")
}

// operation runs the script as the environment's maintenance unit, with the
// configuration and the wrapper of a real one, and stops it the way systemd
// does where STOP_AT is reached: every process is told, and once the first
// one has ended whatever is left is told again, then killed. Told once more
// in between, a clean-up goes on.
func (e *packageEnvironment) operation(script, allowed string, env ...string) (string, error) {
	e.t.Helper()
	file := filepath.Join(e.t.TempDir(), "unit.sh")
	_ = os.Remove(filepath.Join(e.root, "reached"))
	body := maintenanceScriptOn(e.rooted(cage.ToolInstallPrelude())+"\ncage_curl_download() { echo key > \"$1\"; }\n"+script, "fixture-token", false, allowed, maintenancePort)
	if err := os.WriteFile(file, []byte(body), 0o644); err != nil {
		e.t.Fatal(err)
	}
	const unit = `stubs=$1 file=$2
if command -v cygpath >/dev/null; then stubs=$(cygpath -u "$stubs"); file=$(cygpath -u "$file"); fi
export PATH=$stubs:$PATH TMPDIR=$ROOT/tmp
set -m
"$BASH" -se < "$file" &
unit=$!
set +m
if [[ -n ${STOP_AT:-} ]]; then
  until [[ -e $ROOT/reached ]]; do
    if ! kill -0 "$unit" 2>/dev/null; then echo "the operation never reached $STOP_AT"; break; fi
    sleep 0.1
  done
  kill -TERM -- "-$unit" 2>/dev/null
  { sleep 0.5; kill -TERM -- "-$unit" 2>/dev/null; } &
fi
wait "$unit"
status=$?
if [[ -n ${STOP_AT:-} ]]; then
  if kill -TERM -- "-$unit" 2>/dev/null; then echo 'processes outlived the unit'; sleep 0.5; kill -KILL -- "-$unit" 2>/dev/null; fi
fi
exit "$status"
`
	cmd := exec.Command(e.bash, "-c", unit, "unit", e.stubs, file)
	cmd.Env = append(append(os.Environ(), "HOME="+e.root+"/home", "ROOT="+e.root, "DPKG_ROOT="+e.root, "TEST_PYTHON="+e.python,
		"cage_apt_sources_dir="+e.root+"/etc/apt/sources.list.d", "cage_desktop_apps_dir="+e.root+"/usr/local/lib/desktop-apps"), env...)
	out, err := cmd.CombinedOutput()
	if strings.Contains(string(out), "never reached") || strings.Contains(string(out), "outlived") {
		e.t.Fatalf("%v\n%s", err, out)
	}
	return string(out), err
}

// install runs an application's installation.
func (e *packageEnvironment) install(target desktopAppTarget, env ...string) (string, error) {
	e.t.Helper()
	variables, err := desktopAppVariables(target)
	if err != nil {
		e.t.Fatal(err)
	}
	return e.operation(variables+cage.AppProgramScript()+e.rooted(linuxAppResolve+linuxAppPlace+linuxAppNames+linuxAppInstall), target.id,
		append(env, "FINGERPRINT="+target.app.Source.Fingerprint)...)
}

func (e *packageEnvironment) mustInstall(target desktopAppTarget) {
	e.t.Helper()
	if out, err := e.install(target); err != nil {
		e.t.Fatalf("installing %s: %v\n%s", target.app.Title, err, out)
	}
	if !e.exists("usr/local/lib/desktop-apps/" + target.id + "/app.json") {
		e.t.Fatalf("%s has no record", target.app.Title)
	}
}

// installClaudeDesktop runs Claude Desktop's installation. The parts its
// window needs, which it writes last, are one step here.
func (e *packageEnvironment) installClaudeDesktop(env ...string) (string, error) {
	e.t.Helper()
	const parts = `if [[ ${STOP_AT:-} == after ]]; then stop-here; fi
if [[ ${FAIL_AT:-} == after ]]; then echo 'the last step failed' >&2; exit 7; fi
`
	script := strings.Replace(cage.ClaudeDesktopInstallScript(), cage.ClaudeDesktopProvisionScript(), parts, 1)
	script = strings.Replace(script, cage.ToolInstallPrelude(), "", 1)
	return e.operation(e.rooted(script), "", append(env, "FINGERPRINT=31DDDE24DDFAB679F42D7BD2BAA929FF1A7ECACE")...)
}

// stageName names a subtest after where it stops: the folder it works in has
// the name too, and env takes a program with "=" in its path for a variable.
func stageName(stop string) string { return strings.ReplaceAll(stop, "=", " ") }

func browserPluginTarget(t *testing.T, name string) desktopAppTarget {
	t.Helper()
	for _, plugin := range browserPlugins {
		if plugin.name == name {
			return writeBrowserPlugin(t, t.TempDir(), plugin.name, plugin.manifest)
		}
	}
	t.Fatalf("no plugin %s", name)
	return desktopAppTarget{}
}

// releaseTarget is an application of a plugin that names its own release:
// a vendor's .deb or an archive.
func releaseTarget(t *testing.T, kind string, command string) desktopAppTarget {
	t.Helper()
	dir := t.TempDir()
	resolver := `print('{"version": "2.0", "url": "https://dl.example.com/acme"}')`
	if err := os.WriteFile(filepath.Join(dir, "resolve.py"), []byte(resolver), 0o644); err != nil {
		t.Fatal(err)
	}
	return desktopAppTarget{plugin: "acme-app", dir: dir, id: desktopAppInstance("acme-app", "acme"), app: hostbridge.DesktopApp{
		ID: "acme", Title: "Acme", Command: []string{command}, Schemes: []string{"acme"},
		Source: hostbridge.AppSource{Type: kind, Resolve: []string{"resolve.py"}, Hosts: []string{"dl.example.com"}},
	}}
}

// 停止安装 during a first installation, or a failure of it, leaves nothing of
// the application, whatever dpkg was doing: the page says 未安装, no source
// or key of the vendor's stays, and the names of Chrome are Chromium's as
// before. Another application installs right away, and so does this one.
func TestStoppedFirstInstallationLeavesNothing(t *testing.T) {
	for _, stop := range []string{"STOP_AT=download", "STOP_AT=unpack", "STOP_AT=configure", "STOP_AT=after", "FAIL_AT=configure"} {
		t.Run(stageName(stop), func(t *testing.T) {
			t.Parallel()
			e := newPackageEnvironment(t)
			chrome := browserPluginTarget(t, "chrome-app")
			before := e.tree()
			out, err := e.install(chrome, stop)
			if err == nil {
				t.Fatalf("the installation went through\n%s", out)
			}
			if after := e.tree(); after != before {
				t.Fatalf("the environment has\n%s\n\nbefore it had\n%s\n\n%s", after, before, out)
			}
			for _, alias := range chromiumNames {
				if got := readAlias(t, filepath.Join(e.root, alias), e.emulated); got != e.root+"/usr/bin/chromium" {
					t.Fatalf("%s is %q", alias, got)
				}
			}
			if stop == "FAIL_AT=configure" {
				// The reason stays the last thing the log says.
				last := strings.Split(strings.TrimSpace(out), "\n")
				if !strings.HasPrefix(last[len(last)-1], "APT_FAILED exit=100 command=apt-get install") {
					t.Fatalf("the clean-up covers the reason:\n%s", out)
				}
			}
			e.mustInstall(browserPluginTarget(t, "firefox-app"))
			if stop == "STOP_AT=unpack" {
				e.mustInstall(chrome)
			}
		})
	}
}

// A source and its key that were added in a terminal while the download ran
// are not the installation's to remove.
func TestStoppedInstallationKeepsSourcesAddedMeanwhile(t *testing.T) {
	for _, name := range []string{"chrome-app", "Claude Desktop"} {
		for _, stop := range []string{"STOP_AT=download", "STOP_AT=configure"} {
			t.Run(name+" "+stageName(stop), func(t *testing.T) {
				t.Parallel()
				e := newPackageEnvironment(t)
				before := e.tree()
				var out string
				var err error
				switch name {
				case "Claude Desktop":
					out, err = e.installClaudeDesktop(stop, "MEANWHILE=1")
				default:
					out, err = e.install(browserPluginTarget(t, name), stop, "MEANWHILE=1")
				}
				if err == nil {
					t.Fatalf("the installation went through\n%s", out)
				}
				var added []string
				for _, file := range strings.Split(e.tree(), "\n") {
					if !strings.Contains("\n"+before+"\n", "\n"+file+"\n") {
						added = append(added, file)
					}
				}
				if len(added) != 2 || !strings.Contains(added[0]+added[1], "docker.list") {
					t.Fatalf("what is new: %v\n%s", added, out)
				}
			})
		}
	}
}

// The same for an application whose vendor ships a .deb or an archive.
func TestStoppedFirstInstallationOfARelease(t *testing.T) {
	for _, tc := range []struct{ kind, command, stop string }{
		{hostbridge.SourceDeb, "/usr/bin/acme", "STOP_AT=unpack"},
		{hostbridge.SourceDeb, "/usr/bin/acme", "STOP_AT=configure"},
		{hostbridge.SourceArchive, "bin/run", "STOP_AT=archive"},
	} {
		t.Run(tc.kind+" "+stageName(tc.stop), func(t *testing.T) {
			t.Parallel()
			e := newPackageEnvironment(t)
			before := e.tree()
			if out, err := e.install(releaseTarget(t, tc.kind, tc.command), tc.stop); err == nil {
				t.Fatalf("the installation went through\n%s", out)
			} else if after := e.tree(); after != before {
				t.Fatalf("the environment has\n%s\n\nbefore it had\n%s\n\n%s", after, before, out)
			}
			e.mustInstall(browserPluginTarget(t, "firefox-app"))
		})
	}
}

// Once the record is written the application is installed: a stop then
// lets the last steps finish, so that its sign-in links work too.
func TestStopAfterTheRecordFinishesTheInstallation(t *testing.T) {
	e := newPackageEnvironment(t)
	target := releaseTarget(t, hostbridge.SourceDeb, "/usr/bin/acme")
	out, _ := e.install(target, "STOP_AT=record")
	if e.read("packages/acme-app") != "ii 2.0\n" || !e.exists("usr/local/lib/desktop-apps/"+target.id+"/app.json") ||
		!strings.Contains(e.read("xdg-mime"), "x-scheme-handler/acme") || !strings.Contains(out, "已安装 2.0") {
		t.Fatalf("package %q, sign-in links %q\n%s", e.read("packages/acme-app"), e.read("xdg-mime"), out)
	}
}

// A package that was on the system before the run is not this run's to
// remove, with a record of the application (an update) or without (installed
// by hand); nor are its source and its files.
func TestStoppedInstallationKeepsAnInstalledPackage(t *testing.T) {
	for _, stop := range []string{"STOP_AT=download", "STOP_AT=unpack", "STOP_AT=configure"} {
		for _, recorded := range []bool{true, false} {
			name := stageName(stop) + " by hand"
			if recorded {
				name = stageName(stop) + " update"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				e := newPackageEnvironment(t)
				chrome := browserPluginTarget(t, "chrome-app")
				e.installed("google-chrome-stable", "usr/bin/google-chrome-stable", "opt/google/chrome/locales/en.pak")
				e.write("etc/apt/sources.list.d/google-chrome.sources", "Types: deb\nURIs: https://dl.google.com/linux/chrome-stable/deb/\n")
				record := "usr/local/lib/desktop-apps/" + chrome.id
				if recorded {
					if err := os.MkdirAll(filepath.Join(e.root, record), 0o755); err != nil {
						t.Fatal(err)
					}
					e.write(record+"/app.json", `{"source":"apt","version":"1.0","package":"google-chrome-stable","vendor_files":["`+e.root+`/etc/apt/sources.list.d/google-chrome.sources"]}`)
				}
				out, err := e.install(chrome, stop, "NEWER=1")
				if err == nil {
					t.Fatalf("the installation went through\n%s", out)
				}
				if e.exists("dpkg-requests") {
					t.Fatalf("dpkg was asked to %s\n%s", e.read("dpkg-requests"), out)
				}
				state := map[string]string{"STOP_AT=download": "ii 1.0\n", "STOP_AT=unpack": "iHR 2.0\n", "STOP_AT=configure": "iU 2.0\n"}[stop]
				if got := e.read("packages/google-chrome-stable"); got != state || !e.exists("var/lib/dpkg/info/google-chrome-stable.list") ||
					!e.exists("etc/apt/sources.list.d/google-chrome.sources") || !e.exists("usr/bin/google-chrome-stable") || e.exists(record+"/app.json") != recorded {
					t.Fatalf("package %q\n%s\n%s", got, e.tree(), out)
				}
				if stop != "STOP_AT=unpack" {
					return
				}
				// dpkg --configure -a of the next operation puts its journal away
				// (apt-bootstrap.sh). The half-installed package stays, and with its
				// own source the same installation completes it.
				_ = os.Remove(filepath.Join(e.root, "var/lib/dpkg/updates/0001"))
				e.mustInstall(chrome)
				if got := e.read("packages/google-chrome-stable"); got != "ii 2.0\n" || e.exists("dpkg-requests") {
					t.Fatalf("package %q after trying again", got)
				}
			})
		}
	}
}

// An installation cut off without a clean-up (the environment was stopped,
// the power was lost) is cleared by the next one, of any application, also
// where the vendor's source is still there or gone.
func TestNextInstallationClearsACutOffOne(t *testing.T) {
	for _, source := range []bool{true, false} {
		for _, next := range []string{"chrome-app", "firefox-app", "Claude Desktop"} {
			name := next + " without its source"
			if source {
				name = next + " with its source"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				e := newPackageEnvironment(t)
				chrome := browserPluginTarget(t, "chrome-app")
				e.write("packages/google-chrome-stable", "iHR 2.0\n")
				e.write("usr/bin/google-chrome-stable.dpkg-new", "half")
				if source {
					e.write("etc/apt/sources.list.d/desktop-app-"+chrome.id+".list", "deb https://dl.google.com/linux/chrome-stable/deb/ stable main\n")
				}
				if next == "Claude Desktop" {
					if out, err := e.installClaudeDesktop(); err != nil || e.read("packages/claude-desktop") != "ii 2.0\n" {
						t.Fatalf("%v\n%s", err, out)
					}
				} else {
					e.mustInstall(browserPluginTarget(t, next))
				}
				if got := e.read("packages/google-chrome-stable"); (got != "") != (next == "chrome-app") || e.exists("usr/bin/google-chrome-stable.dpkg-new") {
					t.Fatalf("package %q\n%s", got, e.tree())
				}
				if record := e.read("usr/local/lib/desktop-apps/" + chrome.id + "/app.json"); next == "chrome-app" && !strings.Contains(record, "google-chrome.sources") {
					t.Fatalf("the vendor's source is not recorded: %s", record)
				}
			})
		}
	}
}

// Cut off after Google's package was configured, an installation leaves its
// own entry beside the package's, which APT refuses together. The next one
// goes by the vendor's.
func TestInstallationWithTwoSourcesGoesByTheVendors(t *testing.T) {
	e := newPackageEnvironment(t)
	chrome := browserPluginTarget(t, "chrome-app")
	own := "etc/apt/sources.list.d/desktop-app-" + chrome.id + ".list"
	e.installed("google-chrome-stable", "usr/bin/google-chrome-stable", "opt/google/chrome/locales/en.pak")
	e.write("etc/apt/sources.list.d/google-chrome.sources", "Types: deb\nURIs: https://dl.google.com/linux/chrome-stable/deb/\n")
	e.write(own, "deb https://dl.google.com/linux/chrome-stable/deb/ stable main\n")
	e.mustInstall(chrome)
	if e.exists(own) || !e.exists("etc/apt/sources.list.d/google-chrome.sources") {
		t.Fatalf("sources:\n%s", e.tree())
	}
	e.mustInstall(browserPluginTarget(t, "firefox-app"))
}

// Claude Desktop's installation by the same rules, up to the last of the
// parts its window needs.
func TestStoppedClaudeDesktopInstallation(t *testing.T) {
	for _, stop := range []string{"STOP_AT=download", "STOP_AT=unpack", "STOP_AT=configure", "STOP_AT=after", "FAIL_AT=after"} {
		t.Run("first "+stageName(stop), func(t *testing.T) {
			t.Parallel()
			e := newPackageEnvironment(t)
			before := e.tree()
			out, err := e.installClaudeDesktop(stop)
			if err == nil {
				t.Fatalf("the installation went through\n%s", out)
			}
			if after := e.tree(); after != before {
				t.Fatalf("the environment has\n%s\n\nbefore it had\n%s\n\n%s", after, before, out)
			}
			if stop == "FAIL_AT=after" && !strings.HasSuffix(strings.TrimSpace(out), "the last step failed") {
				t.Fatalf("the clean-up covers the reason:\n%s", out)
			}
			if stop == "STOP_AT=unpack" {
				e.mustInstall(browserPluginTarget(t, "firefox-app"))
				if out, err := e.installClaudeDesktop(); err != nil || e.read("packages/claude-desktop") != "ii 2.0\n" ||
					!e.exists("etc/apt/sources.list.d/claude-desktop.list") || !e.exists("usr/share/keyrings/claude-desktop-archive-keyring.asc") {
					t.Fatalf("installing it again: %v\n%s", err, out)
				}
			}
		})
	}
	// An update cut off in the unpack stays half installed, and trying again
	// finishes it: the first package command reads its source already.
	t.Run("update", func(t *testing.T) {
		t.Parallel()
		e := newPackageEnvironment(t)
		e.installed("claude-desktop", "usr/bin/claude-desktop")
		e.write("etc/apt/sources.list.d/claude-desktop.list", "deb https://downloads.claude.ai/claude-desktop/apt/stable stable main\n")
		e.write("usr/share/keyrings/claude-desktop-archive-keyring.asc", "key\n")
		if out, err := e.installClaudeDesktop("STOP_AT=unpack", "NEWER=1"); err == nil || e.read("packages/claude-desktop") != "iHR 2.0\n" ||
			!e.exists("etc/apt/sources.list.d/claude-desktop.list") || !e.exists("usr/share/keyrings/claude-desktop-archive-keyring.asc") || e.exists("dpkg-requests") {
			t.Fatalf("the update that was cut off: %v, package %q\n%s", err, e.read("packages/claude-desktop"), out)
		}
		_ = os.Remove(filepath.Join(e.root, "var/lib/dpkg/updates/0001"))
		if out, err := e.installClaudeDesktop(); err != nil || e.read("packages/claude-desktop") != "ii 2.0\n" || e.exists("dpkg-requests") {
			t.Fatalf("trying again: %v, package %q\n%s", err, e.read("packages/claude-desktop"), out)
		}
	})
	// A key that no longer fits the source is replaced on the way: reading the
	// source before that must not end the update.
	t.Run("update with a former key", func(t *testing.T) {
		t.Parallel()
		e := newPackageEnvironment(t)
		e.installed("claude-desktop", "usr/bin/claude-desktop")
		e.write("etc/apt/sources.list.d/claude-desktop.list", "deb https://downloads.claude.ai/claude-desktop/apt/stable stable main\n")
		e.write("usr/share/keyrings/claude-desktop-archive-keyring.asc", "old\n")
		if out, err := e.installClaudeDesktop("NEWER=1"); err != nil || e.read("packages/claude-desktop") != "ii 2.0\n" || strings.Contains(out, "APT_FAILED") {
			t.Fatalf("%v, package %q\n%s", err, e.read("packages/claude-desktop"), out)
		}
	})
}
