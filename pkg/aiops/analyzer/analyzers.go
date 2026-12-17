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
	"fmt"
	"sort"
	"strings"

	autoscalingv2 "k8s.io/api/autoscaling/v2"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
)

const evidenceMaxRunes = 1200

// PodAnalyzer detects CrashLoopBackOff, ImagePullBackOff, OOMKilled and Pending pods.
type PodAnalyzer struct{}

func (PodAnalyzer) Name() string { return "pod" }

func (PodAnalyzer) Analyze(snapshot *Snapshot) []Issue {
	issues := make([]Issue, 0)
	for i := range snapshot.Pods {
		pod := &snapshot.Pods[i]
		if pod.Status.Phase == corev1.PodSucceeded {
			continue
		}
		seenReasons := make(map[string]bool)
		addIssue := func(reason, severity, evidence string) {
			if seenReasons[reason] {
				return
			}
			seenReasons[reason] = true
			issues = append(issues, Issue{
				Kind:      "Pod",
				Namespace: pod.Namespace,
				Name:      pod.Name,
				Reason:    reason,
				Severity:  severity,
				Evidence:  withEvents(snapshot, "Pod", pod.Namespace, pod.Name, evidence),
			})
		}

		checkStatuses := func(statuses []corev1.ContainerStatus) {
			for _, cs := range statuses {
				if cs.State.Waiting != nil {
					switch cs.State.Waiting.Reason {
					case "CrashLoopBackOff":
						addIssue("CrashLoopBackOff", SeverityCritical,
							fmt.Sprintf("container %s: waiting CrashLoopBackOff (restarts=%d): %s",
								cs.Name, cs.RestartCount, cs.State.Waiting.Message))
					case "ImagePullBackOff", "ErrImagePull":
						addIssue("ImagePullBackOff", SeverityWarning,
							fmt.Sprintf("container %s: waiting %s: %s",
								cs.Name, cs.State.Waiting.Reason, cs.State.Waiting.Message))
					}
				}
				if cs.State.Terminated != nil && cs.State.Terminated.Reason == "OOMKilled" {
					addIssue("OOMKilled", SeverityCritical,
						fmt.Sprintf("container %s: terminated OOMKilled (exitCode=%d, restarts=%d)",
							cs.Name, cs.State.Terminated.ExitCode, cs.RestartCount))
				}
				if cs.LastTerminationState.Terminated != nil && cs.LastTerminationState.Terminated.Reason == "OOMKilled" {
					addIssue("OOMKilled", SeverityCritical,
						fmt.Sprintf("container %s: last termination OOMKilled (exitCode=%d, restarts=%d)",
							cs.Name, cs.LastTerminationState.Terminated.ExitCode, cs.RestartCount))
				}
			}
		}
		checkStatuses(pod.Status.InitContainerStatuses)
		checkStatuses(pod.Status.ContainerStatuses)

		if pod.Status.Phase == corev1.PodPending && len(seenReasons) == 0 {
			evidence := fmt.Sprintf("pod phase is Pending (node=%q)", pod.Spec.NodeName)
			for _, cond := range pod.Status.Conditions {
				if cond.Status != corev1.ConditionTrue && strings.TrimSpace(cond.Message) != "" {
					evidence += fmt.Sprintf("; condition %s=%s: %s", cond.Type, cond.Status, cond.Message)
				}
			}
			for _, cs := range pod.Status.ContainerStatuses {
				if cs.State.Waiting != nil {
					evidence += fmt.Sprintf("; container %s waiting %s: %s", cs.Name, cs.State.Waiting.Reason, cs.State.Waiting.Message)
				}
			}
			addIssue("Pending", SeverityWarning, evidence)
		}
	}
	return issues
}

// DeploymentAnalyzer detects deployments whose available replicas are below desired.
type DeploymentAnalyzer struct{}

func (DeploymentAnalyzer) Name() string { return "deployment" }

