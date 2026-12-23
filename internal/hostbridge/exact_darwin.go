package hostbridge

import "golang.org/x/sys/unix"

var folderAccess = []int{unix.O_RDONLY, unix.O_SEARCH}
