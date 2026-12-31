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

package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"

	"github.com/caoyingjunz/pixiu/api/server/httputils"
	"github.com/caoyingjunz/pixiu/pkg/aiops/clusteraccess"
	diagnosticengine "github.com/caoyingjunz/pixiu/pkg/aiops/diagnostic"
	"github.com/caoyingjunz/pixiu/pkg/client"
	controllerutil "github.com/caoyingjunz/pixiu/pkg/controller/util"
	"github.com/caoyingjunz/pixiu/pkg/datasource/query"
	"github.com/caoyingjunz/pixiu/pkg/db"
	"github.com/caoyingjunz/pixiu/pkg/db/model"
	"github.com/caoyingjunz/pixiu/pkg/types"
	"gorm.io/gorm"
)

// RegisterBuiltin registers the builtin read-only tools backed by client-go
// and existing Pixiu controllers/DAOs.
func RegisterBuiltin(reg *Registry, factory db.ShareDaoFactory) error {
	b := &builtin{factory: factory}
	tools := []*Tool{
		{
			Name:        "list_clusters",
			Description: "List Pixiu Kubernetes managed clusters visible to the current user with name, alias, status and version. Permission sub-cluster rows are hidden by default (same as the cluster list page); do not expose internal fields or parameter names in the final answer.",
			InputSchema: ObjectSchema(map[string]interface{}{
				"name":                 strProp("Optional fuzzy cluster name filter."),
				"include_sub_clusters": boolProp("Administrators only. Set to true only when the calling user explicitly asks to include authorized/permission sub-clusters; never pass by default."),
			}, nil),
			Risk:    RiskRead,
			Source:  SourceBuiltin,
			Handler: wrapMapHandler(b.handleListClusters),
		},
		{
			Name:        "query_resources",
			Description: "Query Kubernetes resources in a Pixiu cluster. Common kinds return concise summaries; any other resource or CRD is resolved via discovery and queried with the dynamic client (use kind, plural or short name; optional api_version).",
			InputSchema: ObjectSchema(map[string]interface{}{
				"cluster":        strProp("Pixiu cluster name."),
				"kind":           strProp("Resource kind, plural or short name, for example pods, deployments, services, nodes, virtualservices."),
				"api_version":    strProp("Optional API version filter, for example v1 or apps/v1 (useful for CRDs with multiple versions)."),
				"namespace":      strProp("Optional namespace; empty means all namespaces."),
				"name":           strProp("Optional exact resource name."),
				"label_selector": strProp("Optional Kubernetes label selector."),
				"limit":          intProp("Maximum items to return (default 50, max 500)."),
			}, []string{"cluster", "kind"}),
			Risk:    RiskRead,
			Source:  SourceBuiltin,
			Handler: wrapMapHandler(b.handleQueryResources),
		},
		{
			Name:        "get_pod_logs",
			Description: "Fetch container logs for a pod in a Pixiu cluster.",
			InputSchema: ObjectSchema(map[string]interface{}{
				"cluster":       strProp("Pixiu cluster name."),
				"namespace":     strProp("Pod namespace."),
				"pod":           strProp("Pod name."),
				"container":     strProp("Optional container name; defaults to the first container."),
				"tail_lines":    intProp("Number of tail lines (default 200, max 2000)."),
				"previous":      boolProp("Return logs from the previous terminated container."),
				"timestamps":    boolProp("Include timestamps in logs."),
				"since_seconds": intProp("Only return logs newer than this many seconds."),
			}, []string{"cluster", "namespace", "pod"}),
			Risk:    RiskRead,
			Source:  SourceBuiltin,
			Handler: wrapMapHandler(b.handleGetPodLogs),
		},
		{
			Name:        "get_events",
			Description: "List Kubernetes events in a Pixiu cluster, optionally filtered by namespace, involved object, reason or type.",
			InputSchema: ObjectSchema(map[string]interface{}{
				"cluster":     strProp("Pixiu cluster name."),
				"namespace":   strProp("Optional namespace; empty means all namespaces."),
				"object_name": strProp("Optional involved object name filter."),
				"object_kind": strProp("Optional involved object kind filter."),
				"reason":      strProp("Optional reason filter."),
				"type":        strProp("Optional event type filter (Normal/Warning)."),
				"limit":       intProp("Maximum events to return (default 50, max 500)."),
			}, []string{"cluster"}),
			Risk:    RiskRead,
			Source:  SourceBuiltin,
			Handler: wrapMapHandler(b.handleGetEvents),
		},
		{
			Name:        "query_metrics",
			Description: "Run an instant PromQL query against an accessible Prometheus datasource configured in Pixiu.",
			InputSchema: ObjectSchema(map[string]interface{}{
				"cluster":    strProp("Optional cluster name used to pick a cluster-scoped datasource."),
				"datasource": strProp("Optional datasource name."),
				"expression": strProp("PromQL expression."),
			}, []string{"expression"}),
			Risk:    RiskRead,
			Source:  SourceBuiltin,
			Handler: wrapMapHandler(b.handleQueryMetrics),
		},
		{
			Name:        "query_metrics_range",
			Description: "Run a PromQL range query against an accessible Prometheus datasource to get time-series points for trend/line-chart analysis. Use this instead of query_metrics when the user asks about trends, changes or charts over a time window.",
			InputSchema: ObjectSchema(map[string]interface{}{
				"expression": strProp("PromQL expression."),
				"cluster":    strProp("Optional cluster name used to pick a cluster-scoped datasource."),
				"datasource": strProp("Optional datasource name."),
				"range":      strProp("Lookback duration such as 5m, 15m, 1h (default 5m, max 24h)."),
				"step":       strProp("Sample step duration such as 15s, 30s, 1m (optional; auto adjusted to keep <=24 points per series)."),
				"pod":        strProp("Optional exact pod label filter applied to returned series."),
				"namespace":  strProp("Optional exact namespace label filter applied to returned series."),
				"container":  strProp("Optional exact container label filter applied to returned series."),
			}, []string{"expression"}),
			Risk:    RiskRead,
			Source:  SourceBuiltin,
			Handler: wrapMapHandler(b.handleQueryMetricsRange),
		},
		{
			Name:        "list_alerts",
			Description: "List alert events visible to the current user, optionally filtered by cluster, status, severity or rule.",
			InputSchema: ObjectSchema(map[string]interface{}{
				"cluster":  strProp("Optional cluster name filter."),
				"status":   strProp("Optional status filter: firing, recovered, acked, resolved."),
				"severity": intProp("Optional severity filter (1=info,2=warning,3=critical,4=emergency)."),
				"rule_id":  intProp("Optional alert rule id filter."),
				"limit":    intProp("Maximum events to return (default 50, max 200)."),
			}, nil),
			Risk:    RiskRead,
			Source:  SourceBuiltin,
			Handler: wrapMapHandler(b.handleListAlerts),
		},
		{
			Name:        "describe_change",
			Description: "Describe recent audit changes from Pixiu audit logs, optionally filtered by cluster.",
			InputSchema: ObjectSchema(map[string]interface{}{
				"cluster":       strProp("Optional cluster name filter."),
				"resource_type": strProp("Optional audited resource type filter."),
				"limit":         intProp("Maximum audit records to return (default 20, max 100)."),
			}, nil),
			Risk:    RiskRead,
			Source:  SourceBuiltin,
			Handler: wrapMapHandler(b.handleDescribeChange),
		},
		{
			Name:        "query_logs",
			Description: "Query logs from a configured Pixiu log datasource (Loki, Elasticsearch or VictoriaLogs). Supports namespace/pod/container/keyword and lookback range filters; use get_pod_logs for live Kubernetes pod logs.",
			InputSchema: ObjectSchema(map[string]interface{}{
				"cluster":    strProp("Optional cluster name used to pick a cluster-scoped datasource."),
				"datasource": strProp("Optional log datasource name."),
				"namespace":  strProp("Optional exact namespace filter."),
				"pod":        strProp("Optional exact pod filter."),
				"container":  strProp("Optional exact container filter."),
				"keyword":    strProp("Optional keyword substring filter."),
				"level":      strProp("Optional log level filter: debug/info/warn/error/fatal (comma separated allowed)."),
				"index":      strProp("Optional Elasticsearch index pattern (default all indices)."),
				"range":      strProp("Lookback duration such as 15m, 1h, 6h (default 1h, max 24h; ignored when start/end are provided)."),
				"start":      strProp("Optional absolute start time (RFC3339 or Unix seconds)."),
				"end":        strProp("Optional absolute end time (RFC3339 or Unix seconds; default now)."),
				"limit":      intProp("Maximum log entries to return (default 50, max 200)."),
			}, nil),
			Risk:    RiskRead,
			Source:  SourceBuiltin,
			Handler: wrapMapHandler(b.handleQueryLogs),
		},
		{
			Name:        "run_diagnostic",
			Description: "Run a deterministic AIOps diagnostic on a cluster resource and return structured findings with evidence.",
			InputSchema: ObjectSchema(map[string]interface{}{
				"cluster":   strProp("Pixiu cluster name."),
				"namespace": strProp("Optional namespace."),
				"kind":      strProp("Optional resource kind."),
				"name":      strProp("Optional resource name."),
			}, []string{"cluster"}),
			Risk:    RiskRead,
			Source:  SourceBuiltin,
			Handler: wrapMapHandler(b.handleRunDiagnostic),
		},
		{
			Name:        "list_hosts",
			Description: "List registered hosts in Pixiu visible to the current user with name, IP, cluster and status. Use this first to discover the target host before running host diagnostics.",
			InputSchema: ObjectSchema(map[string]interface{}{
				"name": strProp("Optional fuzzy filter on host name or IP."),
			}, nil),
			Risk:    RiskRead,
			Source:  SourceBuiltin,
			Handler: wrapMapHandler(b.handleListHosts),
		},
		{
			Name:        "exec_host_command",
			Description: "Run a read-only diagnostic command on a registered host to inspect OS, CPU, memory, disk, load, processes, network, services or logs. Supported commands: uname, hostname, uptime, date, who, w, last, free, df, du, lsblk, mount, findmnt, top, ps, pstree, vmstat, iostat, mpstat, sar, pidstat, ss, netstat, ip, ifconfig, ping, traceroute, lsof, getent, id, systemctl, journalctl, dmesg. Use list_hosts first to find the host name or IP.",
			InputSchema: ObjectSchema(map[string]interface{}{
				"host":    strProp("Registered host name or IP from list_hosts."),
				"command": strProp("Single read-only diagnostic command, e.g. 'free -h', 'df -h', 'top -bn1', 'systemctl --failed', 'journalctl -n 50'."),
			}, []string{"host", "command"}),
			Risk:    RiskRead,
			Source:  SourceBuiltin,
			Handler: wrapMapHandler(b.handleExecHostCommand),
		},
	}
	for _, tool := range tools {
		if err := reg.Register(*tool); err != nil {
			return err
		}
	}
	return nil
}

