package contract

import (
	"regexp"
	"strings"
	"testing"
)

func TestActiveLoopImageMatrixCoversAllComponents(t *testing.T) {
	script := readFixtureFile(t, "hack/build-images.sh")
	for _, want := range []string{
		`"extender|deploy/images/Dockerfile.extender|cmd/gpu-reconcile-scheduler/main.go|${version}"`,
		`"lease-controller|deploy/images/Dockerfile.lease-controller|plugins/kube-scheduler/cmd/lease-controller/main.go|lease-controller-${version}"`,
		`"lease-gate-controller|deploy/images/Dockerfile.lease-gate-controller|plugins/kube-scheduler/cmd/lease-gate-controller/main.go|lease-gate-controller-${version}"`,
		`"collector|deploy/images/Dockerfile.collector|cmd/gpu-reconcile-scheduler/main.go|collector-${version}"`,
		`"dra-driver|deploy/images/Dockerfile.dra-driver|plugins/dra-driver/go.mod|dra-driver-${version}"`,
		"ALLOW_MISSING_DOCKER",
		"CONFIRM_REGISTRY_PUSH",
		"image-digests.tsv",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("hack/build-images.sh is missing %q", want)
		}
	}
	if strings.Contains(script, "Dockerfile.partition") {
		t.Error("hack/build-images.sh references the excluded partition image")
	}

	dockerfiles := map[string][]string{
		"deploy/images/Dockerfile.extender": {
			`LABEL org.opencontainers.image.title="gpu-reconcile-scheduler extender"`,
			`org.opencontainers.image.version="${VERSION}"`,
			`org.opencontainers.image.revision="${REVISION}"`,
			`USER nonroot:nonroot`,
			`ENTRYPOINT ["/usr/local/bin/gpu-reconcile-scheduler", "extender"]`,
		},
		"deploy/images/Dockerfile.lease-controller": {
			`LABEL org.opencontainers.image.title="lease-controller"`,
			`org.opencontainers.image.version="${VERSION}"`,
			`org.opencontainers.image.revision="${REVISION}"`,
			`COPY internal/ internal/`,
			`USER nonroot:nonroot`,
			`ENTRYPOINT ["/usr/local/bin/lease-controller"]`,
		},
		"deploy/images/Dockerfile.lease-gate-controller": {
			`LABEL org.opencontainers.image.title="lease-gate-controller"`,
			`org.opencontainers.image.version="${VERSION}"`,
			`org.opencontainers.image.revision="${REVISION}"`,
			`COPY internal/ internal/`,
			`USER nonroot:nonroot`,
			`ENTRYPOINT ["/usr/local/bin/lease-gate-controller"]`,
		},
		"deploy/images/Dockerfile.collector": {
			`LABEL org.opencontainers.image.title="gpu-reconcile-scheduler collector"`,
			`org.opencontainers.image.version="${VERSION}"`,
			`org.opencontainers.image.revision="${REVISION}"`,
			`USER 65532:65532`,
			`ENTRYPOINT ["/usr/local/bin/gpu-reconcile-scheduler"]`,
		},
		"deploy/images/Dockerfile.dra-driver": {
			`LABEL org.opencontainers.image.title="dra-driver"`,
			`org.opencontainers.image.version="${VERSION}"`,
			`org.opencontainers.image.revision="${REVISION}"`,
			`USER nonroot:nonroot`,
			`ENTRYPOINT ["/usr/local/bin/dra-driver"]`,
		},
	}
	for path, wants := range dockerfiles {
		source := readFixtureFile(t, path)
		for _, want := range wants {
			if !strings.Contains(source, want) {
				t.Errorf("%s is missing %q", path, want)
			}
		}
		for _, arg := range []string{"ARG VERSION=", "ARG REVISION="} {
			if !strings.Contains(source, arg) {
				t.Errorf("%s is missing %q", path, arg)
			}
		}
	}
}

