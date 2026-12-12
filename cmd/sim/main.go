// Command sim is kept as a compatibility wrapper. New code should use
// "gpu-reconcile-scheduler sim".
package main

import (
	"os"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/internal/cli"
)

func main() {
	os.Exit(cli.Run(append([]string{"sim"}, os.Args[1:]...), os.Stdout, os.Stderr))
}