func (DeploymentAnalyzer) Analyze(snapshot *Snapshot) []Issue {
	issues := make([]Issue, 0)
	for i := range snapshot.Deployments {
		deploy := &snapshot.Deployments[i]
		desired := int32(1)
		if deploy.Spec.Replicas != nil {
			desired = *deploy.Spec.Replicas
		}
		if desired <= 0 || deploy.Status.AvailableReplicas >= desired {
			continue
		}
		severity := SeverityWarning
		if deploy.Status.AvailableReplicas == 0 {
			severity = SeverityCritical
		}
		evidence := fmt.Sprintf("desired=%d available=%d ready=%d updated=%d unavailable=%d",
			desired, deploy.Status.AvailableReplicas, deploy.Status.ReadyReplicas,
			deploy.Status.UpdatedReplicas, deploy.Status.UnavailableReplicas)
		for _, cond := range deploy.Status.Conditions {
			if cond.Status != corev1.ConditionTrue && strings.TrimSpace(cond.Message) != "" {
				evidence += fmt.Sprintf("; condition %s=%s: %s", cond.Type, cond.Status, cond.Message)
			}
		}
		issues = append(issues, Issue{
			Kind:      "Deployment",
			Namespace: deploy.Namespace,
			Name:      deploy.Name,
			Reason:    "DeploymentUnavailable",
			Severity:  severity,
			Evidence:  withEvents(snapshot, "Deployment", deploy.Namespace, deploy.Name, evidence),
		})
	}
	return issues
}

// NodeAnalyzer detects NotReady nodes and node pressure conditions.
type NodeAnalyzer struct{}

func (NodeAnalyzer) Name() string { return "node" }

func (NodeAnalyzer) Analyze(snapshot *Snapshot) []Issue {
	issues := make([]Issue, 0)
	for i := range snapshot.Nodes {
		node := &snapshot.Nodes[i]
		for _, cond := range node.Status.Conditions {
			switch cond.Type {
			case corev1.NodeReady:
				if cond.Status != corev1.ConditionTrue {
					severity := SeverityWarning
					if cond.Status == corev1.ConditionFalse {
						severity = SeverityCritical
					}
					issues = append(issues, Issue{
						Kind:     "Node",
						Name:     node.Name,
						Reason:   "NodeNotReady",
						Severity: severity,
						Evidence: fmt.Sprintf("condition Ready=%s (reason=%s): %s", cond.Status, cond.Reason, cond.Message),
					})
				}
			case corev1.NodeMemoryPressure:
				if cond.Status == corev1.ConditionTrue {
					issues = append(issues, pressureIssue(node.Name, "MemoryPressure", cond))
				}
			case corev1.NodeDiskPressure:
				if cond.Status == corev1.ConditionTrue {
					issues = append(issues, pressureIssue(node.Name, "DiskPressure", cond))
				}
			case corev1.NodePIDPressure:
				if cond.Status == corev1.ConditionTrue {
					issues = append(issues, pressureIssue(node.Name, "PIDPressure", cond))
				}
			}
		}
	}
	return issues
}

func pressureIssue(nodeName, reason string, cond corev1.NodeCondition) Issue {
	return Issue{
		Kind:     "Node",
		Name:     nodeName,
		Reason:   reason,
		Severity: SeverityWarning,
		Evidence: fmt.Sprintf("condition %s=True (reason=%s): %s", cond.Type, cond.Reason, cond.Message),
	}
}

// PVCAnalyzer detects Pending or Lost persistent volume claims.
type PVCAnalyzer struct{}

func (PVCAnalyzer) Name() string { return "pvc" }

func (PVCAnalyzer) Analyze(snapshot *Snapshot) []Issue {
	issues := make([]Issue, 0)
	for i := range snapshot.PVCs {
		pvc := &snapshot.PVCs[i]
		switch pvc.Status.Phase {
		case corev1.ClaimPending:
			storageClass := ""
			if pvc.Spec.StorageClassName != nil {
				storageClass = *pvc.Spec.StorageClassName
			}
			issues = append(issues, Issue{
				Kind:      "PVC",
				Namespace: pvc.Namespace,
				Name:      pvc.Name,
				Reason:    "PVCPending",
				Severity:  SeverityWarning,
				Evidence: withEvents(snapshot, "PersistentVolumeClaim", pvc.Namespace, pvc.Name,
					fmt.Sprintf("phase=Pending storageClass=%q volumeName=%q", storageClass, pvc.Spec.VolumeName)),
			})
		case corev1.ClaimLost:
			issues = append(issues, Issue{
				Kind:      "PVC",
				Namespace: pvc.Namespace,
				Name:      pvc.Name,
				Reason:    "PVCLost",
				Severity:  SeverityCritical,
				Evidence: withEvents(snapshot, "PersistentVolumeClaim", pvc.Namespace, pvc.Name,
					fmt.Sprintf("phase=Lost volumeName=%q", pvc.Spec.VolumeName)),
			})
		}
	}
	return issues
}

