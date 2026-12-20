/*
Copyright 2026 The Pixiu Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

// Package analyzer implements deterministic, rule-based Kubernetes diagnostics
// over structured client-go object snapshots (no kubectl text parsing).
package analyzer

import (
	"context"
	"sort"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	autoscalingv2 "k8s.io/api/autoscaling/v2"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	policyv1 "k8s.io/api/policy/v1"
	"k8s.io/client-go/kubernetes"
)

const (
	SeverityCritical = "critical"
	SeverityWarning  = "warning"
	SeverityInfo     = "info"
)

// Issue is one deterministic diagnostic finding.
type Issue struct {
	Kind      string `json:"kind"`
	Namespace string `json:"namespace,omitempty"`
	Name      string `json:"name"`
	Reason    string `json:"reason"`
	Severity  string `json:"severity"`
	Evidence  string `json:"evidence"`
}

// Snapshot holds the structured Kubernetes objects collected from a cluster.
// Analyzers are pure functions over a snapshot so they can be unit tested
// without a live cluster or fake clientset.
type Snapshot struct {
	Namespace string

	// Now is the reference time for time-based analyzers (e.g. certificate
	// expiry). A zero value means time.Now() should be used.
	Now time.Time

	Pods         []corev1.Pod
	Deployments  []appsv1.Deployment
	StatefulSets []appsv1.StatefulSet
	DaemonSets   []appsv1.DaemonSet
	Nodes        []corev1.Node
	PVCs         []corev1.PersistentVolumeClaim
	Services     []corev1.Service
	Endpoints    []corev1.Endpoints
	Ingresses    []networkingv1.Ingress
	HPAs         []autoscalingv2.HorizontalPodAutoscaler
	PDBs         []policyv1.PodDisruptionBudget
	Events       []corev1.Event

	// MissingSecrets records ingress TLS secrets confirmed absent by the
	// collector, keyed by "<namespace>/<name>".
	MissingSecrets map[string]bool

	// IngressTLSCerts holds the PEM bytes of tls.crt from ingress TLS secrets
	// that do exist, keyed by "<namespace>/<secretName>". It enables
	// certificate-expiry checks without requiring host access.
	IngressTLSCerts map[string][]byte

	// CollectionWarnings records non-fatal problems encountered while collecting
	// the snapshot (e.g. unreadable or malformed ingress TLS secrets). They are
	// surfaced in the diagnostic report summary so missing data is not mistaken
	// for a clean result.
	CollectionWarnings []string
}

// Analyzer inspects a snapshot and returns findings.
type Analyzer interface {
	Name() string
	Analyze(snapshot *Snapshot) []Issue
}

// Registry holds the registered analyzers in deterministic order.
type Registry struct {
	analyzers []Analyzer
}

func NewRegistry(analyzers ...Analyzer) *Registry {
	r := &Registry{}
	for _, a := range analyzers {
		if a != nil {
			r.Register(a)
		}
	}
	return r
}

func (r *Registry) Register(a Analyzer) {
	if a == nil {
		return
	}
	r.analyzers = append(r.analyzers, a)
}

func (r *Registry) Analyzers() []Analyzer {
	return r.analyzers
}

// Analyze runs every registered analyzer and returns a de-duplicated, sorted
// list of issues.
func (r *Registry) Analyze(snapshot *Snapshot) []Issue {
	if snapshot == nil {
		return nil
	}
	seen := make(map[string]struct{})
	issues := make([]Issue, 0)
	for _, a := range r.analyzers {
		for _, issue := range a.Analyze(snapshot) {
			key := issue.Kind + "|" + issue.Namespace + "|" + issue.Name + "|" + issue.Reason
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			issues = append(issues, issue)
		}
	}
	sortIssues(issues)
	return issues
}

func sortIssues(issues []Issue) {
	rank := func(severity string) int {
		switch severity {
		case SeverityCritical:
			return 0
		case SeverityWarning:
			return 1
		default:
			return 2
		}
	}
	sort.SliceStable(issues, func(i, j int) bool {
		if rank(issues[i].Severity) != rank(issues[j].Severity) {
			return rank(issues[i].Severity) < rank(issues[j].Severity)
		}
		if issues[i].Kind != issues[j].Kind {
			return issues[i].Kind < issues[j].Kind
		}
		if issues[i].Namespace != issues[j].Namespace {
			return issues[i].Namespace < issues[j].Namespace
		}
		if issues[i].Name != issues[j].Name {
			return issues[i].Name < issues[j].Name
		}
		return issues[i].Reason < issues[j].Reason
	})
}

var defaultRegistry = NewRegistry(
	PodAnalyzer{},
	DeploymentAnalyzer{},
	StatefulSetAnalyzer{},
	DaemonSetAnalyzer{},
	NodeAnalyzer{},
	NodeVersionAnalyzer{},
	PVCAnalyzer{},
	ServiceAnalyzer{},
	IngressAnalyzer{},
	IngressCertAnalyzer{},
	CoreDNSAnalyzer{},
	HPAAnalyzer{},
	PDBAnalyzer{},
)

// DefaultRegistry returns the registry with all built-in analyzers.
func DefaultRegistry() *Registry {
	return defaultRegistry
}

// Run collects a snapshot from the cluster and executes all analyzers.
func Run(ctx context.Context, k8s kubernetes.Interface, namespace string) ([]Issue, error) {
	snapshot, err := Collect(ctx, k8s, namespace)
	if err != nil {
		return nil, err
	}
	return DefaultRegistry().Analyze(snapshot), nil
}
