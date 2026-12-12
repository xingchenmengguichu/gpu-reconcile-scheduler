// Command exporter is kept as a compatibility wrapper. New code should use
// "gpu-reconcile-scheduler exporter".
package main

import (
	"os"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/internal/cli"
)

func main() {
	os.Exit(cli.Run(append([]string{"exporter"}, os.Args[1:]...), os.Stdout, os.Stderr))
}
