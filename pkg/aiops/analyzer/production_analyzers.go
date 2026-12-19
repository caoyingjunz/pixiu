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
	"sort"
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
)

const (
	// certWarnDays / certCriticalDays are the remaining-validity thresholds
	// for ingress TLS certificates. 30 days gives a full renewal window;
	// 7 days is treated as urgent.
	certWarnDays     = 30
	certCriticalDays = 7
)

// StatefulSetAnalyzer detects statefulsets whose ready replicas are below desired.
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
		if desired <= 0 || sts.Status.ReadyReplicas >= desired {
			continue
		}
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
	}
	return issues
}

// DaemonSetAnalyzer detects daemonsets with unscheduled or unready pods,
// a standard production check for CNI / log / monitoring agents.
type DaemonSetAnalyzer struct{}

func (DaemonSetAnalyzer) Name() string { return "daemonset" }

func (DaemonSetAnalyzer) Analyze(snapshot *Snapshot) []Issue {
	issues := make([]Issue, 0)
	for i := range snapshot.DaemonSets {
		ds := &snapshot.DaemonSets[i]
		desired := ds.Status.DesiredNumberScheduled
		ready := ds.Status.NumberReady
		if desired <= 0 || ready >= desired {
			continue
		}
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
	// Majority minor is the baseline; tie-break to the lexicographically
	// smallest (oldest) so the report lists nodes that drift away from it.
	baseline := ""
	best := 0
	keys := make([]string, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if counts[k] > best {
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

// IngressCertAnalyzer parses ingress TLS certificates collected from secrets
// and reports those expired or nearing expiry. This needs no host access.
type IngressCertAnalyzer struct{}

func (IngressCertAnalyzer) Name() string { return "ingresscert" }

func (IngressCertAnalyzer) Analyze(snapshot *Snapshot) []Issue {
	// Map each TLS secret to the ingress(es) that reference it.
	refs := make(map[string][]string)
	for i := range snapshot.Ingresses {
		ing := &snapshot.Ingresses[i]
		for _, tls := range ing.Spec.TLS {
			if tls.SecretName == "" {
				continue
			}
			key := ing.Namespace + "/" + tls.SecretName
			refs[key] = append(refs[key], ing.Name)
		}
	}

	now := time.Now()
	issues := make([]Issue, 0)
	for key, pemBytes := range snapshot.IngressTLSCerts {
		cert, err := parseFirstCert(pemBytes)
		if err != nil {
			continue
		}
		days := int(cert.NotAfter.Sub(now).Hours() / 24)
		if days > certWarnDays {
			continue
		}
		severity := SeverityWarning
		reason := "IngressCertExpiring"
		if days < 0 {
			severity = SeverityCritical
			reason = "IngressCertExpired"
		} else if days <= certCriticalDays {
			severity = SeverityCritical
		}
		ingressNames := refs[key]
		sort.Strings(ingressNames)
		issues = append(issues, Issue{
			Kind:      "Ingress",
			Namespace: strings.SplitN(key, "/", 2)[0],
			Name:      strings.Join(ingressNames, ","),
			Reason:    reason,
			Severity:  severity,
			Evidence: fmt.Sprintf("tls secret %s notAfter=%s daysRemaining=%d (ingress: %s)",
				key, cert.NotAfter.UTC().Format(time.RFC3339), days, strings.Join(ingressNames, ",")),
		})
	}
	return issues
}

func parseFirstCert(pemBytes []byte) (*x509.Certificate, error) {
	block, _ := pem.Decode(pemBytes)
	if block == nil {
		return nil, fmt.Errorf("no PEM block found")
	}
	return x509.ParseCertificate(block.Bytes)
}

// CoreDNSAnalyzer checks that CoreDNS has at least two replicas and that all
// of them are ready, a standard high-availability baseline for cluster DNS.
type CoreDNSAnalyzer struct{}

func (CoreDNSAnalyzer) Name() string { return "coredns" }

func (CoreDNSAnalyzer) Analyze(snapshot *Snapshot) []Issue {
	const minCoreDNSReplicas = 2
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
			continue
		}
		if dep.Status.AvailableReplicas < desired {
			issues = append(issues, Issue{
				Kind:      "Deployment",
				Namespace: dep.Namespace,
				Name:      dep.Name,
				Reason:    "CoreDNSNotReady",
				Severity:  SeverityWarning,
				Evidence: fmt.Sprintf("core dns desired=%d available=%d; DNS resolution may be degraded",
					desired, dep.Status.AvailableReplicas),
			})
		}
	}
	return issues
}

// compile-time interface assertions.
var (
	_ Analyzer = StatefulSetAnalyzer{}
	_ Analyzer = DaemonSetAnalyzer{}
	_ Analyzer = NodeVersionAnalyzer{}
	_ Analyzer = IngressCertAnalyzer{}
	_ Analyzer = CoreDNSAnalyzer{}
)

// keep corev1 referenced for potential future typed constants without
// introducing an unused-import build failure on older toolchains.
var _ = corev1.TLSCertKey
