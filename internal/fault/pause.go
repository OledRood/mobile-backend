// Package fault provides one-shot pause points for an isolated lab Compose project.
package fault

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"
)

func Pause(ctx context.Context, point, id string) error {
	dir := os.Getenv("ATTACHMENTS_TEST_FAULT_DIR")
	if dir == "" {
		return nil
	}
	base := filepath.Join(dir, point)
	if err := os.Rename(base+".arm", base+".used"); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if err := os.WriteFile(base+".hit", []byte(id+"\n"), 0644); err != nil {
		return err
	}
	wait, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	poll := time.NewTicker(50 * time.Millisecond)
	defer poll.Stop()
	for {
		if _, err := os.Stat(base + ".release"); err == nil {
			return nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		select {
		case <-wait.Done():
			return wait.Err()
		case <-poll.C:
		}
	}
}
