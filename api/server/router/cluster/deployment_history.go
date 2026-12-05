package cluster

import (
	"github.com/caoyingjunz/pixiu/api/server/httputils"
	"github.com/caoyingjunz/pixiu/pkg/kubernetes/deploymenthistory"
	"github.com/gin-gonic/gin"
)

func (cr *clusterRouter) deleteDeploymentRevision(c *gin.Context) {
	response := httputils.NewResponse()
	var req deploymenthistory.DeleteRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		httputils.SetFailed(c, response, err)
		return
	}
	if err := cr.c.Cluster().DeleteDeploymentRevision(c, c.Param("cluster"), c.Param("namespace"), c.Param("deployment"), c.Param("replicaSet"), req); err != nil {
		httputils.SetFailed(c, response, err)
		return
	}
	httputils.SetSuccess(c, response)
}
