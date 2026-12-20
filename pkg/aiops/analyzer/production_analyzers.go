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
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	autoscalingv2 "k8s.io/api/autoscaling/v2"
)

const (
	// certWarnAfter / certCriticalAfter are the remaining-validity thresholds
	// for ingress TLS certificates. 30 days gives a full renewal window;
	// 7 days is treated as urgent.
	certWarnAfter     = 30 * 24 * time.Hour
	certCriticalAfter = 7 * 24 * time.Hour
)

// StatefulSetAnalyzer detects statefulsets whose ready replicas are below
// desired, or whose rolling update is stalled.
type StatefulSetAnalyzer struct{}

func (StatefulSetAnalyzer) Name() string { return "statefulset" }

func (StatefulSetAnalyzer) Analyze(snapshot *Snapshot) []Issue {
	issues := make([]Issue, 0)
	for i := range snapshot.StatefulSets {
		sts := &snapshot.StatefulSets[i]
		desired := int32(1)
		if sts.Spec.Replicas != nil {
			desired = *sts.Spec.Replicas
		}
		if desired <= 0 {
			continue
		}
		if sts.Status.ReadyReplicas < desired {
			severity := SeverityWarning
			if sts.Status.ReadyReplicas == 0 {
				severity = SeverityCritical
			}
			issues = append(issues, Issue{
				Kind:      "StatefulSet",
				Namespace: sts.Namespace,
				Name:      sts.Name,
				Reason:    "StatefulSetReplicasNotReady",
				Severity:  severity,
				Evidence: withEvents(snapshot, "StatefulSet", sts.Namespace, sts.Name,
					fmt.Sprintf("desired=%d ready=%d current=%d updated=%d available=%d",
						desired, sts.Status.ReadyReplicas, sts.Status.CurrentReplicas,
						sts.Status.UpdatedReplicas, sts.Status.AvailableReplicas)),
			})
			continue
		}
		revisionStale := sts.Status.UpdateRevision != "" && sts.Status.CurrentRevision != "" &&
			sts.Status.CurrentRevision != sts.Status.UpdateRevision
		if sts.Generation != sts.Status.ObservedGeneration || sts.Status.UpdatedReplicas < desired || revisionStale {
			issues = append(issues, Issue{
				Kind:      "StatefulSet",
				Namespace: sts.Namespace,
				Name:      sts.Name,
				Reason:    "StatefulSetUpdateStalled",
				Severity:  SeverityWarning,
				Evidence: withEvents(snapshot, "StatefulSet", sts.Namespace, sts.Name,
					fmt.Sprintf("desired=%d ready=%d updated=%d generation=%d observedGeneration=%d currentRevision=%s updateRevision=%s",
						desired, sts.Status.ReadyReplicas, sts.Status.UpdatedReplicas,
						sts.Generation, sts.Status.ObservedGeneration,
						sts.Status.CurrentRevision, sts.Status.UpdateRevision)),
			})
		}
	}
	return issues
}

// DaemonSetAnalyzer detects daemonsets with unscheduled or unready pods,
// mis-scheduled pods, or a stalled rolling update, a standard production check
// for CNI / log / monitoring agents.
type DaemonSetAnalyzer struct{}

func (DaemonSetAnalyzer) Name() string { return "daemonset" }

