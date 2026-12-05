// Package deploymenthistory protects Deployment revisions from unsafe deletion.
package deploymenthistory

import (
	"context"
	"fmt"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
)

// DeleteRequest identifies the exact resources reviewed in the confirmation dialog.
type DeleteRequest struct {
	DeploymentUID             string `json:"deploymentUid" binding:"required"`
	DeploymentResourceVersion string `json:"deploymentResourceVersion" binding:"required"`
	ReplicaSetUID             string `json:"replicaSetUid" binding:"required"`
	ReplicaSetResourceVersion string `json:"replicaSetResourceVersion" binding:"required"`
}

func conflict(name, reason string) error {
	return apierrors.NewConflict(schema.GroupResource{Group: "apps", Resource: "replicasets"}, name, fmt.Errorf("%s", reason))
}

func sameTemplate(a, b corev1.PodTemplateSpec) bool {
	left, right := a.DeepCopy(), b.DeepCopy()
	delete(left.Labels, appsv1.DefaultDeploymentUniqueLabelKey)
	delete(right.Labels, appsv1.DefaultDeploymentUniqueLabelKey)
	return equality.Semantic.DeepEqual(left, right)
}

// Delete uses the caller's scoped Kubernetes client. It never upgrades credentials.
// Kubernetes cannot atomically lock a Deployment and ReplicaSet together; rechecks
// and delete preconditions reject changes observed during confirmation/execution.
func Delete(ctx context.Context, client kubernetes.Interface, namespace, deployment, replicaSet string, req DeleteRequest) error {
	if namespace == "" || deployment == "" || replicaSet == "" || req.DeploymentUID == "" || req.DeploymentResourceVersion == "" || req.ReplicaSetUID == "" || req.ReplicaSetResourceVersion == "" {
		return apierrors.NewBadRequest("缺少资源标识或版本，请刷新版本记录后重试")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	deployments := client.AppsV1().Deployments(namespace)
	dep, err := deployments.Get(ctx, deployment, metav1.GetOptions{})
	if err != nil {
		return err
	}
	if string(dep.UID) != req.DeploymentUID || dep.ResourceVersion != req.DeploymentResourceVersion {
		return conflict(replicaSet, "Deployment 已变化，请刷新后重新确认")
	}
	rs, err := client.AppsV1().ReplicaSets(namespace).Get(ctx, replicaSet, metav1.GetOptions{})
	if err != nil {
		return err
	}
	if string(rs.UID) != req.ReplicaSetUID || rs.ResourceVersion != req.ReplicaSetResourceVersion {
		return conflict(replicaSet, "历史版本已变化，请刷新后重新确认")
	}
	owner := metav1.GetControllerOf(rs)
	if owner == nil || owner.APIVersion != "apps/v1" || owner.Kind != "Deployment" || owner.Name != deployment || owner.UID != dep.UID {
		return conflict(replicaSet, "该版本不属于当前 Deployment")
	}
	revision := dep.Annotations["deployment.kubernetes.io/revision"]
	if sameTemplate(dep.Spec.Template, rs.Spec.Template) || (revision != "" && revision == rs.Annotations["deployment.kubernetes.io/revision"]) {
		return conflict(replicaSet, "当前版本不可删除，包括副本数为 0 的当前版本")
	}
	if dep.DeletionTimestamp != nil || dep.Status.ObservedGeneration < dep.Generation {
		return conflict(replicaSet, "Deployment 正在变化，请等待状态稳定后重试")
	}
	if rs.DeletionTimestamp != nil || (rs.Spec.Replicas != nil && *rs.Spec.Replicas > 0) || rs.Status.Replicas > 0 || rs.Status.ReadyReplicas > 0 || rs.Status.AvailableReplicas > 0 {
		return conflict(replicaSet, "该版本仍有副本或正在删除，不可删除")
	}
	// Do not rely on ReplicaSet status alone: it may lag behind live Pods.
	// List all pages and match controller UID, never a name prefix.
	options := metav1.ListOptions{Limit: 500}
	for {
		pods, err := client.CoreV1().Pods(namespace).List(ctx, options)
		if err != nil {
			return err
		} // fail closed if Pod visibility is denied
		for i := range pods.Items {
			pod := &pods.Items[i]
			owner := metav1.GetControllerOf(pod)
			if owner != nil && owner.Kind == "ReplicaSet" && owner.UID == rs.UID && (pod.DeletionTimestamp != nil || (pod.Status.Phase != corev1.PodSucceeded && pod.Status.Phase != corev1.PodFailed)) {
				return conflict(replicaSet, "该版本仍有关联 Pod，不可删除")
			}
		}
		if pods.Continue == "" {
			break
		}
		options.Continue = pods.Continue
	}
	latest, err := deployments.Get(ctx, deployment, metav1.GetOptions{})
	if err != nil {
		return err
	}
	if latest.UID != dep.UID || latest.ResourceVersion != dep.ResourceVersion {
		return conflict(replicaSet, "Deployment 在检查期间已变化，请重新确认")
	}
	uid := types.UID(req.ReplicaSetUID)
	rv := req.ReplicaSetResourceVersion
	propagation := metav1.DeletePropagationBackground
	return client.AppsV1().ReplicaSets(namespace).Delete(ctx, replicaSet, metav1.DeleteOptions{
		Preconditions:     &metav1.Preconditions{UID: &uid, ResourceVersion: &rv},
		PropagationPolicy: &propagation,
	})
}
