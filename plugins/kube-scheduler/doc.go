// Package kubescheduler is the kube-scheduler framework adapter.
//
// The framework implementation is behind the k8s build tag. This file keeps
// the module buildable without the Kubernetes dependencies, so CI can run
// gofmt, vet, and tests before the dependency set is added.
package kubescheduler
