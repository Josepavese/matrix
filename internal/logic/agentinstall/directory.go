package agentinstall

import (
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/Josepavese/matrix/internal/logic/agentcfg"
	"github.com/Josepavese/matrix/internal/middleware"
)

// ReplaceDirectory populates an isolated sibling and activates it only after
// validation. The previous installation can be restored if activation fails.
func ReplaceDirectory(fs middleware.FS, target string, populate func(string) error, register func() error) (err error) {
	work := filepath.Join(filepath.Dir(target), ".matrix-install-"+rand.Text())
	staging := filepath.Join(work, "next")
	if err := fs.MkdirAll(work, 0o700); err != nil {
		return err
	}
	if err := fs.MkdirAll(staging, 0o755); err != nil {
		return errors.Join(err, fs.RemoveAll(work))
	}
	retain := false
	defer func() {
		if !retain {
			err = errors.Join(err, fs.RemoveAll(work))
		}
	}()
	if err := populate(staging); err != nil {
		return err
	}
	backup := filepath.Join(work, "previous")
	retain, err = swapDirectory(fs, target, staging, backup)
	if err != nil {
		return err
	}
	if err := register(); err != nil {
		if errors.Is(err, agentcfg.ErrInstallationCommitUnknown) {
			retain = true
			return fmt.Errorf("kept installation recovery files at %s: %w", work, err)
		}
		if restoreErr := restoreDirectory(fs, target, staging, backup); restoreErr != nil {
			retain = true
			return errors.Join(err, fmt.Errorf("restore installation from %s: %w", work, restoreErr))
		}
		return err
	}
	return nil
}

func restoreDirectory(fs middleware.FS, target, staging, backup string) error {
	_, statErr := fs.Stat(backup)
	if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
		return statErr
	}
	if err := fs.Rename(target, staging); err != nil {
		return err
	}
	if statErr == nil {
		return fs.Rename(backup, target)
	}
	return nil
}

func swapDirectory(fs middleware.FS, target, staging, backup string) (bool, error) {
	_, statErr := fs.Stat(target)
	if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
		return false, fmt.Errorf("inspect existing agent installation: %w", statErr)
	}
	hadPrevious := statErr == nil
	if hadPrevious {
		if err := fs.Rename(target, backup); err != nil {
			return false, fmt.Errorf("stage existing agent installation: %w", err)
		}
	}
	err := fs.Rename(staging, target)
	if err == nil {
		return false, nil
	}
	activationErr := fmt.Errorf("activate agent installation: %w", err)
	if hadPrevious {
		if err := fs.Rename(backup, target); err != nil {
			return true, errors.Join(activationErr, fmt.Errorf("restore agent installation from %s: %w", backup, err))
		}
	}
	return false, activationErr
}
