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

package analyzer

import (
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// GoldenExpectation is one issue a golden case must produce.
type GoldenExpectation struct {
	Kind      string
	Namespace string
	Name      string
	Reason    string
	Severity  string
}

// GoldenCase pairs a deterministic Kubernetes snapshot with the exact issues
// the built-in analyzers are expected to report.
type GoldenCase struct {
	Name     string
	Snapshot Snapshot
	Expect   []GoldenExpectation
}

// GoldenResult is the outcome of evaluating one golden case.
type GoldenResult struct {
	Name       string
	Passed     bool
	Missing    []GoldenExpectation
	Unexpected []Issue
	Issues     []Issue
}

func int32Ptr(v int32) *int32 { return &v }

// GoldenCases returns the built-in deterministic analyzer eval cases. They
// never call an LLM and can be run in CI or a temp unit test.
func GoldenCases() []GoldenCase {
	pathTypePrefix := networkingv1.PathTypePrefix
	return []GoldenCase{
		{
			Name: "pod-crashloop-and-oom",
			Snapshot: Snapshot{
				Pods: []corev1.Pod{
					{
						ObjectMeta: objectMeta("default", "api-0"),
						Status: corev1.PodStatus{
							Phase: corev1.PodRunning,
							ContainerStatuses: []corev1.ContainerStatus{
								{
									Name:         "api",
									RestartCount: 7,
									State: corev1.ContainerState{
										Waiting: &corev1.ContainerStateWaiting{
											Reason:  "CrashLoopBackOff",
											Message: "back-off 5m0s restarting failed container",
										},
									},
								},
							},
						},
					},
					{
						ObjectMeta: objectMeta("default", "worker-0"),
						Status: corev1.PodStatus{
							Phase: corev1.PodRunning,
							ContainerStatuses: []corev1.ContainerStatus{
								{
									Name:         "worker",
									RestartCount: 2,
									LastTerminationState: corev1.ContainerState{
										Terminated: &corev1.ContainerStateTerminated{
											Reason:   "OOMKilled",
											ExitCode: 137,
										},
									},
								},
							},
						},
					},
				},
			},
			Expect: []GoldenExpectation{
				{Kind: "Pod", Namespace: "default", Name: "api-0", Reason: "CrashLoopBackOff", Severity: SeverityCritical},
				{Kind: "Pod", Namespace: "default", Name: "worker-0", Reason: "OOMKilled", Severity: SeverityCritical},
			},
		},
		{
			Name: "node-deployment-service",
			Snapshot: Snapshot{
				Nodes: []corev1.Node{
					{
						ObjectMeta: objectMeta("", "worker-1"),
						Status: corev1.NodeStatus{
							Conditions: []corev1.NodeCondition{
								{Type: corev1.NodeReady, Status: corev1.ConditionFalse, Reason: "KubeletNotReady"},
							},
						},
					},
				},
				Deployments: []appsv1.Deployment{
					{
						ObjectMeta: objectMeta("default", "web"),
						Spec:       appsv1.DeploymentSpec{Replicas: int32Ptr(2)},
						Status:     appsv1.DeploymentStatus{AvailableReplicas: 0, UnavailableReplicas: 2},
					},
				},
				Services: []corev1.Service{
					{
						ObjectMeta: objectMeta("default", "web-svc"),
						Spec:       corev1.ServiceSpec{Type: corev1.ServiceTypeClusterIP, Selector: map[string]string{"app": "web"}},
					},
				},
			},
			Expect: []GoldenExpectation{
				{Kind: "Node", Name: "worker-1", Reason: "NodeNotReady", Severity: SeverityCritical},
				{Kind: "Deployment", Namespace: "default", Name: "web", Reason: "DeploymentUnavailable", Severity: SeverityCritical},
				{Kind: "Service", Namespace: "default", Name: "web-svc", Reason: "NoEndpoints", Severity: SeverityWarning},
			},
		},
		{
			Name: "statefulset-daemonset",
			Snapshot: Snapshot{
				StatefulSets: []appsv1.StatefulSet{
					{
						ObjectMeta: objectMeta("default", "db-0"),
						Spec:       appsv1.StatefulSetSpec{Replicas: int32Ptr(3)},
						Status:     appsv1.StatefulSetStatus{ReadyReplicas: 1, CurrentReplicas: 3},
					},
				},
				DaemonSets: []appsv1.DaemonSet{
					{
						ObjectMeta: objectMeta("kube-system", "fluentd"),
						Status:     appsv1.DaemonSetStatus{DesiredNumberScheduled: 5, NumberReady: 3},
					},
				},
			},
			Expect: []GoldenExpectation{
				{Kind: "StatefulSet", Namespace: "default", Name: "db-0", Reason: "StatefulSetReplicasNotReady", Severity: SeverityWarning},
				{Kind: "DaemonSet", Namespace: "kube-system", Name: "fluentd", Reason: "DaemonSetReplicasNotReady", Severity: SeverityWarning},
			},
		},
		{
			Name: "node-version-skew",
			Snapshot: Snapshot{
				Nodes: []corev1.Node{
					{ObjectMeta: objectMeta("", "node-1"), Status: corev1.NodeStatus{NodeInfo: corev1.NodeSystemInfo{KubeletVersion: "v1.35.1"}}},
					{ObjectMeta: objectMeta("", "node-2"), Status: corev1.NodeStatus{NodeInfo: corev1.NodeSystemInfo{KubeletVersion: "v1.35.1"}}},
					{ObjectMeta: objectMeta("", "node-3"), Status: corev1.NodeStatus{NodeInfo: corev1.NodeSystemInfo{KubeletVersion: "v1.33.4"}}},
				},
			},
			Expect: []GoldenExpectation{
				{Kind: "Node", Name: "node-3", Reason: "KubeletVersionSkew", Severity: SeverityWarning},
			},
		},
		{
			Name: "coredns-single-replica",
			Snapshot: Snapshot{
				Deployments: []appsv1.Deployment{
					{
						ObjectMeta: objectMeta("kube-system", "coredns"),
						Spec:       appsv1.DeploymentSpec{Replicas: int32Ptr(1)},
						Status:     appsv1.DeploymentStatus{AvailableReplicas: 1},
					},
				},
			},
			Expect: []GoldenExpectation{
				{Kind: "Deployment", Namespace: "kube-system", Name: "coredns", Reason: "CoreDNSSingleReplica", Severity: SeverityWarning},
			},
		},
		{
			Name: "ingress-pvc",
			Snapshot: Snapshot{
				Services: []corev1.Service{
					{ObjectMeta: objectMeta("default", "web-svc")},
				},
				Ingresses: []networkingv1.Ingress{
					{
						ObjectMeta: objectMeta("default", "web-ingress"),
						Spec: networkingv1.IngressSpec{
							Rules: []networkingv1.IngressRule{
								{
									Host: "app.example.com",
									IngressRuleValue: networkingv1.IngressRuleValue{
										HTTP: &networkingv1.HTTPIngressRuleValue{
											Paths: []networkingv1.HTTPIngressPath{
												{
													Path:     "/",
													PathType: &pathTypePrefix,
													Backend: networkingv1.IngressBackend{
														Service: &networkingv1.IngressServiceBackend{Name: "missing-svc"},
													},
												},
											},
										},
									},
								},
							},
							TLS: []networkingv1.IngressTLS{
								{Hosts: []string{"app.example.com"}, SecretName: "tls-secret"},
							},
						},
					},
				},
				PVCs: []corev1.PersistentVolumeClaim{
					{
						ObjectMeta: objectMeta("default", "data-pvc"),
						Status:     corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimPending},
					},
				},
				MissingSecrets: map[string]bool{"default/tls-secret": true},
			},
			Expect: []GoldenExpectation{
				{Kind: "Ingress", Namespace: "default", Name: "web-ingress", Reason: "IngressBackendNotFound", Severity: SeverityWarning},
				{Kind: "Ingress", Namespace: "default", Name: "web-ingress", Reason: "IngressTLSSecretNotFound", Severity: SeverityWarning},
				{Kind: "PVC", Namespace: "default", Name: "data-pvc", Reason: "PVCPending", Severity: SeverityWarning},
			},
		},
	}
}

