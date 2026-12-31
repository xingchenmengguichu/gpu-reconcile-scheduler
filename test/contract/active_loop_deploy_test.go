package contract

import (
	"strings"
	"testing"
)

// TestActiveLoopSchedulerDeploymentManifests pins the optional dedicated
// kube-scheduler profile, extender configuration, security context, and
// minimal cluster permissions for the activeLoop profile.
func TestActiveLoopSchedulerDeploymentManifests(t *testing.T) {
	base := "deploy/scheduler/active-loop/templates/"
	configuration := readFixtureFile(t, base+"scheduler-config.yaml")
	for _, want := range []string{
		"kind: ConfigMap",
		"name: active-loop-scheduler-config",
		"namespace: @@NAMESPACE@@",
		"apiVersion: kubescheduler.config.k8s.io/v1",
		"kind: KubeSchedulerConfiguration",
		"clientConnection:",
		"kubeconfig: /etc/scheduler/kubeconfig",
		"leaderElect: false",
		"schedulerName: gpu-reconcile-scheduler",
		"extenders:",
		"urlPrefix: \"http://@@EXTENDER_SERVICE@@.@@NAMESPACE@@.svc.cluster.local:8080/extender\"",
		"filterVerb: \"filter\"",
		"prioritizeVerb: \"prioritize\"",
		"preemptVerb: \"preempt\"",
		"ignorable: false",
		"managedResources:",
		"name: nvidia.com/gpu",
		"name: nvidia.com/gpumem",
		"ignoredByScheduler: true",
		"tokenFile: /var/run/secrets/kubernetes.io/serviceaccount/token",
		"certificate-authority: /var/run/secrets/kubernetes.io/serviceaccount/ca.crt",
	} {
		if !strings.Contains(configuration, want) {
			t.Errorf("scheduler-config.yaml is missing %q", want)
		}
	}
	if strings.Contains(configuration, "NAMESPACE_PLACEHOLDER") {
		t.Error("scheduler-config.yaml must use generic template placeholders instead of kind fixtures")
	}

	deployment := readFixtureFile(t, base+"scheduler-deployment.yaml")
	for _, want := range []string{
		"name: active-loop-scheduler",
		"namespace: @@NAMESPACE@@",
		"image: @@SCHEDULER_IMAGE@@",
		"--config=/etc/scheduler/config.yaml",
		"--authentication-kubeconfig=/etc/scheduler/kubeconfig",
		"--authorization-kubeconfig=/etc/scheduler/kubeconfig",
		"--leader-elect=false",
		"runAsNonRoot: true",
		"runAsUser: 65532",
		"readOnlyRootFilesystem: true",
		"allowPrivilegeEscalation: false",
		"seccompProfile:",
		"type: RuntimeDefault",
		"drop:",
		"- ALL",
		"name: active-loop-scheduler-config",
		"subPath: config.yaml",
		"subPath: kubeconfig",
	} {
		if !strings.Contains(deployment, want) {
			t.Errorf("scheduler-deployment.yaml is missing %q", want)
		}
	}

	permissions := readFixtureFile(t, base+"scheduler-rbac.yaml")
	for _, want := range []string{
		"kind: ServiceAccount",
		"kind: ClusterRole",
		"kind: ClusterRoleBinding",
		"name: @@SCHEDULER_CLUSTER_ROLE@@",
		"name: @@SCHEDULER_BUILTIN_BINDING@@",
		"namespace: @@NAMESPACE@@",
		"pods/binding",
		"bindings",
		"tokenreviews",
		"subjectaccessreviews",
		"apiGroups: [\"resource.k8s.io\"]",
		"resourceclaims",
		"resourceclaimtemplates",
		"resourceslices",
		"deviceclasses",
		"resourceclaims/status",
		`verbs: ["update", "patch"]`,
		"name: system:kube-scheduler",
	} {
		if !strings.Contains(permissions, want) {
			t.Errorf("scheduler-rbac.yaml is missing %q", want)
		}
	}
	if strings.Contains(permissions, "  - secrets") {
		t.Error("scheduler-rbac.yaml must not grant Secret access")
	}

	readme := readFixtureFile(t, "deploy/scheduler/active-loop/README.md")
	for _, want := range []string{
		"schedulerName: gpu-reconcile-scheduler",
		"http://gpu-reconcile-scheduler.gpu-reconcile-system.svc.cluster.local:8080/extender",
		"--leader-elect=false",
		"resource.k8s.io",
		"system:kube-scheduler",
		"deploy/active-loop/bootstrap.sh",
		"deploy/active-loop/README.md",
		"docs/getting-started/install.md",
		"no HA claim",
		"not\nclaim-grade GPU evidence",
		"DRA profile and external driver",
		"resourceclaims/status",
		"DynamicResources",
		"NVIDIA",
		"--multi-card",
	} {
		if !strings.Contains(readme, want) {
			t.Errorf("deploy/scheduler/active-loop/README.md is missing %q", want)
		}
	}
}

