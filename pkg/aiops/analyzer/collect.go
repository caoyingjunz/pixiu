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
	"context"
	"fmt"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/klog/v2"
)

const maxCollectedEvents = 1000

// Collect lists the resources needed by the built-in analyzers from a cluster.
// Auxiliary APIs (HPA/PDB) failing are tolerated and logged so diagnostics do
// not break on older clusters.
func Collect(ctx context.Context, k8s kubernetes.Interface, namespace string) (*Snapshot, error) {
	if k8s == nil {
		return nil, fmt.Errorf("kubernetes client is nil")
	}
	snapshot := &Snapshot{
		Namespace:      namespace,
		MissingSecrets: make(map[string]bool),
	}

	listOptions := metav1.ListOptions{}

	pods, err := k8s.CoreV1().Pods(namespace).List(ctx, listOptions)
	if err != nil {
		return nil, fmt.Errorf("list pods: %w", err)
	}
	snapshot.Pods = pods.Items

	deployments, err := k8s.AppsV1().Deployments(namespace).List(ctx, listOptions)
	if err != nil {
		return nil, fmt.Errorf("list deployments: %w", err)
	}
	snapshot.Deployments = deployments.Items

	nodes, err := k8s.CoreV1().Nodes().List(ctx, listOptions)
	if err != nil {
		return nil, fmt.Errorf("list nodes: %w", err)
	}
	snapshot.Nodes = nodes.Items

	pvcs, err := k8s.CoreV1().PersistentVolumeClaims(namespace).List(ctx, listOptions)
	if err != nil {
		return nil, fmt.Errorf("list pvcs: %w", err)
	}
	snapshot.PVCs = pvcs.Items

	services, err := k8s.CoreV1().Services(namespace).List(ctx, listOptions)
	if err != nil {
		return nil, fmt.Errorf("list services: %w", err)
	}
	snapshot.Services = services.Items

	endpoints, err := k8s.CoreV1().Endpoints(namespace).List(ctx, listOptions)
	if err != nil {
		return nil, fmt.Errorf("list endpoints: %w", err)
	}
	snapshot.Endpoints = endpoints.Items

	ingresses, err := k8s.NetworkingV1().Ingresses(namespace).List(ctx, listOptions)
	if err != nil {
		return nil, fmt.Errorf("list ingresses: %w", err)
	}
	snapshot.Ingresses = ingresses.Items

	events, err := k8s.CoreV1().Events(namespace).List(ctx, metav1.ListOptions{Limit: maxCollectedEvents})
	if err != nil {
		klog.Warningf("diagnostic collector failed to list events: %v", err)
	} else {
		snapshot.Events = events.Items
	}

	hpas, err := k8s.AutoscalingV2().HorizontalPodAutoscalers(namespace).List(ctx, listOptions)
	if err != nil {
		klog.V(2).Infof("diagnostic collector skipped hpa list: %v", err)
	} else {
		snapshot.HPAs = hpas.Items
	}

	pdbs, err := k8s.PolicyV1().PodDisruptionBudgets(namespace).List(ctx, listOptions)
	if err != nil {
		klog.V(2).Infof("diagnostic collector skipped pdb list: %v", err)
	} else {
		snapshot.PDBs = pdbs.Items
	}

	// Confirm which ingress TLS secrets are actually missing.
	for i := range ingresses.Items {
		ing := &ingresses.Items[i]
		for _, tls := range ing.Spec.TLS {
			if tls.SecretName == "" {
				continue
			}
			key := ing.Namespace + "/" + tls.SecretName
			if _, seen := snapshot.MissingSecrets[key]; seen {
				continue
			}
			_, getErr := k8s.CoreV1().Secrets(ing.Namespace).Get(ctx, tls.SecretName, metav1.GetOptions{})
			if getErr != nil && apierrors.IsNotFound(getErr) {
				snapshot.MissingSecrets[key] = true
			}
		}
	}
	return snapshot, nil
}