// ServiceAnalyzer detects services that have no ready endpoints.
type ServiceAnalyzer struct{}

func (ServiceAnalyzer) Name() string { return "service" }

func (ServiceAnalyzer) Analyze(snapshot *Snapshot) []Issue {
	issues := make([]Issue, 0)
	endpointMap := make(map[string]*corev1.Endpoints, len(snapshot.Endpoints))
	for i := range snapshot.Endpoints {
		ep := &snapshot.Endpoints[i]
		endpointMap[ep.Namespace+"/"+ep.Name] = ep
	}
	for i := range snapshot.Services {
		svc := &snapshot.Services[i]
		if svc.Spec.Type == corev1.ServiceTypeExternalName {
			continue
		}
		if len(svc.Spec.Selector) == 0 {
			continue
		}
		ready := 0
		if ep, ok := endpointMap[svc.Namespace+"/"+svc.Name]; ok {
			for _, subset := range ep.Subsets {
				ready += len(subset.Addresses)
			}
		}
		if ready > 0 {
			continue
		}
		selectorParts := make([]string, 0, len(svc.Spec.Selector))
		for k, v := range svc.Spec.Selector {
			selectorParts = append(selectorParts, k+"="+v)
		}
		sort.Strings(selectorParts)
		issues = append(issues, Issue{
			Kind:      "Service",
			Namespace: svc.Namespace,
			Name:      svc.Name,
			Reason:    "NoEndpoints",
			Severity:  SeverityWarning,
			Evidence: withEvents(snapshot, "Service", svc.Namespace, svc.Name,
				fmt.Sprintf("service type=%s has 0 ready endpoint addresses (selector: %s)",
					svc.Spec.Type, strings.Join(selectorParts, ","))),
		})
	}
	return issues
}

// IngressAnalyzer detects ingresses with missing backends or TLS issues.
type IngressAnalyzer struct{}

func (IngressAnalyzer) Name() string { return "ingress" }

func (IngressAnalyzer) Analyze(snapshot *Snapshot) []Issue {
	issues := make([]Issue, 0)
	serviceSet := make(map[string]bool, len(snapshot.Services))
	for i := range snapshot.Services {
		svc := &snapshot.Services[i]
		serviceSet[svc.Namespace+"/"+svc.Name] = true
	}
	for i := range snapshot.Ingresses {
		ing := &snapshot.Ingresses[i]
		missingServices := make(map[string]bool)
		backendCount := 0
		hosts := make([]string, 0, len(ing.Spec.Rules))

		checkBackend := func(host, path string, backend networkingv1.IngressBackend) {
			backendCount++
			if backend.Service == nil || backend.Service.Name == "" {
				return
			}
			key := ing.Namespace + "/" + backend.Service.Name
			if !serviceSet[key] && !missingServices[key] {
				missingServices[key] = true
				issues = append(issues, Issue{
					Kind:      "Ingress",
					Namespace: ing.Namespace,
					Name:      ing.Name,
					Reason:    "IngressBackendNotFound",
					Severity:  SeverityWarning,
					Evidence: fmt.Sprintf("host=%q path=%q references service %s which does not exist",
						host, path, backend.Service.Name),
				})
			}
		}

		if ing.Spec.DefaultBackend != nil {
			checkBackend("", "<default>", *ing.Spec.DefaultBackend)
		}
		for _, rule := range ing.Spec.Rules {
			if rule.Host != "" {
				hosts = append(hosts, rule.Host)
			}
			if rule.HTTP == nil {
				continue
			}
			for _, path := range rule.HTTP.Paths {
				checkBackend(rule.Host, path.Path, path.Backend)
			}
		}
		if backendCount == 0 {
			issues = append(issues, Issue{
				Kind:      "Ingress",
				Namespace: ing.Namespace,
				Name:      ing.Name,
				Reason:    "IngressNoBackend",
				Severity:  SeverityWarning,
				Evidence:  "ingress has no rules with backends and no default backend",
			})
		}
		for _, tls := range ing.Spec.TLS {
			if strings.TrimSpace(tls.SecretName) == "" {
				issues = append(issues, Issue{
					Kind:      "Ingress",
					Namespace: ing.Namespace,
					Name:      ing.Name,
					Reason:    "IngressTLSMissingSecret",
					Severity:  SeverityWarning,
					Evidence:  fmt.Sprintf("tls entry hosts=%v does not specify a secretName", tls.Hosts),
				})
				continue
			}
			if snapshot.MissingSecrets[ing.Namespace+"/"+tls.SecretName] {
				issues = append(issues, Issue{
					Kind:      "Ingress",
					Namespace: ing.Namespace,
					Name:      ing.Name,
					Reason:    "IngressTLSSecretNotFound",
					Severity:  SeverityWarning,
					Evidence:  fmt.Sprintf("tls secret %q referenced by hosts=%v does not exist", tls.SecretName, tls.Hosts),
				})
			}
		}
	}
	return issues
}

