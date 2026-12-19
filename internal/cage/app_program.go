package cage

import (
	"bytes"
	"compress/zlib"
	_ "embed"
	"encoding/base64"
	"sync"
)

//go:embed app-program.py
var appProgram string

//go:embed app-program.sh
var appProgramFunction string

// AppProgramScript defines app_program (app-program.sh), the finder of the
// program a plugin desktop application runs, with the finder packed beside
// it: the workbench sends it before its installer and opener.
var AppProgramScript = sync.OnceValue(func() string {
	var packed bytes.Buffer
	w, _ := zlib.NewWriterLevel(&packed, zlib.BestCompression)
	_, _ = w.Write([]byte(appProgram))
	_ = w.Close()
	return "app_program_packed=" + base64.StdEncoding.EncodeToString(packed.Bytes()) + "\n" + appProgramFunction
})

// ClaudeDesktopProgram prints the program Claude Desktop runs and fails when
// its package has none: /usr/bin/claude-desktop, or the one the package now
// starts from its menu entry or puts in /usr/bin (app-program.py). Every
// start, link and check of Claude Desktop goes through it.
const ClaudeDesktopProgram = "/usr/local/libexec/claude-desktop-program"

// claudeDesktopProgramScript installs ClaudeDesktopProgram.
func claudeDesktopProgramScript() string {
	return "sudo install -d -m 0755 /usr/local/libexec\nsudo tee " + ClaudeDesktopProgram + " >/dev/null <<'CAGE_DESKTOP_PROGRAM'\n#!/usr/bin/python3 -I\nimport sys\nsys.argv[1:] = [\"package\", \"claude-desktop\", \"/usr/bin/claude-desktop\"]\n" +
		appProgram + "CAGE_DESKTOP_PROGRAM\nsudo chmod 0755 " + ClaudeDesktopProgram + "\n"
}