func (DaemonSetAnalyzer) Analyze(snapshot *Snapshot) []Issue {
	issues := make([]Issue, 0)
	for i := range snapshot.DaemonSets {
		ds := &snapshot.DaemonSets[i]
		desired := ds.Status.DesiredNumberScheduled
		ready := ds.Status.NumberReady
		if ds.Status.NumberMisscheduled > 0 {
			issues = append(issues, Issue{
				Kind:      "DaemonSet",
				Namespace: ds.Namespace,
				Name:      ds.Name,
				Reason:    "DaemonSetMisscheduled",
				Severity:  SeverityWarning,
				Evidence: withEvents(snapshot, "DaemonSet", ds.Namespace, ds.Name,
					fmt.Sprintf("desiredScheduled=%d ready=%d misscheduled=%d available=%d",
						desired, ready, ds.Status.NumberMisscheduled, ds.Status.NumberAvailable)),
			})
		}
		if desired <= 0 {
			continue
		}
		if ready < desired {
			severity := SeverityWarning
			if ready == 0 {
				severity = SeverityCritical
			}
			issues = append(issues, Issue{
				Kind:      "DaemonSet",
				Namespace: ds.Namespace,
				Name:      ds.Name,
				Reason:    "DaemonSetReplicasNotReady",
				Severity:  severity,
				Evidence: withEvents(snapshot, "DaemonSet", ds.Namespace, ds.Name,
					fmt.Sprintf("desiredScheduled=%d ready=%d available=%d missed=%d unavailable=%d",
						desired, ready, ds.Status.NumberAvailable,
						ds.Status.NumberMisscheduled, ds.Status.NumberUnavailable)),
			})
			continue
		}
		if ds.Generation != ds.Status.ObservedGeneration || ds.Status.UpdatedNumberScheduled < desired {
			issues = append(issues, Issue{
				Kind:      "DaemonSet",
				Namespace: ds.Namespace,
				Name:      ds.Name,
				Reason:    "DaemonSetUpdateStalled",
				Severity:  SeverityWarning,
				Evidence: withEvents(snapshot, "DaemonSet", ds.Namespace, ds.Name,
					fmt.Sprintf("desiredScheduled=%d ready=%d updated=%d generation=%d observedGeneration=%d unavailable=%d",
						desired, ready, ds.Status.UpdatedNumberScheduled,
						ds.Generation, ds.Status.ObservedGeneration, ds.Status.NumberUnavailable)),
			})
		}
	}
	return issues
}

// NodeVersionAnalyzer detects kubelet version skew across nodes. Running a
// single minor version is a production readiness baseline; mixed minors risk
// API incompatibilities and are flagged for follow-up upgrade.
type NodeVersionAnalyzer struct{}

func (NodeVersionAnalyzer) Name() string { return "nodeversion" }

func (NodeVersionAnalyzer) Analyze(snapshot *Snapshot) []Issue {
	minorByNode := make(map[string]string, len(snapshot.Nodes))
	counts := make(map[string]int, len(snapshot.Nodes))
	for i := range snapshot.Nodes {
		node := &snapshot.Nodes[i]
		minor := kubeletMinor(node.Status.NodeInfo.KubeletVersion)
		if minor == "" {
			continue
		}
		minorByNode[node.Name] = minor
		counts[minor]++
	}
	if len(counts) < 2 {
		return nil
	}
	// Majority minor is the baseline; on a tie, pick the numerically highest
	// version so older nodes are reported as drifting.
	baseline := ""
	best := 0
	keys := make([]string, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		return compareMinorVersion(keys[i], keys[j]) < 0
	})
	for _, k := range keys {
		if counts[k] >= best {
			best = counts[k]
			baseline = k
		}
	}

	issues := make([]Issue, 0)
	for i := range snapshot.Nodes {
		node := &snapshot.Nodes[i]
		minor, ok := minorByNode[node.Name]
		if !ok || minor == baseline {
			continue
		}
		issues = append(issues, Issue{
			Kind:     "Node",
			Name:     node.Name,
			Reason:   "KubeletVersionSkew",
			Severity: SeverityWarning,
			Evidence: fmt.Sprintf("kubelet=%s (minor %s) differs from baseline minor %s used by %d node(s)",
				node.Status.NodeInfo.KubeletVersion, minor, baseline, best),
		})
	}
	return issues
}

