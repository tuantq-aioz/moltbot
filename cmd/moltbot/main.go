package main

import (
	"context"
	"os"
)

func main() {
	ctx := context.Background()
	if err := newRootCmd().ExecuteContext(ctx); err != nil {
		// Cobra already printed the error; we just set a non-zero exit code.
		os.Exit(1)
	}
}