func TestGoreleaserAndBinaryPackagingCoverControllers(t *testing.T) {
	goreleaser := readFixtureFile(t, ".github/goreleaser.yaml")
	for _, want := range []string{
		"id: scheduler",
		"id: lease-controller",
		"id: lease-gate-controller",
		"dir: ./plugins/kube-scheduler",
		"main: ./cmd/lease-controller",
		"main: ./cmd/lease-gate-controller",
		"binary: lease-controller",
		"binary: lease-gate-controller",
	} {
		if !strings.Contains(goreleaser, want) {
			t.Errorf(".github/goreleaser.yaml is missing %q", want)
		}
	}
	script := readFixtureFile(t, "hack/build-binaries.sh")
	for _, want := range []string{
		"./cmd/gpu-reconcile-scheduler",
		"./cmd/lease-controller",
		"./cmd/lease-gate-controller",
		"gpu-reconcile-scheduler_${version}_${os}_${arch}",
		"PLATFORMS",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("hack/build-binaries.sh is missing %q", want)
		}
	}
	assets := readFixtureFile(t, "hack/verify-release-assets.sh")
	for _, want := range []string{
		"hack/build-images.sh --list",
		"image-digests.tsv",
		"hack/verify-image-digests.sh",
		"gpu-reconcile-scheduler",
		"lease-controller",
		"lease-gate-controller",
	} {
		if !strings.Contains(assets, want) {
			t.Errorf("hack/verify-release-assets.sh is missing %q", want)
		}
	}
}

func TestRequiredCIImagesJobBuildsAndSmokeChecksMatrix(t *testing.T) {
	workflow := readFixtureFile(t, ".github/workflows/ci.yml")
	images := yamlBlockAtHeading(t, workflow, "  images:")
	for _, want := range []string{
		"docker/setup-buildx-action@f87e5991a6d7451dcb8d9637bfbc97413f497069",
		"bash hack/build-images.sh",
		"bash hack/verify-images.sh",
		"bash hack/verify-image-digests.sh",
		"bash test/release/run.sh",
		"OUTPUT: load",
		`REQUIRE_DOCKER: "1"`,
		"REVISION: ${{ github.sha }}",
		"actions/upload-artifact@cf430e030ddbb5b0abf93d22962f4752f3646cd9",
		"dist/image-digests.tsv",
		"dist/image-metadata/",
	} {
		if !strings.Contains(images, want) {
			t.Errorf("ci images job is missing %q", want)
		}
	}
	for _, forbidden := range []string{"--push", "docker push", "CONFIRM_REGISTRY_PUSH", "packages: write"} {
		if strings.Contains(images, forbidden) {
			t.Errorf("ci images job must not contain %q", forbidden)
		}
	}
	gate := yamlBlockAtHeading(t, workflow, "  gate:")
	if !strings.Contains(gate, "- images") || !strings.Contains(gate, "IMAGES: ${{ needs.images.result }}") {
		t.Error("ci gate does not depend on the required images job")
	}
	smoke := readFixtureFile(t, "hack/verify-images.sh")
	for _, want := range []string{
		"--list-tags",
		"org.opencontainers.image.version",
		"org.opencontainers.image.revision",
		".Config.User",
		".Config.Entrypoint",
		"-version",
		"version",
		"help",
	} {
		if !strings.Contains(smoke, want) {
			t.Errorf("hack/verify-images.sh is missing %q", want)
		}
	}
}