// kubeletMinor extracts the "major.minor" part of a kubelet version string
// such as "v1.35.1" -> "1.35". Returns empty when it cannot be parsed.
func kubeletMinor(version string) string {
	v := strings.TrimPrefix(strings.TrimSpace(version), "v")
	if v == "" {
		return ""
	}
	parts := strings.Split(v, ".")
	if len(parts) < 2 {
		return ""
	}
	if _, err := strconv.Atoi(parts[0]); err != nil {
		return ""
	}
	if _, err := strconv.Atoi(parts[1]); err != nil {
		return ""
	}
	return parts[0] + "." + parts[1]
}

func splitMinor(version string) (int, int, bool) {
	parts := strings.SplitN(version, ".", 2)
	if len(parts) != 2 {
		return 0, 0, false
	}
	major, err := strconv.Atoi(parts[0])
	if err != nil {
		return 0, 0, false
	}
	minor, err := strconv.Atoi(parts[1])
	if err != nil {
		return 0, 0, false
	}
	return major, minor, true
}

// compareMinorVersion compares two "major.minor" strings numerically so that
// "1.9" sorts before "1.10". It falls back to lexicographic comparison when
// either input cannot be parsed.
func compareMinorVersion(a, b string) int {
	amajor, aminor, aok := splitMinor(a)
	bmajor, bminor, bok := splitMinor(b)
	if !aok || !bok {
		return strings.Compare(a, b)
	}
	if amajor != bmajor {
		if amajor < bmajor {
			return -1
		}
		return 1
	}
	if aminor < bminor {
		return -1
	}
	if aminor > bminor {
		return 1
	}
	return 0
}

// IngressCertAnalyzer parses ingress TLS certificates collected from secrets
// and reports those expired or nearing expiry. This needs no host access.
type IngressCertAnalyzer struct{}

func (IngressCertAnalyzer) Name() string { return "ingresscert" }