func wrapMapHandler(fn func(ctx context.Context, args map[string]interface{}) (string, error)) func(ctx context.Context, raw json.RawMessage) (any, error) {
	return func(ctx context.Context, raw json.RawMessage) (any, error) {
		args := map[string]interface{}{}
		if len(raw) > 0 && strings.TrimSpace(string(raw)) != "null" {
			if err := json.Unmarshal(raw, &args); err != nil {
				return nil, fmt.Errorf("invalid arguments: %w", err)
			}
		}
		return fn(ctx, args)
	}
}

func notImplementedHandler(name string) func(ctx context.Context, raw json.RawMessage) (any, error) {
	return func(ctx context.Context, raw json.RawMessage) (any, error) {
		return nil, fmt.Errorf("%s is not implemented yet", name)
	}
}

type builtin struct {
	factory db.ShareDaoFactory
}

func (b *builtin) handleListClusters(ctx context.Context, args map[string]interface{}) (string, error) {
	user, err := httputils.GetUserFromContext(ctx)
	if err != nil {
		return "", err
	}
	opts := make([]db.Options, 0, 2)
	if user.Role != model.RoleRoot {
		ids, err := controllerutil.AuthorizedResourceIDs(ctx, b.factory, types.ResourceTypeCluster)
		if err != nil {
			return "", err
		}
		opts = append(opts, db.WithUserOrResourceIDs(user.Id, ids))
	}
	if nameSelector := stringArg(args, "name"); nameSelector != "" {
		opts = append(opts, db.WithNameLike(nameSelector))
	}
	includeSubClusters := boolArg(args, "include_sub_clusters", false)
	isAdmin := user.Role == model.RoleRoot || user.Role == model.RoleAdmin
	if includeSubClusters && !isAdmin {
		return "", fmt.Errorf("include_sub_clusters is only allowed for administrators")
	}
	objects, err := b.factory.Cluster().List(ctx, opts...)
	if err != nil {
		return "", err
	}
	if !includeSubClusters {
		objects = clusteraccess.VisibleClusters(objects)
	}
	items := make([]map[string]interface{}, 0, len(objects))
	for i := range objects {
		cluster := &objects[i]
		items = append(items, map[string]interface{}{
			"id":                 cluster.Id,
			"name":               cluster.Name,
			"alias_name":         cluster.AliasName,
			"status":             clusterStatusString(cluster.ClusterStatus),
			"cluster_type":       cluster.ClusterType,
			"kubernetes_version": cluster.KubernetesVersion,
			"user_id":            cluster.UserId,
			"connect_mode":       cluster.ConnectMode,
			"permission_id":      cluster.PermissionId,
			"owner_reference":    cluster.OwnerReference,
			"is_sub_cluster":     cluster.PermissionId != 0,
		})
	}
	return marshalJSON(map[string]interface{}{
		"count": len(items),
		"items": items,
	})
}