func TestPublishWorkflowIsOwnerGatedAndDefaultPathsDoNotPush(t *testing.T) {
	publish := readFixtureFile(t, ".github/workflows/publish-images.yml")
	for _, want := range []string{
		"workflow_dispatch:",
		"confirm_publish:",
		"default: dry-run",
		"- dry-run",
		"- publish",
		"if: github.event.inputs.confirm_publish == 'publish'",
		"environment: release",
		"packages: write",
		"OUTPUT: registry",
		"CONFIRM_REGISTRY_PUSH: \"1\"",
		"bash hack/build-images.sh",
		"bash hack/verify-image-digests.sh",
	} {
		if !strings.Contains(publish, want) {
			t.Errorf("publish-images.yml is missing %q", want)
		}
	}
	for _, forbidden := range []string{"\n  push:", "\n  pull_request:", "\n  release:", "\n  schedule:"} {
		if strings.Contains(publish, forbidden) {
			t.Errorf("publish-images.yml must only trigger on manual dispatch, found %q", strings.TrimSpace(forbidden))
		}
	}
	for _, path := range []string{
		".github/workflows/release.yml",
		".github/workflows/release-dry-run.yml",
	} {
		workflow := readFixtureFile(t, path)
		for _, forbidden := range []string{"packages: write", "docker push", "--push", "docker login", "CONFIRM_REGISTRY_PUSH"} {
			if strings.Contains(workflow, forbidden) {
				t.Errorf("%s must not contain %q", path, forbidden)
			}
		}
		if !strings.Contains(workflow, "bash hack/build-images.sh") {
			t.Errorf("%s does not build the full image matrix", path)
		}
		if !strings.Contains(workflow, "bash hack/build-binaries.sh") {
			t.Errorf("%s does not build the full release binary set", path)
		}
		if !strings.Contains(workflow, "bash hack/verify-image-digests.sh") {
			t.Errorf("%s does not verify image digests", path)
		}
	}
	dryRun := readFixtureFile(t, ".github/workflows/release-dry-run.yml")
	if !regexp.MustCompile(`PLATFORMS:\s*linux/amd64`).MatchString(dryRun) {
		t.Error("release-dry-run.yml no longer states its single-platform matrix")
	}
	if !strings.Contains(dryRun, "bash hack/verify-release-sboms.sh") {
		t.Error("release-dry-run.yml does not generate SBOMs for the full matrix")
	}
}

// TestImagePinsCoverDockerfileFrontendsAndBuildManifests guards the Dockerfile
// frontend pins, the collector CA bundle copy without a mutable package index,
// and the expanded image pin guard coverage.
func TestImagePinsCoverDockerfileFrontendsAndBuildManifests(t *testing.T) {
	pinnedSyntax := regexp.MustCompile(`@sha256:[0-9a-f]{64}$`)
	for _, path := range []string{
		"deploy/images/Dockerfile.extender",
		"deploy/images/Dockerfile.partition",
		"deploy/images/Dockerfile.collector",
		"deploy/images/Dockerfile.lease-controller",
		"deploy/images/Dockerfile.lease-gate-controller",
		"experiments/single-node/Dockerfile.baseline",
		"experiments/single-node/Dockerfile.probe",
	} {
		source := readFixtureFile(t, path)
		for _, line := range strings.Split(source, "\n") {
			trimmed := strings.TrimSpace(line)
			if !strings.HasPrefix(trimmed, "# syntax=") {
				continue
			}
			reference := strings.TrimSpace(strings.TrimPrefix(trimmed, "# syntax="))
			if !pinnedSyntax.MatchString(reference) {
				t.Errorf("%s has an unpinned syntax frontend: %q", path, trimmed)
			}
		}
	}
	collector := readFixtureFile(t, "deploy/images/Dockerfile.collector")
	if strings.Contains(collector, "apt-get") {
		t.Error("collector Dockerfile must not run apt-get against a mutable package index")
	}
	if !strings.Contains(collector, "COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt") {
		t.Error("collector Dockerfile must copy the CA bundle from the pinned builder stage")
	}
	guard := readFixtureFile(t, "hack/verify-image-pins.sh")
	for _, want := range []string{
		"--root",
		"--self-test",
		"deploy/images/Dockerfile.*",
		"experiments/single-node/Dockerfile.*",
		"deploy/helm/gpu-reconcile-scheduler",
		"deploy/kustomize",
		"SYNTAX_RE",
		"scan_kustomization_images",
		"validate_image_block",
	} {
		if !strings.Contains(guard, want) {
			t.Errorf("hack/verify-image-pins.sh is missing %q", want)
		}
	}
}