func (IngressCertAnalyzer) Analyze(snapshot *Snapshot) []Issue {
	// Map each TLS secret to the ingress(es) that reference it.
	refs := make(map[string][]string)
	for i := range snapshot.Ingresses {
		ing := &snapshot.Ingresses[i]
		seen := make(map[string]bool)
		for _, tls := range ing.Spec.TLS {
			if tls.SecretName == "" {
				continue
			}
			key := ing.Namespace + "/" + tls.SecretName
			if seen[key] {
				continue
			}
			seen[key] = true
			refs[key] = append(refs[key], ing.Name)
		}
	}

	now := snapshot.Now
	if now.IsZero() {
		now = time.Now()
	}
	keys := make([]string, 0, len(snapshot.IngressTLSCerts))
	for key := range snapshot.IngressTLSCerts {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	issues := make([]Issue, 0)
	for _, key := range keys {
		cert, err := parseFirstCert(snapshot.IngressTLSCerts[key])
		if err != nil {
			continue
		}
		remaining := cert.NotAfter.Sub(now)
		if remaining >= certWarnAfter {
			continue
		}
		severity := SeverityWarning
		reason := "IngressCertExpiring"
		if remaining <= 0 {
			severity = SeverityCritical
			reason = "IngressCertExpired"
		} else if remaining <= certCriticalAfter {
			severity = SeverityCritical
		}
		ingressNames := append([]string(nil), refs[key]...)
		sort.Strings(ingressNames)
		ingressRef := fmt.Sprintf("ingress: %s", strings.Join(ingressNames, ","))
		if len(ingressNames) == 0 {
			ingressRef = "not referenced by any ingress"
		}
		namespace, name := key, key
		if parts := strings.SplitN(key, "/", 2); len(parts) == 2 {
			namespace, name = parts[0], parts[1]
		}
		daysRemaining := int(math.Floor(remaining.Hours() / 24))
		issues = append(issues, Issue{
			Kind:      "Secret",
			Namespace: namespace,
			Name:      name,
			Reason:    reason,
			Severity:  severity,
			Evidence: fmt.Sprintf("ingress TLS secret %s notAfter=%s daysRemaining=%d (%s)",
				key, cert.NotAfter.UTC().Format(time.RFC3339), daysRemaining, ingressRef),
		})
	}
	return issues
}

func parseFirstCert(pemBytes []byte) (*x509.Certificate, error) {
	block, _ := pem.Decode(pemBytes)
	if block == nil {
		return nil, fmt.Errorf("no PEM block found")
	}
	if block.Type != "CERTIFICATE" {
		return nil, fmt.Errorf("unexpected PEM block type %q", block.Type)
	}
	return x509.ParseCertificate(block.Bytes)
}

// CoreDNSAnalyzer checks that CoreDNS has at least two replicas and that all
// of them are ready, a standard high-availability baseline for cluster DNS.
type CoreDNSAnalyzer struct{}

func (CoreDNSAnalyzer) Name() string { return "coredns" }

func (CoreDNSAnalyzer) Analyze(snapshot *Snapshot) []Issue {
	const minCoreDNSReplicas = 2
	// CoreDNS lives in kube-system; skip namespace-scoped snapshots of other
	// namespaces rather than treating them as "CoreDNS missing".
	if snapshot.Namespace != "" && snapshot.Namespace != "kube-system" {
		return nil
	}
	issues := make([]Issue, 0)
	for i := range snapshot.Deployments {
		dep := &snapshot.Deployments[i]
		if dep.Namespace != "kube-system" {
			continue
		}
		name := dep.Name
		if name != "coredns" && name != "kube-dns" {
			continue
		}
		desired := int32(1)
		if dep.Spec.Replicas != nil {
			desired = *dep.Spec.Replicas
		}
		hpaNote := ""
		if minReplicas := hpaMinReplicas(snapshot.HPAs, dep.Namespace, dep.Name); minReplicas > desired {
			desired = minReplicas
			hpaNote = fmt.Sprintf(" (HPA minReplicas=%d)", minReplicas)
		}
		available := dep.Status.AvailableReplicas
		// CoreDNS availability overlaps with DeploymentAnalyzer's generic
		// DeploymentUnavailable check on purpose: this analyzer adds the HA
		// baseline (>=2 replicas) and DNS-specific context.
		if desired < minCoreDNSReplicas {
			issues = append(issues, Issue{
				Kind:      "Deployment",
				Namespace: dep.Namespace,
				Name:      dep.Name,
				Reason:    "CoreDNSSingleReplica",
				Severity:  SeverityWarning,
				Evidence: fmt.Sprintf("core dns desired=%d below high-availability minimum %d; a single node failure would break cluster DNS",
					desired, minCoreDNSReplicas),
			})
		}
		if available < desired {
			severity := SeverityWarning
			if available == 0 {
				severity = SeverityCritical
			}
			issues = append(issues, Issue{
				Kind:      "Deployment",
				Namespace: dep.Namespace,
				Name:      dep.Name,
				Reason:    "CoreDNSNotReady",
				Severity:  severity,
				Evidence: fmt.Sprintf("core dns desired=%d%s available=%d; DNS resolution may be degraded",
					desired, hpaNote, available),
			})
		}
	}
	return issues
}

// hpaMinReplicas returns the highest minReplicas among HPAs targeting the
// given Deployment, or 0 when none apply.
func hpaMinReplicas(hpas []autoscalingv2.HorizontalPodAutoscaler, namespace, name string) int32 {
	var result int32
	for i := range hpas {
		hpa := &hpas[i]
		if hpa.Namespace != namespace {
			continue
		}
		if !strings.EqualFold(hpa.Spec.ScaleTargetRef.Kind, "Deployment") || hpa.Spec.ScaleTargetRef.Name != name {
			continue
		}
		if hpa.Spec.MinReplicas != nil && *hpa.Spec.MinReplicas > result {
			result = *hpa.Spec.MinReplicas
		}
	}
	return result
}

// compile-time interface assertions.
var (
	_ Analyzer = StatefulSetAnalyzer{}
	_ Analyzer = DaemonSetAnalyzer{}
	_ Analyzer = NodeVersionAnalyzer{}
	_ Analyzer = IngressCertAnalyzer{}
	_ Analyzer = CoreDNSAnalyzer{}
)
