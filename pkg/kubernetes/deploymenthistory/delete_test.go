package deploymenthistory

import (
	"context"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"
)

func fixture() (*appsv1.Deployment, *appsv1.ReplicaSet, DeleteRequest) {
	zero := int32(0)
	dep := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "ns", UID: "dep", ResourceVersion: "10", Generation: 2, Annotations: map[string]string{"deployment.kubernetes.io/revision": "10"}}, Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "web", Image: "new"}}}}}, Status: appsv1.DeploymentStatus{ObservedGeneration: 2}}
	rs := &appsv1.ReplicaSet{ObjectMeta: metav1.ObjectMeta{Name: "old", Namespace: "ns", UID: "rs", ResourceVersion: "20", OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(dep, appsv1.SchemeGroupVersion.WithKind("Deployment"))}}, Spec: appsv1.ReplicaSetSpec{Replicas: &zero, Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "web", Image: "old"}}}}}}
	return dep, rs, DeleteRequest{DeploymentUID: "dep", DeploymentResourceVersion: "10", ReplicaSetUID: "rs", ReplicaSetResourceVersion: "20"}
}

func TestDeleteProtectsCurrentAndActiveRevisions(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*appsv1.Deployment, *appsv1.ReplicaSet, *DeleteRequest)
	}{
		{"same template with zero replicas", func(d *appsv1.Deployment, r *appsv1.ReplicaSet, q *DeleteRequest) {
			r.Spec.Template = *d.Spec.Template.DeepCopy()
			r.Spec.Template.Labels = map[string]string{"pod-template-hash": "abc"}
		}},
		{"current revision even with different template", func(d *appsv1.Deployment, r *appsv1.ReplicaSet, q *DeleteRequest) {
			r.Annotations = map[string]string{"deployment.kubernetes.io/revision": "10"}
		}},
		{"old revision desired replica", func(d *appsv1.Deployment, r *appsv1.ReplicaSet, q *DeleteRequest) { *r.Spec.Replicas = 1 }},
		{"old revision actual replica", func(d *appsv1.Deployment, r *appsv1.ReplicaSet, q *DeleteRequest) { r.Status.Replicas = 1 }},
		{"status lag with ready replica", func(d *appsv1.Deployment, r *appsv1.ReplicaSet, q *DeleteRequest) { r.Status.ReadyReplicas = 1 }},
		{"deleting replica set", func(d *appsv1.Deployment, r *appsv1.ReplicaSet, q *DeleteRequest) {
			now := metav1.Now()
			r.DeletionTimestamp = &now
			r.Finalizers = []string{"hold"}
		}},
		{"unobserved deployment generation", func(d *appsv1.Deployment, r *appsv1.ReplicaSet, q *DeleteRequest) { d.Status.ObservedGeneration = 1 }},
		{"deleting deployment", func(d *appsv1.Deployment, r *appsv1.ReplicaSet, q *DeleteRequest) {
			now := metav1.Now()
			d.DeletionTimestamp = &now
			d.Finalizers = []string{"hold"}
		}},
		{"same name different deployment UID", func(d *appsv1.Deployment, r *appsv1.ReplicaSet, q *DeleteRequest) { r.OwnerReferences[0].UID = "other" }},
		{"not controller owned", func(d *appsv1.Deployment, r *appsv1.ReplicaSet, q *DeleteRequest) {
			no := false
			r.OwnerReferences[0].Controller = &no
		}},
		{"stale deployment UID", func(d *appsv1.Deployment, r *appsv1.ReplicaSet, q *DeleteRequest) { q.DeploymentUID = "other" }},
		{"stale deployment RV", func(d *appsv1.Deployment, r *appsv1.ReplicaSet, q *DeleteRequest) { q.DeploymentResourceVersion = "9" }},
		{"stale replica set UID", func(d *appsv1.Deployment, r *appsv1.ReplicaSet, q *DeleteRequest) { q.ReplicaSetUID = "other" }},
		{"stale replica set RV", func(d *appsv1.Deployment, r *appsv1.ReplicaSet, q *DeleteRequest) { q.ReplicaSetResourceVersion = "19" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d, r, q := fixture()
			tc.mutate(d, r, &q)
			client := fake.NewClientset(d, r)
			err := Delete(context.Background(), client, "ns", "web", "old", q)
			if !apierrors.IsConflict(err) {
				t.Fatalf("expected conflict, got %v", err)
			}
			for _, action := range client.Actions() {
				if action.GetVerb() == "delete" {
					t.Fatal("protected revision was deleted")
				}
			}
		})
	}
}

func TestDeleteRequiresCompleteSnapshot(t *testing.T) {
	for _, field := range []string{"depUID", "depRV", "rsUID", "rsRV"} {
		t.Run(field, func(t *testing.T) {
			d, r, q := fixture()
			switch field {
			case "depUID":
				q.DeploymentUID = ""
			case "depRV":
				q.DeploymentResourceVersion = ""
			case "rsUID":
				q.ReplicaSetUID = ""
			case "rsRV":
				q.ReplicaSetResourceVersion = ""
			}
			client := fake.NewClientset(d, r)
			if err := Delete(context.Background(), client, "ns", "web", "old", q); !apierrors.IsBadRequest(err) {
				t.Fatalf("expected bad request: %v", err)
			}
			if len(client.Actions()) != 0 {
				t.Fatal("missing snapshot should fail before cluster access")
			}
		})
	}
}