func (b *builtin) handleQueryResources(ctx context.Context, args map[string]interface{}) (string, error) {
	clusterName := stringArg(args, "cluster")
	kind := strings.ToLower(stringArg(args, "kind", "resource"))
	if clusterName == "" {
		return "", fmt.Errorf("cluster is required")
	}
	if kind == "" {
		return "", fmt.Errorf("kind is required")
	}
	namespace := stringArg(args, "namespace")
	apiVersion := stringArg(args, "api_version", "apiVersion")
	name := stringArg(args, "name")
	labelSelector := stringArg(args, "label_selector", "labelSelector")
	limit := intArg(args, "limit", 50)
	if limit <= 0 {
		limit = 50
	}
	if limit > 500 {
		limit = 500
	}

	cs, err := b.getClusterSet(ctx, clusterName)
	if err != nil {
		return "", err
	}

	listOpts := metav1.ListOptions{LabelSelector: labelSelector}
	if name != "" {
		listOpts.FieldSelector = "metadata.name=" + name
	}

	var items []map[string]interface{}
	switch kind {
	case "pod", "pods":
		list, err := cs.Client.CoreV1().Pods(namespace).List(ctx, listOpts)
		if err != nil {
			return "", err
		}
		for i := range list.Items {
			items = append(items, podSummary(&list.Items[i]))
		}
	case "deployment", "deployments":
		list, err := cs.Client.AppsV1().Deployments(namespace).List(ctx, listOpts)
		if err != nil {
			return "", err
		}
		for i := range list.Items {
			items = append(items, deploymentSummary(&list.Items[i]))
		}
	case "statefulset", "statefulsets":
		list, err := cs.Client.AppsV1().StatefulSets(namespace).List(ctx, listOpts)
		if err != nil {
			return "", err
		}
		for i := range list.Items {
			items = append(items, statefulSetSummary(&list.Items[i]))
		}
	case "daemonset", "daemonsets":
		list, err := cs.Client.AppsV1().DaemonSets(namespace).List(ctx, listOpts)
		if err != nil {
			return "", err
		}
		for i := range list.Items {
			items = append(items, daemonSetSummary(&list.Items[i]))
		}
	case "replicaset", "replicasets":
		list, err := cs.Client.AppsV1().ReplicaSets(namespace).List(ctx, listOpts)
		if err != nil {
			return "", err
		}
		for i := range list.Items {
			items = append(items, replicaSetSummary(&list.Items[i]))
		}
	case "service", "services", "svc":
		list, err := cs.Client.CoreV1().Services(namespace).List(ctx, listOpts)
		if err != nil {
			return "", err
		}
		for i := range list.Items {
			items = append(items, serviceSummary(&list.Items[i]))
		}
	case "node", "nodes":
		list, err := cs.Client.CoreV1().Nodes().List(ctx, listOpts)
		if err != nil {
			return "", err
		}
		for i := range list.Items {
			items = append(items, nodeSummary(&list.Items[i]))
		}
	case "namespace", "namespaces":
		list, err := cs.Client.CoreV1().Namespaces().List(ctx, listOpts)
		if err != nil {
			return "", err
		}
		for i := range list.Items {
			items = append(items, map[string]interface{}{
				"name":       list.Items[i].Name,
				"status":     string(list.Items[i].Status.Phase),
				"created_at": timeString(list.Items[i].CreationTimestamp.Time),
			})
		}
	case "job", "jobs":
		list, err := cs.Client.BatchV1().Jobs(namespace).List(ctx, listOpts)
		if err != nil {
			return "", err
		}
		for i := range list.Items {
			items = append(items, jobSummary(&list.Items[i]))
		}
	case "cronjob", "cronjobs":
		list, err := cs.Client.BatchV1().CronJobs(namespace).List(ctx, listOpts)
		if err != nil {
			return "", err
		}
		for i := range list.Items {
			items = append(items, cronJobSummary(&list.Items[i]))
		}
	case "configmap", "configmaps", "cm":
		list, err := cs.Client.CoreV1().ConfigMaps(namespace).List(ctx, listOpts)
		if err != nil {
			return "", err
		}
		for i := range list.Items {
			keys := make([]string, 0, len(list.Items[i].Data))
			for key := range list.Items[i].Data {
				keys = append(keys, key)
			}
			sort.Strings(keys)
			items = append(items, map[string]interface{}{
				"name":       list.Items[i].Name,
				"namespace":  list.Items[i].Namespace,
				"data_count": len(list.Items[i].Data),
				"data_keys":  keys,
				"created_at": timeString(list.Items[i].CreationTimestamp.Time),
			})
		}
	case "serviceaccount", "serviceaccounts", "sa":
		list, err := cs.Client.CoreV1().ServiceAccounts(namespace).List(ctx, listOpts)
		if err != nil {
			return "", err
		}
		for i := range list.Items {
			items = append(items, map[string]interface{}{
				"name":       list.Items[i].Name,
				"namespace":  list.Items[i].Namespace,
				"secrets":    len(list.Items[i].Secrets),
				"created_at": timeString(list.Items[i].CreationTimestamp.Time),
			})
		}
	case "ingress", "ingresses":
		list, err := cs.Client.NetworkingV1().Ingresses(namespace).List(ctx, listOpts)
		if err != nil {
			return "", err
		}
		for i := range list.Items {
			items = append(items, ingressSummary(&list.Items[i]))
		}
	case "pvc", "persistentvolumeclaim", "persistentvolumeclaims":
		list, err := cs.Client.CoreV1().PersistentVolumeClaims(namespace).List(ctx, listOpts)
		if err != nil {
			return "", err
		}
		for i := range list.Items {
			items = append(items, map[string]interface{}{
				"name":          list.Items[i].Name,
				"namespace":     list.Items[i].Namespace,
				"status":        string(list.Items[i].Status.Phase),
				"capacity":      list.Items[i].Status.Capacity.Storage().String(),
				"storage_class": derefString(list.Items[i].Spec.StorageClassName),
				"created_at":    timeString(list.Items[i].CreationTimestamp.Time),
			})
		}
	case "pv", "persistentvolume", "persistentvolumes":
		list, err := cs.Client.CoreV1().PersistentVolumes().List(ctx, listOpts)
		if err != nil {
			return "", err
		}
		for i := range list.Items {
			item := map[string]interface{}{
				"name":          list.Items[i].Name,
				"status":        string(list.Items[i].Status.Phase),
				"capacity":      list.Items[i].Spec.Capacity.Storage().String(),
				"storage_class": list.Items[i].Spec.StorageClassName,
				"created_at":    timeString(list.Items[i].CreationTimestamp.Time),
			}
			if claim := list.Items[i].Spec.ClaimRef; claim != nil {
				item["claim"] = claim.Namespace + "/" + claim.Name
			}
			items = append(items, item)
		}
	case "event", "events":
		list, err := cs.Client.CoreV1().Events(namespace).List(ctx, listOpts)
		if err != nil {
			return "", err
		}
		for i := range list.Items {
			items = append(items, eventSummary(&list.Items[i]))
		}
	default:
		dynItems, dynErr := b.queryResourcesDynamic(ctx, cs, kind, apiVersion, namespace, name, labelSelector, limit)
		if dynErr != nil {
			return "", dynErr
		}
		items = dynItems
	}

	truncated := false
	if len(items) > limit {
		items = items[:limit]
		truncated = true
	}
	return marshalJSON(map[string]interface{}{
		"cluster":   clusterName,
		"kind":      kind,
		"namespace": namespace,
		"count":     len(items),
		"truncated": truncated,
		"items":     items,
	})
}

func (b *builtin) queryResourcesDynamic(
	ctx context.Context,
	cs client.ClusterSet,
	kind, apiVersion, namespace, name, labelSelector string,
	limit int,
) ([]map[string]interface{}, error) {
	lists, err := cs.Client.Discovery().ServerPreferredResources()
	if err != nil && len(lists) == 0 {
		return nil, fmt.Errorf("discovery resources failed: %w", err)
	}
	apiRes, gvr, err := resolveResourceFromLists(lists, kind, apiVersion)
	if err != nil {
		return nil, err
	}

	dyn, err := dynamic.NewForConfig(cs.Config)
	if err != nil {
		return nil, fmt.Errorf("create dynamic client failed: %w", err)
	}
	var res dynamic.ResourceInterface
	if apiRes.Namespaced {
		res = dyn.Resource(gvr).Namespace(namespace)
	} else {
		res = dyn.Resource(gvr)
	}

	items := make([]map[string]interface{}, 0, limit)
	if name != "" {
		if apiRes.Namespaced && namespace == "" {
			return nil, fmt.Errorf("namespace is required to get %s %q by name", kind, name)
		}
		obj, err := res.Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return nil, err
		}
		return append(items, genericObjectSummary(obj)), nil
	}

	list, err := res.List(ctx, metav1.ListOptions{LabelSelector: labelSelector})
	if err != nil {
		return nil, err
	}
	for i := range list.Items {
		if len(items) >= limit {
			break
		}
		items = append(items, genericObjectSummary(&list.Items[i]))
	}
	return items, nil
}