// TestActiveLoopBootstrapPreflightAndDocumentation guards the first-install
// generator, read-only preflight, local tests, and the documentation links
// that connect the generated resources to the Helm install flow.
func TestActiveLoopBootstrapPreflightAndDocumentation(t *testing.T) {
	bootstrap := readFixtureFile(t, "deploy/active-loop/bootstrap.sh")
	for _, want := range []string{
		"set -euo pipefail",
		"bootstrap.sh generate",
		"--scheduler-image",
		"--telemetry-host-path",
		"--telemetry-pvc",
		"--journal-pvc",
		"--webhook-object-selector-label",
		"--skip-scheduler",
		"--multi-card",
		"--device-class",
		"--dra-driver-name",
		"--claim-prefix",
		"--baseline-card",
		"--baseline-file",
		"deviceReleaseBaselines",
		"multiCard",
		"evidence_observer",
		"read_only",
		"callers.json",
		"owner-token",
		"observer-token",
		"reader-token",
		"credentials-secret.yaml",
		"webhook-tls-secret.yaml",
		"values-active-loop.yaml",
		"REPLACE_ME_EXTENDER_DIGEST",
		"svc.cluster.local",
		"chmod 700",
		"chmod 600",
		"openssl",
	} {
		if !strings.Contains(bootstrap, want) {
			t.Errorf("deploy/active-loop/bootstrap.sh is missing %q", want)
		}
	}
	for _, forbidden := range []string{"-----BEGIN ", "PRIVATE KEY-----"} {
		if strings.Contains(bootstrap, forbidden) {
			t.Errorf("deploy/active-loop/bootstrap.sh must not embed %q", forbidden)
		}
	}

	preflight := readFixtureFile(t, "deploy/active-loop/preflight.sh")
	for _, want := range []string{
		"set -euo pipefail",
		"get namespace",
		"get node",
		"get secret",
		"get deployment",
		"get pvc",
		"get crd",
		"get deviceclass",
		"get resourceslices",
		"resourceclaims.resource.k8s.io",
		"deviceclasses.resource.k8s.io",
		"activeLoop.observer.deviceReleaseBaselines",
		"resourceclaims/status",
		"does not validate real NVIDIA DRA",
		"--multi-card",
		"--scheduler-deployment",
		"active-loop-scheduler",
		"UID/GID 65532",
		"manual check required",
		"caBundle",
		"evidence_observer",
		"read_only",
	} {
		if !strings.Contains(preflight, want) {
			t.Errorf("deploy/active-loop/preflight.sh is missing %q", want)
		}
	}
	for _, forbidden := range []string{"$KUBECTL\" apply", "$KUBECTL\" create", "$KUBECTL\" patch", "$KUBECTL\" delete"} {
		if strings.Contains(preflight, forbidden) {
			t.Errorf("deploy/active-loop/preflight.sh must stay read-only; found %q", forbidden)
		}
	}

	tests := readFixtureFile(t, "deploy/active-loop/test.sh")
	for _, want := range []string{
		"fake-bin",
		"openssl x509",
		"-checkhost",
		"preflight",
		"manual check required",
		"not signed by the expected CA",
		"does not cover",
		"not available",
		"--multi-card",
		"--baseline-card",
		"--baseline-file",
		"multi-card preflight",
		"resourceclaims/status",
		"DeviceClass ci-gpu",
		"no ResourceSlice",
		"observer baselines cover",
	} {
		if !strings.Contains(tests, want) {
			t.Errorf("deploy/active-loop/test.sh is missing %q", want)
		}
	}

	install := readFixtureFile(t, "docs/getting-started/install.md")
	for _, want := range []string{
		"deploy/active-loop/bootstrap.sh generate",
		"deploy/active-loop/preflight.sh",
		"deploy/active-loop/README.md",
		"deploy/scheduler/active-loop/README.md",
		"deploy/scheduler/active-loop",
		"UID/GID 65532",
		"gpu-reconcile/webhook-inject",
		"existingClaim",
		"read_only",
		"schedulerName: gpu-reconcile-scheduler",
		"--leader-elect=false",
		"not\nclaim-grade GPU evidence",
		"activeLoop.multiCard.enabled",
		"--multi-card",
		"deviceReleaseBaselines",
		"activeLoop.panel",
		"port-forward service/gpu-reconcile-scheduler-panel",
		"external DRA driver",
		"real NVIDIA DRA",
		"ResourceClaim",
	} {
		if !strings.Contains(install, want) {
			t.Errorf("docs/getting-started/install.md is missing %q", want)
		}
	}
	if strings.Contains(install, "production one-command") || strings.Contains(install, "one-command production") {
		t.Error("docs/getting-started/install.md must not claim a one-command production install")
	}

	extender := readFixtureFile(t, "docs/integrations/kube-scheduler-extender.md")
	for _, want := range []string{
		"## ActiveLoop profile and RBAC",
		"deploy/scheduler/active-loop/README.md",
		"resource.k8s.io",
		"system:kube-scheduler",
		"--leader-elect=false",
		"nvidia.com/gpu",
		"nvidia.com/gpumem",
		"-margin-mib=0",
		"-max-age=30m",
		"resourceclaims/status",
		"DynamicResources",
		"external DRA driver",
		"activeLoop.multiCard.enabled",
		"default off",
		"synthetic kind driver",
	} {
		if !strings.Contains(extender, want) {
			t.Errorf("docs/integrations/kube-scheduler-extender.md is missing %q", want)
		}
	}
	if strings.Contains(extender, "age 0") {
		t.Error("docs/integrations/kube-scheduler-extender.md still describes the old age 0 e2e policy")
	}

	guide := readFixtureFile(t, "deploy/active-loop/README.md")
	for _, want := range []string{
		"bootstrap.sh generate",
		"preflight.sh",
		"deploy/scheduler/active-loop/README.md",
		"docs/getting-started/install.md",
		"UID/GID 65532",
		"existingClaim",
		"evidence_observer",
		"read_only",
		"mode `0700`",
		"mode `0600`",
		"hostPath",
		"--multi-card",
		"--baseline-card",
		"--baseline-file",
		"multiCard",
		"deviceReleaseBaselines",
		"external DRA driver",
		"resourceclaims/status",
		"single-card",
	} {
		if !strings.Contains(guide, want) {
			t.Errorf("deploy/active-loop/README.md is missing %q", want)
		}
	}
}