// HPAAnalyzer detects abnormal HorizontalPodAutoscaler conditions.
type HPAAnalyzer struct{}

func (HPAAnalyzer) Name() string { return "hpa" }

func (HPAAnalyzer) Analyze(snapshot *Snapshot) []Issue {
	issues := make([]Issue, 0)
	for i := range snapshot.HPAs {
		hpa := &snapshot.HPAs[i]
		for _, cond := range hpa.Status.Conditions {
			if cond.Type != autoscalingv2.AbleToScale && cond.Type != autoscalingv2.ScalingActive {
				continue
			}
			if cond.Status == corev1.ConditionTrue {
				continue
			}
			issues = append(issues, Issue{
				Kind:      "HPA",
				Namespace: hpa.Namespace,
				Name:      hpa.Name,
				Reason:    "HPA" + string(cond.Type) + "False",
				Severity:  SeverityWarning,
				Evidence: fmt.Sprintf("condition %s=%s (reason=%s): %s",
					cond.Type, cond.Status, cond.Reason, cond.Message),
			})
		}
		if hpa.Spec.MinReplicas != nil && *hpa.Spec.MinReplicas > 0 &&
			hpa.Status.CurrentReplicas == 0 && hpa.Status.DesiredReplicas > 0 {
			issues = append(issues, Issue{
				Kind:      "HPA",
				Namespace: hpa.Namespace,
				Name:      hpa.Name,
				Reason:    "HPANoReplicas",
				Severity:  SeverityWarning,
				Evidence: fmt.Sprintf("minReplicas=%d desiredReplicas=%d currentReplicas=0",
					*hpa.Spec.MinReplicas, hpa.Status.DesiredReplicas),
			})
		}
	}
	return issues
}

// PDBAnalyzer detects PodDisruptionBudgets that block voluntary disruptions.
type PDBAnalyzer struct{}

func (PDBAnalyzer) Name() string { return "pdb" }

func (PDBAnalyzer) Analyze(snapshot *Snapshot) []Issue {
	issues := make([]Issue, 0)
	for i := range snapshot.PDBs {
		pdb := &snapshot.PDBs[i]
		if pdb.Status.ExpectedPods <= 0 {
			continue
		}
		if pdb.Status.DisruptionsAllowed == 0 && pdb.Status.CurrentHealthy < pdb.Status.DesiredHealthy {
			issues = append(issues, Issue{
				Kind:      "PDB",
				Namespace: pdb.Namespace,
				Name:      pdb.Name,
				Reason:    "PDBDisruptionsBlocked",
				Severity:  SeverityWarning,
				Evidence: fmt.Sprintf("currentHealthy=%d desiredHealthy=%d expectedPods=%d disruptionsAllowed=0",
					pdb.Status.CurrentHealthy, pdb.Status.DesiredHealthy, pdb.Status.ExpectedPods),
			})
		}
	}
	return issues
}

func withEvents(snapshot *Snapshot, kind, namespace, name, evidence string) string {
	messages := make([]string, 0, 2)
	seen := make(map[string]bool)
	for i := range snapshot.Events {
		ev := &snapshot.Events[i]
		if ev.InvolvedObject.Kind != kind || ev.InvolvedObject.Name != name || ev.Namespace != namespace {
			continue
		}
		if ev.Type != corev1.EventTypeWarning {
			continue
		}
		msg := ev.Reason
		if ev.Message != "" {
			msg = ev.Reason + ": " + ev.Message
		}
		if seen[msg] {
			continue
		}
		seen[msg] = true
		messages = append(messages, msg)
		if len(messages) >= 2 {
			break
		}
	}
	if len(messages) > 0 {
		evidence += "; events: " + strings.Join(messages, " | ")
	}
	return truncateRunes(evidence, evidenceMaxRunes)
}

func truncateRunes(text string, max int) string {
	if max <= 0 {
		return ""
	}
	runes := []rune(text)
	if len(runes) <= max {
		return text
	}
	return string(runes[:max])
}