func TestDeleteChecksOwnedPodsAndDeletePreconditions(t *testing.T) {
	cases := []struct {
		name        string
		owned       bool
		phase       corev1.PodPhase
		terminating bool
		protected   bool
	}{
		{"live owned pod", true, corev1.PodRunning, false, true},
		{"pending owned pod", true, corev1.PodPending, false, true},
		{"terminating terminal pod", true, corev1.PodSucceeded, true, true},
		{"completed owned pod", true, corev1.PodSucceeded, false, false},
		{"same name prefix foreign UID", false, corev1.PodRunning, false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d, r, q := fixture()
			uid := r.UID
			if !tc.owned {
				uid = types.UID("foreign")
			}
			yes := true
			pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "old-pod", Namespace: "ns", OwnerReferences: []metav1.OwnerReference{{APIVersion: "apps/v1", Kind: "ReplicaSet", Name: "old", UID: uid, Controller: &yes}}}, Status: corev1.PodStatus{Phase: tc.phase}}
			if tc.terminating {
				now := metav1.Now()
				pod.DeletionTimestamp = &now
				pod.Finalizers = []string{"hold"}
			}
			client := fake.NewClientset(d, r, pod)
			deleted := false
			client.PrependReactor("delete", "replicasets", func(action ktesting.Action) (bool, runtime.Object, error) {
				opts := action.(ktesting.DeleteAction).GetDeleteOptions()
				deleted = true
				if opts.Preconditions == nil || opts.Preconditions.UID == nil || string(*opts.Preconditions.UID) != q.ReplicaSetUID || opts.Preconditions.ResourceVersion == nil || *opts.Preconditions.ResourceVersion != q.ReplicaSetResourceVersion {
					t.Fatal("missing exact delete preconditions")
				}
				if opts.PropagationPolicy == nil || *opts.PropagationPolicy != metav1.DeletePropagationBackground {
					t.Fatal("unexpected deletion policy")
				}
				return false, nil, nil
			})
			err := Delete(context.Background(), client, "ns", "web", "old", q)
			if tc.protected {
				if !apierrors.IsConflict(err) || deleted {
					t.Fatalf("expected safe refusal, err=%v deleted=%v", err, deleted)
				}
			} else if err != nil || !deleted {
				t.Fatalf("historical revision should delete, err=%v deleted=%v", err, deleted)
			}
		})
	}
}

func TestDeleteRechecksDeploymentAndHonorsRBAC(t *testing.T) {
	for _, resource := range []string{"deployments", "replicasets", "pods"} {
		t.Run("forbidden "+resource, func(t *testing.T) {
			d, r, q := fixture()
			client := fake.NewClientset(d, r)
			verb := "get"
			if resource == "pods" {
				verb = "list"
			}
			client.PrependReactor(verb, resource, func(ktesting.Action) (bool, runtime.Object, error) {
				return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: resource}, "old", nil)
			})
			if err := Delete(context.Background(), client, "ns", "web", "old", q); !apierrors.IsForbidden(err) {
				t.Fatalf("expected forbidden: %v", err)
			}
			for _, a := range client.Actions() {
				if a.GetVerb() == "delete" {
					t.Fatal("authorization failure must not delete")
				}
			}
		})
	}
	t.Run("deployment changed during pod check", func(t *testing.T) {
		d, r, q := fixture()
		client := fake.NewClientset(d, r)
		reads := 0
		client.PrependReactor("get", "deployments", func(ktesting.Action) (bool, runtime.Object, error) {
			reads++
			result := d.DeepCopy()
			if reads > 1 {
				result.ResourceVersion = "11"
			}
			return true, result, nil
		})
		if err := Delete(context.Background(), client, "ns", "web", "old", q); !apierrors.IsConflict(err) {
			t.Fatalf("expected conflict: %v", err)
		}
		for _, a := range client.Actions() {
			if a.GetVerb() == "delete" {
				t.Fatal("changed deployment must not delete")
			}
		}
	})
	t.Run("Kubernetes rejects changed RS at deletion", func(t *testing.T) {
		d, r, q := fixture()
		client := fake.NewClientset(d, r)
		client.PrependReactor("delete", "replicasets", func(ktesting.Action) (bool, runtime.Object, error) {
			return true, nil, conflict("old", "resource version changed")
		})
		if err := Delete(context.Background(), client, "ns", "web", "old", q); !apierrors.IsConflict(err) {
			t.Fatalf("delete conflict lost: %v", err)
		}
	})
	t.Run("Pod list continuation is checked", func(t *testing.T) {
		d, r, q := fixture()
		client := fake.NewClientset(d, r)
		pages := 0
		yes := true
		client.PrependReactor("list", "pods", func(action ktesting.Action) (bool, runtime.Object, error) {
			pages++
			if pages == 1 {
				return true, &corev1.PodList{ListMeta: metav1.ListMeta{Continue: "next"}}, nil
			}
			if pages != 2 {
				t.Fatal("continuation token missing")
			}
			return true, &corev1.PodList{Items: []corev1.Pod{{ObjectMeta: metav1.ObjectMeta{OwnerReferences: []metav1.OwnerReference{{Kind: "ReplicaSet", UID: r.UID, Controller: &yes}}}}}}, nil
		})
		if err := Delete(context.Background(), client, "ns", "web", "old", q); !apierrors.IsConflict(err) || pages != 2 {
			t.Fatalf("expected paginated Pod protection: %v, pages=%d", err, pages)
		}
	})
}