func resolveResourceFromLists(
	lists []*metav1.APIResourceList,
	kind, apiVersion string,
) (*metav1.APIResource, schema.GroupVersionResource, error) {
	normalized := strings.ToLower(strings.TrimSpace(kind))
	apiVersion = strings.TrimSpace(apiVersion)
	if normalized == "" {
		return nil, schema.GroupVersionResource{}, fmt.Errorf("kind is required")
	}
	for _, list := range lists {
		if list == nil {
			continue
		}
		gv, err := schema.ParseGroupVersion(list.GroupVersion)
		if err != nil {
			continue
		}
		if apiVersion != "" && apiVersion != list.GroupVersion && apiVersion != gv.Group {
			continue
		}
		for i := range list.APIResources {
			r := &list.APIResources[i]
			if !apiResourceMatches(r, normalized) {
				continue
			}
			copied := *r
			gvr := schema.GroupVersionResource{Group: gv.Group, Version: gv.Version, Resource: r.Name}
			return &copied, gvr, nil
		}
	}
	return nil, schema.GroupVersionResource{}, fmt.Errorf("resource kind %q not found via discovery (check spelling or api_version)", kind)
}

func apiResourceMatches(r *metav1.APIResource, normalized string) bool {
	if r == nil {
		return false
	}
	if strings.Contains(r.Name, "/") {
		return false
	}
	if strings.EqualFold(r.Name, normalized) || strings.EqualFold(r.Kind, normalized) {
		return true
	}
	if r.SingularName != "" && strings.EqualFold(r.SingularName, normalized) {
		return true
	}
	for _, short := range r.ShortNames {
		if strings.EqualFold(short, normalized) {
			return true
		}
	}
	return false
}

func genericObjectSummary(obj *unstructured.Unstructured) map[string]interface{} {
	summary := map[string]interface{}{
		"name":        obj.GetName(),
		"api_version": obj.GetAPIVersion(),
		"kind":        obj.GetKind(),
		"created_at":  timeString(obj.GetCreationTimestamp().Time),
	}
	if ns := obj.GetNamespace(); ns != "" {
		summary["namespace"] = ns
	}
	if labels := obj.GetLabels(); len(labels) > 0 {
		summary["labels"] = labels
	}
	kindLower := strings.ToLower(obj.GetKind())
	if kindLower == "secret" || kindLower == "configmap" {
		keys := make([]string, 0)
		if data, ok, _ := unstructured.NestedMap(obj.Object, "data"); ok {
			for k := range data {
				keys = append(keys, k)
			}
		}
		if stringData, ok, _ := unstructured.NestedMap(obj.Object, "stringData"); ok {
			for k := range stringData {
				keys = append(keys, k)
			}
		}
		sort.Strings(keys)
		summary["data_count"] = len(keys)
		summary["data_keys"] = keys
		return summary
	}
	if spec, ok, _ := unstructured.NestedMap(obj.Object, "spec"); ok && len(spec) > 0 {
		summary["spec"] = spec
	}
	if status, ok, _ := unstructured.NestedMap(obj.Object, "status"); ok && len(status) > 0 {
		summary["status"] = status
	}
	if obj.Object["data"] != nil {
		summary["data"] = obj.Object["data"]
	}
	return summary
}

func (b *builtin) handleGetPodLogs(ctx context.Context, args map[string]interface{}) (string, error) {
	clusterName := stringArg(args, "cluster")
	namespace := stringArg(args, "namespace")
	podName := stringArg(args, "pod")
	if clusterName == "" || namespace == "" || podName == "" {
		return "", fmt.Errorf("cluster, namespace and pod are required")
	}

	tailLines := intArgKeys(args, 200, "tail_lines", "tailLines")
	if tailLines <= 0 {
		tailLines = 200
	}
	if tailLines > 2000 {
		tailLines = 2000
	}

	cs, err := b.getClusterSet(ctx, clusterName)
	if err != nil {
		return "", err
	}

	container := stringArg(args, "container")
	if container == "" {
		pod, err := cs.Client.CoreV1().Pods(namespace).Get(ctx, podName, metav1.GetOptions{})
		if err != nil {
			return "", err
		}
		if len(pod.Spec.Containers) > 0 {
			container = pod.Spec.Containers[0].Name
		}
	}

	tail := int64(tailLines)
	podLogOptions := &corev1.PodLogOptions{
		Container:  container,
		TailLines:  &tail,
		Previous:   boolArg(args, "previous", false),
		Timestamps: boolArg(args, "timestamps", false),
	}
	if sinceSeconds := intArgKeys(args, 0, "since_seconds", "sinceSeconds"); sinceSeconds > 0 {
		since := int64(sinceSeconds)
		podLogOptions.SinceSeconds = &since
	}

	raw, err := cs.Client.CoreV1().Pods(namespace).GetLogs(podName, podLogOptions).DoRaw(ctx)
	if err != nil {
		return "", err
	}
	return marshalJSON(map[string]interface{}{
		"cluster":   clusterName,
		"namespace": namespace,
		"pod":       podName,
		"container": container,
		"logs":      string(raw),
	})
}

func (b *builtin) handleGetEvents(ctx context.Context, args map[string]interface{}) (string, error) {
	clusterName := stringArg(args, "cluster")
	if clusterName == "" {
		return "", fmt.Errorf("cluster is required")
	}
	namespace := stringArg(args, "namespace")
	objectName := strings.ToLower(stringArg(args, "object_name", "objectName", "name"))
	objectKind := strings.ToLower(stringArg(args, "object_kind", "objectKind", "kind"))
	reason := strings.ToLower(stringArg(args, "reason"))
	eventType := strings.ToLower(stringArg(args, "type"))
	limit := intArg(args, "limit", 50)
	if limit <= 0 {
		limit = 50
	}
	if limit > 500 {
		limit = 500
	}

	cs, err := b.getClusterSet(ctx, clusterName)
	if err != nil {
		return "", err
	}
	list, err := cs.Client.CoreV1().Events(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return "", err
	}

	matched := make([]corev1.Event, 0, len(list.Items))
	for i := range list.Items {
		ev := &list.Items[i]
		if objectName != "" && strings.ToLower(ev.InvolvedObject.Name) != objectName {
			continue
		}
		if objectKind != "" && strings.ToLower(ev.InvolvedObject.Kind) != objectKind {
			continue
		}
		if reason != "" && strings.ToLower(ev.Reason) != reason {
			continue
		}
		if eventType != "" && strings.ToLower(ev.Type) != eventType {
			continue
		}
		matched = append(matched, *ev)
	}
	sort.SliceStable(matched, func(i, j int) bool {
		return eventTime(&matched[i]).After(eventTime(&matched[j]))
	})

	truncated := false
	if len(matched) > limit {
		matched = matched[:limit]
		truncated = true
	}
	items := make([]map[string]interface{}, 0, len(matched))
	for i := range matched {
		items = append(items, eventSummary(&matched[i]))
	}
	return marshalJSON(map[string]interface{}{
		"cluster":   clusterName,
		"namespace": namespace,
		"count":     len(items),
		"truncated": truncated,
		"items":     items,
	})
}

