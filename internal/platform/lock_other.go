//go:build !windows

package platform

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

type InstanceLock struct{ file *os.File }

func LockInstance(dir string) (*InstanceLock, error) {
	f, err := os.OpenFile(filepath.Join(dir, ".instance.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, errors.New("приложение уже запущено для этого каталога данных")
	}
	return &InstanceLock{file: f}, nil
}
func (l *InstanceLock) Close() error {
	_ = syscall.Flock(int(l.file.Fd()), syscall.LOCK_UN)
	return l.file.Close()
}
