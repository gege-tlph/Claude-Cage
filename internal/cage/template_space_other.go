//go:build !windows

package cage

import "os"

// TemplateCompression: whether this system can keep the template compressed.
const TemplateCompression = false

// CompressTemplate has nothing to do here.
func CompressTemplate(string) (before, after int64, err error) { return 0, 0, nil }

// HostBytes is the space the file at path counts for.
func HostBytes(_ string, info os.FileInfo) int64 { return info.Size() }
