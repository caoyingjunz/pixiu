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

// Package clusteraccess centralizes cluster resolution + authorization for the
// AIOps diagnostic engine and MCP builtin tools, reusing Pixiu's existing
// resource scope checks and cluster client cache.
package clusteraccess

import (
	"context"
	"fmt"
	"strings"

	"github.com/caoyingjunz/pixiu/pkg/client"
	clustercontroller "github.com/caoyingjunz/pixiu/pkg/controller/cluster"
	controllerutil "github.com/caoyingjunz/pixiu/pkg/controller/util"
	"github.com/caoyingjunz/pixiu/pkg/db"
	"github.com/caoyingjunz/pixiu/pkg/db/model"
	"github.com/caoyingjunz/pixiu/pkg/types"
)

// Authorize verifies the current caller can access the named cluster and its
// kubeconfig. It returns the cluster object without building a client.
func Authorize(ctx context.Context, factory db.ShareDaoFactory, clusterName string) (*model.Cluster, error) {
	object, err := factory.Cluster().GetBy(ctx, db.WithName(clusterName))
	if err != nil {
		return nil, err
	}
	if object == nil {
		return nil, fmt.Errorf("cluster %q not found", clusterName)
	}
	if err = controllerutil.CheckResourceAccess(ctx, factory, object.UserId, types.ResourceTypeCluster, object.Id); err != nil {
		return nil, err
	}
	if err = controllerutil.CheckMasterKubeconfigAccess(ctx, object); err != nil {
		return nil, err
	}
	return object, nil
}

// Resolve authorizes and builds (or reuses the cached) ClusterSet for a cluster.
func Resolve(ctx context.Context, factory db.ShareDaoFactory, clusterName string) (client.ClusterSet, *model.Cluster, error) {
	object, err := Authorize(ctx, factory, clusterName)
	if err != nil {
		return client.ClusterSet{}, nil, err
	}
	if strings.TrimSpace(object.KubeConfig) == "" {
		return client.ClusterSet{}, object, fmt.Errorf("cluster %q kubeconfig is empty", clusterName)
	}

	if object.PermissionId == 0 {
		if cs, ok := clustercontroller.ClusterIndexer.Get(clusterName); ok {
			if cs.Config == nil || cs.Client == nil {
				return client.ClusterSet{}, object, fmt.Errorf("cluster %q has invalid in-memory config", clusterName)
			}
			return cs, object, nil
		}
	}

	opts := clustercontroller.ResolveClusterSetOptions(ctx, factory, object)
	newClusterSet, err := client.NewClusterSetWithOptions(object.KubeConfig, opts)
	if err != nil {
		return client.ClusterSet{}, object, fmt.Errorf("build cluster client for %q failed: %v", clusterName, err)
	}
	clustercontroller.ClusterIndexer.Set(clusterName, *newClusterSet)
	return *newClusterSet, object, nil
}

// AccessibleClusterIDs lists cluster ids visible to the given user.
func AccessibleClusterIDs(ctx context.Context, factory db.ShareDaoFactory, user *model.User) ([]int64, error) {
	ids, err := controllerutil.AuthorizedResourceIDs(ctx, factory, types.ResourceTypeCluster)
	if err != nil {
		return nil, err
	}
	objects, err := factory.Cluster().List(ctx, db.WithUserOrResourceIDs(user.Id, ids))
	if err != nil {
		return nil, err
	}
	objects = VisibleClusters(objects)
	result := make([]int64, 0, len(objects))
	for i := range objects {
		result = append(result, objects[i].Id)
	}
	return result, nil
}