func (b *builtin) handleQueryMetrics(ctx context.Context, args map[string]interface{}) (string, error) {
	expression := stringArg(args, "expression", "query", "promql")
	if expression == "" {
		return "", fmt.Errorf("expression is required")
	}
	clusterName := stringArg(args, "cluster")
	datasourceName := stringArg(args, "datasource")

	selected, err := b.selectMetricDatasource(ctx, clusterName, datasourceName)
	if err != nil {
		return "", err
	}

	samples, err := query.NewClient(b.factory).InstantQuery(ctx, selected, expression)
	if err != nil {
		return "", err
	}

	limit := intArg(args, "limit", 200)
	if limit <= 0 {
		limit = 200
	}
	truncated := false
	if len(samples) > limit {
		samples = samples[:limit]
		truncated = true
	}
	items := make([]map[string]interface{}, 0, len(samples))
	for i := range samples {
		sample := &samples[i]
		items = append(items, map[string]interface{}{
			"value":         sample.Value,
			"resource_type": sample.ResourceType,
			"resource_name": sample.ResourceName,
			"namespace":     sample.Namespace,
			"cluster_id":    sample.ClusterId,
			"tenant_id":     sample.TenantId,
			"labels":        sample.Labels,
			"annotations":   sample.Annotations,
		})
	}
	return marshalJSON(map[string]interface{}{
		"datasource": selected.Name,
		"cluster":    selected.ClusterName,
		"expression": expression,
		"count":      len(items),
		"truncated":  truncated,
		"items":      items,
	})
}

func (b *builtin) selectMetricDatasource(ctx context.Context, clusterName, datasourceName string) (*model.Datasource, error) {
	return b.selectDatasource(ctx, model.DatasourceTypeAlert, model.DatasourceSubTypePrometheus, clusterName, datasourceName)
}

func (b *builtin) selectLogDatasource(ctx context.Context, clusterName, datasourceName string) (*model.Datasource, error) {
	return b.selectDatasource(ctx, model.DatasourceTypeLog, "", clusterName, datasourceName)
}

func (b *builtin) selectDatasource(
	ctx context.Context,
	dsType model.DatasourceType,
	subType model.DatasourceSubType,
	clusterName, datasourceName string,
) (*model.Datasource, error) {
	opts := []db.Options{db.WithDatasourceType(dsType)}
	if subType != "" {
		opts = append(opts, db.WithDatasourceSubType(subType))
	}
	if datasourceName != "" {
		opts = append(opts, db.WithName(datasourceName))
	}
	list, err := b.factory.Datasource().List(ctx, opts...)
	if err != nil {
		return nil, err
	}

	candidates := make([]*model.Datasource, 0, len(list))
	for i := range list {
		ds := &list[i]
		if err = controllerutil.CheckResourceAccess(ctx, b.factory, ds.UserId, types.ResourceTypeDatasource, ds.Id); err != nil {
			continue
		}
		candidates = append(candidates, ds)
	}
	label := string(subType)
	if label == "" {
		label = "log"
	}
	if len(candidates) == 0 {
		return nil, fmt.Errorf("no accessible %s datasource found", label)
	}
	if clusterName == "" {
		return candidates[0], nil
	}
	var fallback *model.Datasource
	for _, ds := range candidates {
		if ds.ClusterName == clusterName {
			return ds, nil
		}
		if fallback == nil && ds.ClusterName == "" {
			fallback = ds
		}
	}
	if fallback != nil {
		return fallback, nil
	}
	return nil, fmt.Errorf("no accessible %s datasource found for cluster %q", label, clusterName)
}

func (b *builtin) handleQueryLogs(ctx context.Context, args map[string]interface{}) (string, error) {
	clusterName := stringArg(args, "cluster")
	datasourceName := stringArg(args, "datasource")
	namespace := strings.TrimSpace(stringArg(args, "namespace"))
	pod := strings.TrimSpace(stringArg(args, "pod"))
	container := strings.TrimSpace(stringArg(args, "container"))
	keyword := strings.TrimSpace(stringArg(args, "keyword"))
	level := strings.TrimSpace(stringArg(args, "level"))
	index := strings.TrimSpace(stringArg(args, "index"))
	limit := intArg(args, "limit", 50)
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	rangeStr := strings.TrimSpace(stringArg(args, "range", "since", "duration"))
	if rangeStr == "" {
		rangeStr = "1h"
	}
	lookback, err := time.ParseDuration(rangeStr)
	if err != nil || lookback <= 0 {
		return "", fmt.Errorf("invalid range %q, expected duration like 15m or 1h", rangeStr)
	}
	if _, err = query.NormalizeLogLevels(level); err != nil {
		return "", err
	}
	const maxRange = 24 * time.Hour
	if lookback > maxRange {
		lookback = maxRange
	}
	startArg := strings.TrimSpace(stringArg(args, "start"))
	endArg := strings.TrimSpace(stringArg(args, "end"))
	now := time.Now()
	end := now.Unix()
	if endArg != "" {
		parsed, parseErr := parseLogTimeArg(endArg)
		if parseErr != nil {
			return "", fmt.Errorf("invalid end time %q: %v", endArg, parseErr)
		}
		end = parsed
	}
	start := end - int64(lookback.Seconds())
	if startArg != "" {
		parsed, parseErr := parseLogTimeArg(startArg)
		if parseErr != nil {
			return "", fmt.Errorf("invalid start time %q: %v", startArg, parseErr)
		}
		start = parsed
	}
	if start >= end {
		return "", fmt.Errorf("invalid log time range: start must be before end")
	}
	if time.Duration(end-start)*time.Second > maxRange {
		return "", fmt.Errorf("log time range exceeds max %s", maxRange)
	}
	selected, err := b.selectLogDatasource(ctx, clusterName, datasourceName)
	if err != nil {
		return "", err
	}
	entries, err := query.NewClient(b.factory).QueryLogs(ctx, selected, query.LogQuery{
		Namespace: namespace,
		Pod:       pod,
		Container: container,
		Keyword:   keyword,
		Level:     level,
		Index:     index,
		Start:     start,
		End:       end,
		Limit:     limit,
	})
	if err != nil {
		return "", err
	}
	items := make([]map[string]interface{}, 0, len(entries))
	truncated := false
	totalBytes := 0
	const outputBudget = 3200
	for i := range entries {
		entry := &entries[i]
		namespaceValue := entry.Labels["namespace"]
		if namespaceValue == "" {
			namespaceValue = entry.Labels["kubernetes_namespace_name"]
		}
		podValue := entry.Labels["pod"]
		if podValue == "" {
			podValue = entry.Labels["pod_name"]
		}
		containerValue := entry.Labels["container"]
		if containerValue == "" {
			containerValue = entry.Labels["container_name"]
		}
		message := truncateRunes(entry.Message, 200)
		item := map[string]interface{}{
			"timestamp":    time.UnixMilli(entry.Timestamp).Format(time.RFC3339Nano),
			"timestamp_ms": entry.Timestamp,
			"namespace":    namespaceValue,
			"pod":          podValue,
			"container":    containerValue,
			"message":      message,
		}
		encoded, _ := json.Marshal(item)
		if len(items) > 0 && totalBytes+len(encoded)+1 > outputBudget {
			truncated = true
			break
		}
		totalBytes += len(encoded) + 1
		items = append(items, item)
	}
	return marshalJSON(map[string]interface{}{
		"datasource": selected.Name,
		"cluster":    selected.ClusterName,
		"namespace":  namespace,
		"pod":        pod,
		"container":  container,
		"keyword":    keyword,
		"range":      rangeStr,
		"count":      len(items),
		"truncated":  truncated,
		"items":      items,
	})
}

