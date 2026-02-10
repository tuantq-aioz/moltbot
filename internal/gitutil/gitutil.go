package gitutil

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

func Clone(ctx context.Context, url, dir string, depth int) error {
	if url == "" {
		return errors.New("git clone: missing url")
	}
	if dir == "" {
		return errors.New("git clone: missing dir")
	}
	if _, err := os.Stat(dir); err == nil {
		// Already exists; do nothing.
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return err
	}

	args := []string{"clone"}
	if depth > 0 {
		args = append(args, "--depth", fmt.Sprintf("%d", depth))
	}
	args = append(args, url, dir)

	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}
