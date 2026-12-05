package cluster

import (
	"context"

	"github.com/caoyingjunz/pixiu/api/server/errors"
	"github.com/caoyingjunz/pixiu/api/server/httputils"
	"github.com/caoyingjunz/pixiu/pkg/kubernetes/deploymenthistory"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
)

func (c *cluster) DeleteDeploymentRevision(ctx context.Context, clusterName, namespace, deployment, replicaSet string, req deploymenthistory.DeleteRequest) error {
	user, err := httputils.GetUserFromContext(ctx)
	if err != nil {
		return err
	}
	credential, err := c.AuthorizeClusterAccessByName(ctx, user, clusterName)
	if err != nil {
		return err
	}
	cs, err := c.GetClusterSetByName(ctx, credential.Name)
	if err != nil {
		return err
	}
	err = deploymenthistory.Delete(ctx, cs.Client, namespace, deployment, replicaSet, req)
	if status, ok := err.(apierrors.APIStatus); ok {
		return errors.NewError(err, int(status.Status().Code))
	}
	return err
}