func parseLogTimeArg(raw string) (int64, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, fmt.Errorf("empty time")
	}
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return t.Unix(), nil
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t.Unix(), nil
	}
	if n, err := strconv.ParseInt(raw, 10, 64); err == nil {
		if n > 1e12 {
			return n / 1000, nil
		}
		return n, nil
	}
	return 0, fmt.Errorf("expected RFC3339 or Unix timestamp")
}

func truncateRunes(text string, max int) string {
	text = strings.TrimSpace(text)
	if max <= 0 {
		return ""
	}
	runes := []rune(text)
	if len(runes) <= max {
		return text
	}
	return string(runes[:max]) + "…"
}

func (b *builtin) handleQueryMetricsRange(ctx context.Context, args map[string]interface{}) (string, error) {
	expression := stringArg(args, "expression", "query", "promql")
	if expression == "" {
		return "", fmt.Errorf("expression is required")
	}
	clusterName := stringArg(args, "cluster")
	datasourceName := stringArg(args, "datasource")
	rangeStr := strings.TrimSpace(stringArg(args, "range", "duration"))
	if rangeStr == "" {
		rangeStr = "5m"
	}
	lookback, err := time.ParseDuration(rangeStr)
	if err != nil || lookback <= 0 {
		return "", fmt.Errorf("invalid range %q, expected duration like 5m or 1h", rangeStr)
	}
	const maxRange = 24 * time.Hour
	if lookback > maxRange {
		lookback = maxRange
	}
	const maxPoints = 24
	stepSec := int64(0)
	if stepStr := strings.TrimSpace(stringArg(args, "step")); stepStr != "" {
		stepDur, err := time.ParseDuration(stepStr)
		if err != nil || stepDur <= 0 {
			return "", fmt.Errorf("invalid step %q, expected duration like 30s or 1m", stepStr)
		}
		stepSec = int64(stepDur.Seconds())
		if stepSec < 1 {
			stepSec = 1
		}
	}
	rangeSec := int64(lookback.Seconds())
	minStep := (rangeSec + maxPoints - 2) / (maxPoints - 1)
	if minStep < 1 {
		minStep = 1
	}
	if stepSec == 0 || stepSec < minStep {
		stepSec = minStep
	}
	rangeSec -= rangeSec % stepSec
	if rangeSec < stepSec {
		rangeSec = stepSec
	}
	end := time.Now().Unix()
	start := end - rangeSec

	selected, err := b.selectMetricDatasource(ctx, clusterName, datasourceName)
	if err != nil {
		return "", err
	}
	series, err := query.NewClient(b.factory).RangeQuery(ctx, selected, expression, start, end, int(stepSec))
	if err != nil {
		return "", err
	}
	podFilter := strings.TrimSpace(stringArg(args, "pod"))
	namespaceFilter := strings.TrimSpace(stringArg(args, "namespace"))
	containerFilter := strings.TrimSpace(stringArg(args, "container"))
	if podFilter != "" || namespaceFilter != "" || containerFilter != "" {
		filtered := make([]query.MetricSeries, 0, len(series))
		for i := range series {
			labels := series[i].Labels
			if podFilter != "" && labels["pod"] != podFilter {
				continue
			}
			if namespaceFilter != "" && labels["namespace"] != namespaceFilter {
				continue
			}
			if containerFilter != "" && labels["container"] != containerFilter {
				continue
			}
			filtered = append(filtered, series[i])
		}
		series = filtered
	}
	totalSeries := len(series)
	// Deterministic order so truncation is stable across identical queries.
	sort.SliceStable(series, func(i, j int) bool {
		return query.FingerprintMetricLabels(series[i].Labels) < query.FingerprintMetricLabels(series[j].Labels)
	})
	const maxSeries = 3
	truncated := false
	if len(series) > maxSeries {
		series = series[:maxSeries]
		truncated = true
	}
	items := make([]map[string]interface{}, 0, len(series))
	for i := range series {
		s := &series[i]
		name := query.FingerprintMetricLabels(s.Labels)
		if len(name) > 80 {
			name = name[:80]
		}
		points := make([][]interface{}, 0, len(s.Points))
		startPoint := 0
		if len(s.Points) > maxPoints {
			startPoint = len(s.Points) - maxPoints
		}
		for pointIdx := startPoint; pointIdx < len(s.Points); pointIdx++ {
			point := s.Points[pointIdx]
			points = append(points, []interface{}{point.Timestamp, math.Round(point.Value*10000) / 10000})
		}
		items = append(items, map[string]interface{}{
			"name":   name,
			"points": points,
		})
	}
	return marshalJSON(map[string]interface{}{
		"datasource":            selected.Name,
		"cluster":               selected.ClusterName,
		"expression":            expression,
		"start":                 start,
		"end":                   end,
		"step_seconds":          stepSec,
		"series_count":          totalSeries,
		"returned_series_count": len(items),
		"truncated":             truncated,
		"omitted_count":         totalSeries - len(items),
		"series":                items,
	})
}

func (b *builtin) handleListAlerts(ctx context.Context, args map[string]interface{}) (string, error) {
	user, err := httputils.GetUserFromContext(ctx)
	if err != nil {
		return "", err
	}
	limit := intArg(args, "limit", 50)
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}

	opts := make([]db.Options, 0, 6)
	if clusterName := stringArg(args, "cluster"); clusterName != "" {
		clusterObj, err := b.factory.Cluster().GetBy(ctx, db.WithName(clusterName))
		if err != nil {
			return "", err
		}
		if clusterObj == nil {
			return "", fmt.Errorf("cluster %q not found", clusterName)
		}
		if err = controllerutil.CheckResourceAccess(ctx, b.factory, clusterObj.UserId, types.ResourceTypeCluster, clusterObj.Id); err != nil {
			return "", err
		}
		opts = append(opts, db.WithAlertClusterId(clusterObj.Id))
	} else if user.Role != model.RoleRoot {
		ids, err := b.accessibleClusterIDs(ctx, user)
		if err != nil {
			return "", err
		}
		if len(ids) == 0 {
			return marshalJSON(map[string]interface{}{"count": 0, "items": []interface{}{}})
		}
		idsCopy := ids
		opts = append(opts, db.Options(func(tx *gorm.DB) *gorm.DB {
			return tx.Where("cluster_id IN ?", idsCopy)
		}))
	}
	if status := parseAlertEventStatus(stringArg(args, "status")); status != 0 {
		opts = append(opts, db.WithAlertEventStatus(status))
	}
	if severity := intArg(args, "severity", 0); severity > 0 {
		opts = append(opts, db.WithAlertSeverity(model.AlertSeverity(severity)))
	}
	if ruleId := int64(intArg(args, "rule_id", 0)); ruleId > 0 {
		opts = append(opts, db.WithAlertRuleId(ruleId))
	}
	opts = append(opts, db.WithOrderByDesc(), db.WithLimit(limit))

	events, err := b.factory.Alert().Event().List(ctx, opts...)
	if err != nil {
		return "", err
	}
	items := make([]map[string]interface{}, 0, len(events))
	for i := range events {
		ev := &events[i]
		items = append(items, map[string]interface{}{
			"id":                 ev.Id,
			"rule_id":            ev.RuleId,
			"rule_name":          ev.RuleName,
			"status":             ev.Status,
			"severity":           ev.Severity,
			"trigger_value":      ev.TriggerValue,
			"trigger_expr":       ev.TriggerExpr,
			"resource_type":      ev.ResourceType,
			"resource_name":      ev.ResourceName,
			"resource_namespace": ev.ResourceNamespace,
			"cluster_id":         ev.ClusterId,
			"labels":             ev.Labels,
			"annotations":        ev.Annotations,
			"created_at":         timeString(ev.GmtCreate),
		})
	}
	return marshalJSON(map[string]interface{}{
		"count": len(items),
		"items": items,
	})
}

