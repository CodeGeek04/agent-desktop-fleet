package fleet

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// lockTemplate serializes work on one template: within this process through templateLock, and
// with other processes using the same fleet through a lock file when TemplateLockPath is set.
func (m *Manager) lockTemplate(ctx context.Context, name string) (func(), error) {
	lock := m.templateLock(name)
	lock.Lock()
	if m.TemplateLockPath == "" {
		return lock.Unlock, nil
	}
	file, err := acquireTemplateLock(ctx, m.templateLockFile(name))
	if err != nil {
		lock.Unlock()
		return nil, fmt.Errorf("lock desktop template: %w", err)
	}
	return func() {
		if err := file.Close(); err != nil {
			m.logf(ctx, "release desktop template lock: %v", err)
		}
		lock.Unlock()
	}, nil
}

// templateLockFile returns the lock file for one template machine. The default template uses
// TemplateLockPath itself; other templates get their own file, so building one OS does not
// hold up creates from another.
func (m *Manager) templateLockFile(name string) string {
	if name == TemplateName {
		return m.TemplateLockPath
	}
	return m.TemplateLockPath + "." + name
}

func acquireTemplateLock(ctx context.Context, path string) (*os.File, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	// Keep the lock file: removing it could let two waiters lock different files.
	// The OS releases the lock on close or process exit.
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	for {
		if err := ctx.Err(); err != nil {
			_ = file.Close()
			return nil, err
		}
		locked, err := tryTemplateLock(file)
		if err != nil {
			_ = file.Close()
			return nil, err
		}
		if locked {
			return file, nil
		}
		if err := sleepCtx(ctx, 100*time.Millisecond); err != nil {
			_ = file.Close()
			return nil, err
		}
	}
}
