// Command artifactmeta writes a strict JSON provenance sidecar for a new
// experiment artifact. It records the artifact SHA-256, the source commit and
// working-tree state, generation time, runner/command, and the Go/OS/CPU
// environment. Historical frozen artifacts are not annotated retroactively.
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/experiments/internal/artifactmeta"
)

func main() {
	root := flag.String("root", ".", "repository or working-tree root")
	artifact := flag.String("artifact", "", "artifact path relative to root (forward slashes)")
	sidecar := flag.String("sidecar", "", "sidecar output path (default <artifact>.meta.json under root)")
	runner := flag.String("runner", "", "experiment package or runner name")
	command := flag.String("command", "", "reproduction command recorded in the sidecar")
	sourceCommit := flag.String("source-commit", "", "explicit source commit (40 lowercase hex or unknown); default detects HEAD")
	workingTree := flag.String("working-tree-state", "", "explicit working-tree state (clean, dirty, or unknown); default detects git status")
	flag.Parse()

	if *artifact == "" {
		fmt.Fprintln(os.Stderr, "artifactmeta: -artifact is required")
		os.Exit(2)
	}
	metadata, err := artifactmeta.Capture(artifactmeta.Options{
		Root:             *root,
		ArtifactPath:     *artifact,
		Runner:           *runner,
		Command:          *command,
		SourceCommit:     *sourceCommit,
		WorkingTreeState: *workingTree,
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "artifactmeta:", err)
		os.Exit(1)
	}
	out := *sidecar
	if out == "" {
		out = filepath.Join(*root, filepath.FromSlash(artifactmeta.SidecarPath(*artifact)))
	}
	if err := artifactmeta.Write(out, metadata); err != nil {
		fmt.Fprintln(os.Stderr, "artifactmeta:", err)
		os.Exit(1)
	}
	fmt.Printf("wrote %s for %s (sha256 %s, source commit %s, working tree %s)\n",
		out, metadata.ArtifactPath, metadata.ArtifactSHA256, metadata.SourceCommit, metadata.WorkingTreeState)
}
