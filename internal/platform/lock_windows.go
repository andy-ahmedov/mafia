//go:build windows

package platform

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

var (
	lockKernel  = syscall.NewLazyDLL("kernel32.dll")
	createMutex = lockKernel.NewProc("CreateMutexW")
	closeHandle = lockKernel.NewProc("CloseHandle")
)

type InstanceLock struct{ handle uintptr }

func LockInstance(dir string) (*InstanceLock, error) {
	normal := strings.ToLower(filepath.Clean(dir))
	hash := sha256.Sum256([]byte(normal))
	name, _ := syscall.UTF16PtrFromString("Local\\MafiaHost-" + hex.EncodeToString(hash[:12]))
	handle, _, err := createMutex.Call(0, 0, uintptr(unsafe.Pointer(name)))
	if handle == 0 {
		return nil, err
	}
	if err == syscall.Errno(183) {
		closeHandle.Call(handle)
		return nil, errors.New("приложение уже запущено для этого каталога данных")
	}
	return &InstanceLock{handle: handle}, nil
}
func (l *InstanceLock) Close() error { closeHandle.Call(l.handle); return nil }
