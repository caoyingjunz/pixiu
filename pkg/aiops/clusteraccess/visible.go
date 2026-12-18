package clusteraccess

import (
	"github.com/caoyingjunz/pixiu/pkg/db/model"
)

// VisibleClusters returns clusters for AIOps counting/listing with permission
// sub-cluster rows hidden when their owner (main) cluster is already present;
// sub-clusters are kept when the main cluster is not visible (for example a
// user only authorized to the sub-cluster).
func VisibleClusters(all []model.Cluster) []model.Cluster {
	masters := make(map[int64]bool)
	objects := make([]model.Cluster, 0, len(all))
	slaves := make([]model.Cluster, 0)
	for _, object := range all {
		if object.PermissionId == 0 {
			masters[object.Id] = true
			objects = append(objects, object)
		} else {
			slaves = append(slaves, object)
		}
	}
	for _, slave := range slaves {
		if masters[slave.OwnerReference] {
			continue
		}
		objects = append(objects, slave)
	}
	return objects
}
