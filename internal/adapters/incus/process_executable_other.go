//go:build !unix

package incus

import "github.com/SLktEx/Hacocoon/internal/core"

func incusProcessExecutable() (string, error) {
	return "", core.ErrUnsupported
}