// RunGoldenCases evaluates every built-in golden case against the default
// analyzer registry and reports exact-match pass/fail per case.
func RunGoldenCases() []GoldenResult {
	cases := GoldenCases()
	results := make([]GoldenResult, 0, len(cases))
	for _, tc := range cases {
		issues := DefaultRegistry().Analyze(&tc.Snapshot)
		result := GoldenResult{
			Name:   tc.Name,
			Issues: issues,
		}
		matched := make(map[int]bool, len(tc.Expect))
		for _, exp := range tc.Expect {
			found := -1
			for i, issue := range issues {
				if matched[i] {
					continue
				}
				if issue.Kind == exp.Kind && issue.Namespace == exp.Namespace &&
					issue.Name == exp.Name && issue.Reason == exp.Reason &&
					issue.Severity == exp.Severity {
					found = i
					break
				}
			}
			if found < 0 {
				result.Missing = append(result.Missing, exp)
				continue
			}
			matched[found] = true
		}
		for i, issue := range issues {
			if !matched[i] {
				result.Unexpected = append(result.Unexpected, issue)
			}
		}
		result.Passed = len(result.Missing) == 0 && len(result.Unexpected) == 0
		results = append(results, result)
	}
	return results
}

func objectMeta(namespace, name string) metav1.ObjectMeta {
	return metav1.ObjectMeta{Namespace: namespace, Name: name}
}