func (b *builtin) handleDescribeChange(ctx context.Context, args map[string]interface{}) (string, error) {
	user, err := httputils.GetUserFromContext(ctx)
	if err != nil {
		return "", err
	}
	limit := intArg(args, "limit", 20)
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}

	opts := []db.Options{db.WithAuditExcludeK8sReviews(), db.WithOrderByDesc(), db.WithLimit(limit)}
	if clusterName := stringArg(args, "cluster"); clusterName != "" {
		opts = append(opts, db.WithAuditCluster(clusterName))
	}
	if resourceType := stringArg(args, "resource_type", "resourceType"); resourceType != "" {
		opts = append(opts, db.WithAuditObjectTypes([]string{resourceType}))
	}
	if user.Role != model.RoleRoot {
		opts = append(opts, db.WithAuditOperator(user.Name))
	}

	audits, err := b.factory.Audit().List(ctx, opts...)
	if err != nil {
		return "", err
	}
	items := make([]map[string]interface{}, 0, len(audits))
	for i := range audits {
		a := &audits[i]
		items = append(items, map[string]interface{}{
			"id":                 a.Id,
			"operator":           a.Operator,
			"action":             a.Action,
			"path":               a.Path,
			"resource_type":      string(a.ObjectType),
			"resource_kind":      a.ResourceKind,
			"resource_name":      a.ResourceName,
			"resource_namespace": a.ResourceNamespace,
			"cluster":            a.Cluster,
			"operation":          a.Operation,
			"status":             a.Status,
			"detail":             a.Detail,
			"created_at":         timeString(a.GmtCreate),
		})
	}
	return marshalJSON(map[string]interface{}{
		"count": len(items),
		"items": items,
	})
}

func (b *builtin) handleRunDiagnostic(ctx context.Context, args map[string]interface{}) (string, error) {
	user, err := httputils.GetUserFromContext(ctx)
	if err != nil || user == nil {
		return "", fmt.Errorf("failed to get current user")
	}
	clusterName := stringArg(args, "cluster")
	if clusterName == "" {
		return "", fmt.Errorf("cluster is required")
	}
	report, rows, err := diagnosticengine.Run(ctx, b.factory, clusterName, diagnosticengine.Options{
		Namespace:   stringArg(args, "namespace"),
		Kind:        stringArg(args, "kind"),
		Name:        stringArg(args, "name"),
		TriggerType: "tool",
		UserId:      user.Id,
	})
	if err != nil {
		return "", err
	}
	issues := make([]map[string]interface{}, 0, len(rows))
	for i := range rows {
		row := &rows[i]
		issues = append(issues, map[string]interface{}{
			"kind":        row.Kind,
			"namespace":   row.Namespace,
			"name":        row.Name,
			"reason":      row.Reason,
			"severity":    row.Severity,
			"message":     row.Message,
			"evidence":    row.Evidence,
			"fingerprint": row.Fingerprint,
		})
	}
	return marshalJSON(map[string]interface{}{
		"report_id":      report.Id,
		"cluster":        report.ClusterName,
		"namespace":      report.Namespace,
		"status":         report.Status,
		"summary":        report.Summary,
		"issue_count":    report.IssueCount,
		"critical_count": report.CriticalCount,
		"warning_count":  report.WarningCount,
		"info_count":     report.InfoCount,
		"duration_ms":    report.Duration,
		"issues":         issues,
	})
}

func (b *builtin) getClusterSet(ctx context.Context, clusterName string) (client.ClusterSet, error) {
	cs, _, err := clusteraccess.Resolve(ctx, b.factory, clusterName)
	return cs, err
}

func (b *builtin) accessibleClusterIDs(ctx context.Context, user *model.User) ([]int64, error) {
	return clusteraccess.AccessibleClusterIDs(ctx, b.factory, user)
}

func clusterStatusString(status model.ClusterStatus) string {
	switch status {
	case model.ClusterStatusRunning:
		return "running"
	case model.ClusterStatusDeploy:
		return "deploying"
	case model.ClusterStatusUnStart:
		return "not_started"
	case model.ClusterStatusFailed:
		return "failed"
	case model.ClusterStatusError:
		return "error"
	case model.ClusterStatusPending:
		return "pending"
	default:
		return strconv.Itoa(int(status))
	}
}

func podSummary(pod *corev1.Pod) map[string]interface{} {
	readyCount := 0
	restarts := int32(0)
	for _, cs := range pod.Status.ContainerStatuses {
		if cs.Ready {
			readyCount++
		}
		restarts += cs.RestartCount
	}
	return map[string]interface{}{
		"name":       pod.Name,
		"namespace":  pod.Namespace,
		"status":     string(pod.Status.Phase),
		"ready":      fmt.Sprintf("%d/%d", readyCount, len(pod.Spec.Containers)),
		"restarts":   restarts,
		"node_name":  pod.Spec.NodeName,
		"pod_ip":     pod.Status.PodIP,
		"created_at": timeString(pod.CreationTimestamp.Time),
	}
}

func deploymentSummary(d *appsv1.Deployment) map[string]interface{} {
	desired := int32(1)
	if d.Spec.Replicas != nil {
		desired = *d.Spec.Replicas
	}
	return map[string]interface{}{
		"name":       d.Name,
		"namespace":  d.Namespace,
		"desired":    desired,
		"ready":      d.Status.ReadyReplicas,
		"updated":    d.Status.UpdatedReplicas,
		"available":  d.Status.AvailableReplicas,
		"created_at": timeString(d.CreationTimestamp.Time),
	}
}

func statefulSetSummary(s *appsv1.StatefulSet) map[string]interface{} {
	desired := int32(1)
	if s.Spec.Replicas != nil {
		desired = *s.Spec.Replicas
	}
	return map[string]interface{}{
		"name":       s.Name,
		"namespace":  s.Namespace,
		"desired":    desired,
		"ready":      s.Status.ReadyReplicas,
		"current":    s.Status.CurrentReplicas,
		"updated":    s.Status.UpdatedReplicas,
		"created_at": timeString(s.CreationTimestamp.Time),
	}
}

func daemonSetSummary(d *appsv1.DaemonSet) map[string]interface{} {
	return map[string]interface{}{
		"name":        d.Name,
		"namespace":   d.Namespace,
		"desired":     d.Status.DesiredNumberScheduled,
		"current":     d.Status.CurrentNumberScheduled,
		"ready":       d.Status.NumberReady,
		"available":   d.Status.NumberAvailable,
		"unavailable": d.Status.NumberUnavailable,
		"created_at":  timeString(d.CreationTimestamp.Time),
	}
}

func replicaSetSummary(r *appsv1.ReplicaSet) map[string]interface{} {
	desired := int32(1)
	if r.Spec.Replicas != nil {
		desired = *r.Spec.Replicas
	}
	return map[string]interface{}{
		"name":       r.Name,
		"namespace":  r.Namespace,
		"desired":    desired,
		"ready":      r.Status.ReadyReplicas,
		"available":  r.Status.AvailableReplicas,
		"created_at": timeString(r.CreationTimestamp.Time),
	}
}

