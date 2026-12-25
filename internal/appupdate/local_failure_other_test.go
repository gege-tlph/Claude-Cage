//go:build !windows

package appupdate

import "syscall"

const diskFull = syscall.ENOSPC
