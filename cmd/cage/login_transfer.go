package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/cli"
	"github.com/Lee-xeo/Claude-Cage/internal/containerenv"
	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/vm"
	"github.com/Lee-xeo/Claude-Cage/internal/workbench"
)

// takeTransferToken is what the workbench gave the migration plugin, empty for
// any other caller. What this command starts does not get it.
func takeTransferToken() string {
	token := os.Getenv(workbench.LoginTransferEnv)
	if token != "" {
		os.Unsetenv(workbench.LoginTransferEnv)
	}
	return token
}

type transferGuest interface {
	Get(context.Context, string) (*vm.Instance, error)
	Shell(context.Context, string, vm.ShellOpts) (int, error)
}

// loginTransfer is `cage run` for the migration plugin. A run it does not know
// is refused: the plugin's own program would write sign-ins where nothing reads
// them and say that they are restored. The environment has to be running: it is
// not started here, because it would end with the plugin. The plugin gets its
// reply and the exit status, never what else the environment printed.
func loginTransfer(ctx context.Context, profile, token string, args []string, stdio cli.IO, guest func() (transferGuest, error)) int {
	record, err := workbench.BeginLoginTransfer(profile)
	if err != nil {
		return fail(err)
	}
	refuse := func(code string, err error) int {
		return fail(errors.Join(err, record.Fail(profile, code)))
	}
	command, err := workbench.LoginTransferRun(token, args)
	if err == nil && containerenv.Configured(profile) {
		err = workbench.ErrLoginTransferRefused
	}
	if err != nil {
		return refuse("run_refused", err)
	}
	machine, err := guest()
	if err != nil {
		return refuse("internal", err)
	}
	name := cage.InstanceName(profile, cage.EnvironmentDir(profile))
	if instance, err := machine.Get(ctx, name); err != nil || instance.Status != vm.Running {
		return refuse("not_running", errors.Join(errors.New("the environment is not running; nothing was transferred"), err))
	}
	var output bytes.Buffer
	code, err := machine.Shell(ctx, name, vm.ShellOpts{
		Workdir: "/tmp", Args: command, Stdout: &output, Stderr: stdio.Stderr,
		Stdin: io.MultiReader(strings.NewReader(workbench.LoginTransferProgram()), stdio.Stdin),
	})
	if err != nil {
		return refuse("interrupted", err)
	}
	reply, err := record.Finish(profile, output.Bytes(), code)
	if err != nil {
		return fail(err)
	}
	if record.Result != "ok" {
		diagnostics.Log("error", "command", record.Summary())
	}
	if reply == nil {
		return max(code, 1)
	}
	if _, err := fmt.Fprintf(stdio.Stdout, "%s\n", reply); err != nil {
		return 1
	}
	return 0
}