func serviceSummary(s *corev1.Service) map[string]interface{} {
	ports := make([]string, 0, len(s.Spec.Ports))
	for _, port := range s.Spec.Ports {
		protocol := string(port.Protocol)
		if protocol == "" {
			protocol = "TCP"
		}
		ports = append(ports, fmt.Sprintf("%d/%s", port.Port, protocol))
	}
	return map[string]interface{}{
		"name":        s.Name,
		"namespace":   s.Namespace,
		"type":        string(s.Spec.Type),
		"cluster_ip":  s.Spec.ClusterIP,
		"external_ip": s.Spec.ExternalIPs,
		"ports":       ports,
		"created_at":  timeString(s.CreationTimestamp.Time),
	}
}

func nodeSummary(n *corev1.Node) map[string]interface{} {
	status := "Unknown"
	for _, condition := range n.Status.Conditions {
		if condition.Type == corev1.NodeReady {
			status = string(condition.Status)
			break
		}
	}
	roles := make([]string, 0)
	for key := range n.Labels {
		if strings.HasPrefix(key, "node-role.kubernetes.io/") {
			role := strings.TrimPrefix(key, "node-role.kubernetes.io/")
			if role != "" {
				roles = append(roles, role)
			}
		}
	}
	sort.Strings(roles)
	addresses := make([]string, 0, len(n.Status.Addresses))
	for _, addr := range n.Status.Addresses {
		if addr.Address != "" {
			addresses = append(addresses, fmt.Sprintf("%s=%s", addr.Type, addr.Address))
		}
	}
	return map[string]interface{}{
		"name":              n.Name,
		"status":            status,
		"roles":             roles,
		"addresses":         addresses,
		"kubelet_version":   n.Status.NodeInfo.KubeletVersion,
		"os_image":          n.Status.NodeInfo.OSImage,
		"container_runtime": n.Status.NodeInfo.ContainerRuntimeVersion,
		"created_at":        timeString(n.CreationTimestamp.Time),
	}
}

func jobSummary(j *batchv1.Job) map[string]interface{} {
	item := map[string]interface{}{
		"name":       j.Name,
		"namespace":  j.Namespace,
		"succeeded":  j.Status.Succeeded,
		"active":     j.Status.Active,
		"failed":     j.Status.Failed,
		"created_at": timeString(j.CreationTimestamp.Time),
	}
	if j.Spec.Completions != nil {
		item["completions"] = *j.Spec.Completions
	}
	if j.Status.StartTime != nil {
		item["started_at"] = timeString(j.Status.StartTime.Time)
	}
	if j.Status.CompletionTime != nil {
		item["completed_at"] = timeString(j.Status.CompletionTime.Time)
	}
	return item
}

func cronJobSummary(c *batchv1.CronJob) map[string]interface{} {
	item := map[string]interface{}{
		"name":       c.Name,
		"namespace":  c.Namespace,
		"schedule":   c.Spec.Schedule,
		"suspend":    derefBool(c.Spec.Suspend),
		"active":     len(c.Status.Active),
		"created_at": timeString(c.CreationTimestamp.Time),
	}
	if c.Status.LastScheduleTime != nil {
		item["last_schedule_time"] = timeString(c.Status.LastScheduleTime.Time)
	}
	return item
}

func ingressSummary(ing *networkingv1.Ingress) map[string]interface{} {
	hosts := make([]string, 0, len(ing.Spec.Rules))
	for _, rule := range ing.Spec.Rules {
		if rule.Host != "" {
			hosts = append(hosts, rule.Host)
		}
	}
	return map[string]interface{}{
		"name":       ing.Name,
		"namespace":  ing.Namespace,
		"class":      derefString(ing.Spec.IngressClassName),
		"hosts":      hosts,
		"tls_count":  len(ing.Spec.TLS),
		"created_at": timeString(ing.CreationTimestamp.Time),
	}
}

func eventSummary(ev *corev1.Event) map[string]interface{} {
	timestamp := eventTime(ev)
	return map[string]interface{}{
		"name":               ev.Name,
		"namespace":          ev.Namespace,
		"type":               ev.Type,
		"reason":             ev.Reason,
		"message":            ev.Message,
		"count":              ev.Count,
		"involved_kind":      ev.InvolvedObject.Kind,
		"involved_name":      ev.InvolvedObject.Name,
		"involved_namespace": ev.InvolvedObject.Namespace,
		"last_timestamp":     timeString(timestamp),
	}
}

func eventTime(ev *corev1.Event) time.Time {
	if !ev.LastTimestamp.IsZero() {
		return ev.LastTimestamp.Time
	}
	if !ev.FirstTimestamp.IsZero() {
		return ev.FirstTimestamp.Time
	}
	if !ev.EventTime.IsZero() {
		return ev.EventTime.Time
	}
	return ev.CreationTimestamp.Time
}

func parseAlertEventStatus(value string) model.AlertEventStatus {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "firing", "1":
		return model.AlertEventStatusFiring
	case "recovered", "2":
		return model.AlertEventStatusRecovered
	case "acked", "3":
		return model.AlertEventStatusAcked
	case "resolved", "4":
		return model.AlertEventStatusResolved
	default:
		return 0
	}
}

func timeString(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func derefString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func derefBool(value *bool) bool {
	if value == nil {
		return false
	}
	return *value
}

func marshalJSON(value interface{}) (string, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func strProp(description string) map[string]interface{} {
	return map[string]interface{}{"type": "string", "description": description}
}

func intProp(description string) map[string]interface{} {
	return map[string]interface{}{"type": "integer", "description": description}
}

func boolProp(description string) map[string]interface{} {
	return map[string]interface{}{"type": "boolean", "description": description}
}

func stringArg(args map[string]interface{}, keys ...string) string {
	for _, key := range keys {
		value, ok := args[key]
		if !ok || value == nil {
			continue
		}
		switch v := value.(type) {
		case string:
			return strings.TrimSpace(v)
		case json.Number:
			return strings.TrimSpace(v.String())
		case float64:
			return strconv.FormatFloat(v, 'f', -1, 64)
		case int:
			return strconv.Itoa(v)
		case int64:
			return strconv.FormatInt(v, 10)
		case bool:
			return strconv.FormatBool(v)
		}
	}
	return ""
}

func intArg(args map[string]interface{}, key string, defaultValue int) int {
	value, ok := args[key]
	if !ok || value == nil {
		return defaultValue
	}
	switch v := value.(type) {
	case int:
		return v
	case int32:
		return int(v)
	case int64:
		return int(v)
	case float64:
		return int(v)
	case json.Number:
		if parsed, err := v.Int64(); err == nil {
			return int(parsed)
		}
		if parsed, err := v.Float64(); err == nil {
			return int(parsed)
		}
	case string:
		if parsed, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
			return parsed
		}
	}
	return defaultValue
}

func intArgKeys(args map[string]interface{}, defaultValue int, keys ...string) int {
	for _, key := range keys {
		if _, ok := args[key]; ok {
			return intArg(args, key, defaultValue)
		}
	}
	return defaultValue
}

func boolArg(args map[string]interface{}, key string, defaultValue bool) bool {
	value, ok := args[key]
	if !ok || value == nil {
		return defaultValue
	}
	switch v := value.(type) {
	case bool:
		return v
	case string:
		if parsed, err := strconv.ParseBool(strings.TrimSpace(v)); err == nil {
			return parsed
		}
	}
	return defaultValue
}
