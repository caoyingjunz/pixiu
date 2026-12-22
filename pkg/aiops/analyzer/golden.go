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
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	autoscalingv2 "k8s.io/api/autoscaling/v2"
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

// selfSignedCertPEM builds a self-signed ECDSA P-256 certificate for golden
// fixtures. It panics on failure so fixture construction stays terse.
func selfSignedCertPEM(notBefore, notAfter time.Time) []byte {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		panic(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "golden.example.com"},
		DNSNames:     []string{"golden.example.com"},
		NotBefore:    notBefore,
		NotAfter:     notAfter,
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		panic(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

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
		{
			Name: "healthy-empty-snapshot",
			Snapshot: Snapshot{
				Now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
			},
			Expect: []GoldenExpectation{},
		},
		{
			Name: "statefulset-daemonset-critical",
			Snapshot: Snapshot{
				StatefulSets: []appsv1.StatefulSet{
					{
						ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "db-0", Generation: 1},
						Spec:       appsv1.StatefulSetSpec{Replicas: int32Ptr(2)},
						Status: appsv1.StatefulSetStatus{
							ObservedGeneration: 1,
							ReadyReplicas:      0,
							UpdatedReplicas:    0,
							CurrentRevision:    "rev-1",
							UpdateRevision:     "rev-1",
						},
					},
				},
				DaemonSets: []appsv1.DaemonSet{
					{
						ObjectMeta: metav1.ObjectMeta{Namespace: "kube-system", Name: "calico-node", Generation: 1},
						Status: appsv1.DaemonSetStatus{
							ObservedGeneration:     1,
							DesiredNumberScheduled: 4,
							NumberReady:            0,
							UpdatedNumberScheduled: 0,
						},
					},
				},
			},
			Expect: []GoldenExpectation{
				{Kind: "StatefulSet", Namespace: "default", Name: "db-0", Reason: "StatefulSetReplicasNotReady", Severity: SeverityCritical},
				{Kind: "DaemonSet", Namespace: "kube-system", Name: "calico-node", Reason: "DaemonSetReplicasNotReady", Severity: SeverityCritical},
			},
		},
		{
			Name: "workload-rollout-stalled",
			Snapshot: Snapshot{
				StatefulSets: []appsv1.StatefulSet{
					{
						ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "db-2", Generation: 2},
						Spec:       appsv1.StatefulSetSpec{Replicas: int32Ptr(2)},
						Status: appsv1.StatefulSetStatus{
							ObservedGeneration: 2,
							ReadyReplicas:      2,
							UpdatedReplicas:    1,
							CurrentRevision:    "rev-1",
							UpdateRevision:     "rev-2",
						},
					},
				},
				DaemonSets: []appsv1.DaemonSet{
					{
						ObjectMeta: metav1.ObjectMeta{Namespace: "kube-system", Name: "agent-ds", Generation: 1},
						Status: appsv1.DaemonSetStatus{
							ObservedGeneration:     1,
							DesiredNumberScheduled: 3,
							NumberReady:            3,
							UpdatedNumberScheduled: 2,
						},
					},
					{
						ObjectMeta: metav1.ObjectMeta{Namespace: "kube-system", Name: "edge-ds", Generation: 1},
						Status: appsv1.DaemonSetStatus{
							ObservedGeneration:     1,
							DesiredNumberScheduled: 2,
							NumberReady:            2,
							UpdatedNumberScheduled: 2,
							NumberMisscheduled:     1,
						},
					},
				},
			},
			Expect: []GoldenExpectation{
				{Kind: "StatefulSet", Namespace: "default", Name: "db-2", Reason: "StatefulSetUpdateStalled", Severity: SeverityWarning},
				{Kind: "DaemonSet", Namespace: "kube-system", Name: "agent-ds", Reason: "DaemonSetUpdateStalled", Severity: SeverityWarning},
				{Kind: "DaemonSet", Namespace: "kube-system", Name: "edge-ds", Reason: "DaemonSetMisscheduled", Severity: SeverityWarning},
			},
		},
		{
			Name: "node-version-skew-tie",
			Snapshot: Snapshot{
				Nodes: []corev1.Node{
					{ObjectMeta: objectMeta("", "node-old"), Status: corev1.NodeStatus{NodeInfo: corev1.NodeSystemInfo{KubeletVersion: "v1.2.0"}}},
					{ObjectMeta: objectMeta("", "node-new"), Status: corev1.NodeStatus{NodeInfo: corev1.NodeSystemInfo{KubeletVersion: "v1.9.0"}}},
				},
			},
			Expect: []GoldenExpectation{
				{Kind: "Node", Name: "node-old", Reason: "KubeletVersionSkew", Severity: SeverityWarning},
			},
		},
		{
			Name: "ingress-cert-thresholds",
			Snapshot: func() Snapshot {
				now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
				notBefore := now.Add(-365 * 24 * time.Hour)
				rule := func(host string) []networkingv1.IngressRule {
					return []networkingv1.IngressRule{
						{
							Host: host,
							IngressRuleValue: networkingv1.IngressRuleValue{
								HTTP: &networkingv1.HTTPIngressRuleValue{
									Paths: []networkingv1.HTTPIngressPath{
										{
											Path:     "/",
											PathType: &pathTypePrefix,
											Backend: networkingv1.IngressBackend{
												Service: &networkingv1.IngressServiceBackend{Name: "web-svc"},
											},
										},
									},
								},
							},
						},
					}
				}
				return Snapshot{
					Now: now,
					Services: []corev1.Service{
						{ObjectMeta: objectMeta("default", "web-svc")},
					},
					Ingresses: []networkingv1.Ingress{
						{
							ObjectMeta: objectMeta("default", "web-ingress"),
							Spec: networkingv1.IngressSpec{
								Rules: rule("app.example.com"),
								TLS: []networkingv1.IngressTLS{
									{SecretName: "tls-ok-120d"},
									{SecretName: "tls-ok-30d12h"},
									{SecretName: "tls-warn-10d"},
									{SecretName: "tls-warn-7d12h"},
									{SecretName: "tls-critical-7d"},
									{SecretName: "tls-expired-1h"},
								},
							},
						},
						{
							ObjectMeta: objectMeta("default", "other-ingress"),
							Spec: networkingv1.IngressSpec{
								Rules: rule("other.example.com"),
								TLS: []networkingv1.IngressTLS{
									{SecretName: "tls-critical-7d"},
								},
							},
						},
					},
					IngressTLSCerts: map[string][]byte{
						"default/tls-ok-120d":     selfSignedCertPEM(notBefore, now.Add(120*24*time.Hour)),
						"default/tls-ok-30d12h":   selfSignedCertPEM(notBefore, now.Add(30*24*time.Hour+12*time.Hour)),
						"default/tls-warn-10d":    selfSignedCertPEM(notBefore, now.Add(10*24*time.Hour)),
						"default/tls-warn-7d12h":  selfSignedCertPEM(notBefore, now.Add(7*24*time.Hour+12*time.Hour)),
						"default/tls-critical-7d": selfSignedCertPEM(notBefore, now.Add(7*24*time.Hour)),
						"default/tls-expired-1h":  selfSignedCertPEM(notBefore, now.Add(-1*time.Hour)),
					},
				}
			}(),
			Expect: []GoldenExpectation{
				{Kind: "Secret", Namespace: "default", Name: "tls-warn-10d", Reason: "IngressCertExpiring", Severity: SeverityWarning},
				{Kind: "Secret", Namespace: "default", Name: "tls-warn-7d12h", Reason: "IngressCertExpiring", Severity: SeverityWarning},
				{Kind: "Secret", Namespace: "default", Name: "tls-critical-7d", Reason: "IngressCertExpiring", Severity: SeverityCritical},
				{Kind: "Secret", Namespace: "default", Name: "tls-expired-1h", Reason: "IngressCertExpired", Severity: SeverityCritical},
			},
		},
		{
			Name: "coredns-hpa-min-replicas",
			Snapshot: Snapshot{
				Deployments: []appsv1.Deployment{
					{
						ObjectMeta: objectMeta("kube-system", "coredns"),
						Spec:       appsv1.DeploymentSpec{Replicas: int32Ptr(1)},
						Status:     appsv1.DeploymentStatus{AvailableReplicas: 1},
					},
				},
				HPAs: []autoscalingv2.HorizontalPodAutoscaler{
					{
						ObjectMeta: objectMeta("kube-system", "coredns-hpa"),
						Spec: autoscalingv2.HorizontalPodAutoscalerSpec{
							ScaleTargetRef: autoscalingv2.CrossVersionObjectReference{Kind: "Deployment", Name: "coredns"},
							MinReplicas:    int32Ptr(2),
						},
						Status: autoscalingv2.HorizontalPodAutoscalerStatus{
							CurrentReplicas: 1,
							DesiredReplicas: 2,
						},
					},
				},
			},
			Expect: []GoldenExpectation{
				{Kind: "Deployment", Namespace: "kube-system", Name: "coredns", Reason: "CoreDNSNotReady", Severity: SeverityWarning},
			},
		},
		{
			Name: "coredns-zero-available",
			Snapshot: Snapshot{
				Deployments: []appsv1.Deployment{
					{
						ObjectMeta: objectMeta("kube-system", "coredns"),
						Spec:       appsv1.DeploymentSpec{Replicas: int32Ptr(2)},
						Status:     appsv1.DeploymentStatus{AvailableReplicas: 0},
					},
				},
			},
			Expect: []GoldenExpectation{
				{Kind: "Deployment", Namespace: "kube-system", Name: "coredns", Reason: "DeploymentUnavailable", Severity: SeverityCritical},
				{Kind: "Deployment", Namespace: "kube-system", Name: "coredns", Reason: "CoreDNSNotReady", Severity: SeverityCritical},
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
