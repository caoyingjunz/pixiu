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

package etcdbackup

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/klog/v2"

	"github.com/caoyingjunz/pixiu/pkg/client"
	"github.com/caoyingjunz/pixiu/pkg/db/model"
	"github.com/caoyingjunz/pixiu/pkg/types"
)

const (
	kubeSystemNamespace  = "kube-system"
	backupNamespace      = "pixiu-system"
	backupComponentLabel = "pixiu.io/component"
	backupRecordLabel    = "pixiu.io/record"
	backupKindLabel      = "pixiu.io/kind"
	backupManagedLabel   = "app.kubernetes.io/managed-by"
	backupComponentValue = "backup"
	backupManagedValue   = "pixiu"

	backupWorkDir       = "/work"
	backupSecretDir     = "/etc/pixiu/secrets"
	backupPKIHostPath   = "/etc/kubernetes/pki"
	backupPKIMountPath  = "/pki"
	backupWorkSizeLimit = "20Gi"

	backupPollInterval   = 3 * time.Second
	backupJobDeadline    = 30 * time.Minute
	backupCleanupTimeout = 30 * time.Second

	// backupContainerName 备份脚本所在的容器，读 termination-log 回执时必须与 Job 定义一致。
	backupContainerName = "backup"

	// defaultBackupImage 是计划未指定镜像时的兜底值，需同时提供 etcdctl（或 etcdutl）与 s5cmd。
	// 正常路径用计划里保存的镜像（创建页「镜像配置」），不再读 config.yaml。
	defaultBackupImage = "crpi-0ecikjs9ylb2hqyo.cn-hangzhou.personal.cr.aliyuncs.com/pixiu-public/pixiu-cli:v2.0.2-beta.3"
)

// jobTarget 描述一次备份 Pod 该跑在哪个节点、连什么地址、证书从哪来。
type jobTarget struct {
	endpoints     string
	nodeName      string
	hostNetwork   bool
	certsFromNode bool
}

// runBackupJob 在目标集群起一个 Pod 完成「导出 + 上传」，pixiu 只负责编排和取结果。
func (c *controller) runBackupJob(ctx context.Context, cluster *model.Cluster, plan *model.BackupPlan, record *model.Backup) {
	cs, err := c.clusters.GetClusterSetByName(ctx, cluster.Name)
	if err != nil {
		c.finishBackup(ctx, record, nil, fmt.Errorf("连接集群失败: %v", err))
		return
	}
	if err = c.startBackupJob(ctx, cs, plan, record); err != nil {
		c.finishBackup(ctx, record, nil, err)
		return
	}
	secretName, jobName := backupResourceNames(record.Id)
	pod, err := c.waitBackupPod(ctx, cs, record.Id)
	var result *backupJobResult
	if err == nil {
		result, err = backupResultFromPod(pod)
	}
	saved := c.finishBackup(ctx, record, result, err)
	c.removeBackup(ctx, cs, jobName, secretName)
	if saved && err == nil {
		c.applyRetention(ctx, plan)
	}
}

func (c *controller) startBackupJob(ctx context.Context, cs client.ClusterSet, plan *model.BackupPlan, record *model.Backup) error {
	target, err := c.resolveJobTarget(ctx, plan, cs)
	if err != nil {
		return err
	}
	source, err := c.storage.ResolveConfig(ctx, plan.StorageDatasourceId)
	if err != nil {
		return fmt.Errorf("对象存储不可用: %v", err)
	}
	if err = c.ensureBackupNamespace(ctx, cs); err != nil {
		return err
	}

	secretName, jobName := backupResourceNames(record.Id)
	if err = c.createBackupSecret(ctx, cs, secretName, record.Id, target, plan, source); err != nil {
		return err
	}
	if err = c.createBackupJob(ctx, cs, jobName, secretName, record.Id, target, plan.Image, record.ObjectKey); err != nil {
		c.removeBackup(ctx, cs, "", secretName)
		return err
	}
	return nil
}

func (c *controller) resolveJobTarget(ctx context.Context, plan *model.BackupPlan, cs client.ClusterSet) (*jobTarget, error) {
	// 证书来源以计划落库值为准，与表单选择一致，不再读集群固有类型。
	target := &jobTarget{endpoints: firstCSV(plan.Endpoints), certsFromNode: plan.CertSource != model.EtcdBackupCertSourceManual}
	if target.endpoints == "" {
		return nil, fmt.Errorf("缺少 etcd 地址")
	}
	if !target.certsFromNode {
		if plan.CAPem == "" || plan.CertPem == "" || plan.KeyPem == "" {
			return nil, fmt.Errorf("请上传 etcd CA、客户端证书和私钥")
		}
		return target, nil
	}
	if plan.Topology == model.EtcdBackupTopologyStacked {
		pod, err := cs.Client.CoreV1().Pods(kubeSystemNamespace).Get(ctx, target.endpoints, metav1.GetOptions{})
		if err != nil {
			return nil, fmt.Errorf("读取 etcd 实例失败: %v", err)
		}
		if !pod.Spec.HostNetwork || pod.Spec.NodeName == "" || pod.Status.Phase != corev1.PodRunning {
			return nil, fmt.Errorf("所选 etcd 实例不可用")
		}
		target.nodeName, target.hostNetwork = pod.Spec.NodeName, true
		target.endpoints = "https://127.0.0.1:2379"
		return target, nil
	}
	var err error
	target.nodeName, err = controlPlaneNode(ctx, cs)
	return target, err
}

func controlPlaneNode(ctx context.Context, cs client.ClusterSet) (string, error) {
	nodes, err := cs.Client.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return "", fmt.Errorf("读取节点失败: %v", err)
	}
	for _, node := range nodes.Items {
		if _, ok := node.Labels["node-role.kubernetes.io/control-plane"]; ok {
			return node.Name, nil
		}
	}
	for _, node := range nodes.Items {
		if _, ok := node.Labels["node-role.kubernetes.io/master"]; ok {
			return node.Name, nil
		}
	}
	return "", fmt.Errorf("未找到控制面节点，无法读取 etcd 证书")
}

func (c *controller) ensureBackupNamespace(ctx context.Context, cs client.ClusterSet) error {
	namespaces := cs.Client.CoreV1().Namespaces()
	_, err := namespaces.Get(ctx, backupNamespace, metav1.GetOptions{})
	if err == nil {
		return nil
	}
	if !apierrors.IsNotFound(err) {
		return fmt.Errorf("读取命名空间 %s 失败: %v", backupNamespace, err)
	}
	ns := &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name: backupNamespace,
			Labels: map[string]string{
				backupManagedLabel: backupManagedValue,
			},
		},
	}
	if _, err = namespaces.Create(ctx, ns, metav1.CreateOptions{}); err != nil && !apierrors.IsAlreadyExists(err) {
		return fmt.Errorf("创建命名空间 %s 失败: %v", backupNamespace, err)
	}
	return nil
}

func (c *controller) createBackupSecret(ctx context.Context, cs client.ClusterSet, name string, recordId int64, target *jobTarget, plan *model.BackupPlan, source *types.StorageSourceConfig) error {
	data := map[string]string{
		secretKeys.Endpoints:      target.endpoints,
		secretKeys.S3Endpoint:     strings.TrimSpace(source.Endpoint),
		secretKeys.S3Region:       strings.TrimSpace(source.Region),
		secretKeys.S3Bucket:       firstNonEmpty(plan.StorageBucket, source.Bucket),
		secretKeys.S3AccessKey:    source.AccessKeyID,
		secretKeys.S3SecretKey:    source.SecretAccessKey,
		secretKeys.S3SessionToken: source.SessionToken,
	}
	if !target.certsFromNode {
		key, err := c.privateKey(plan.KeyPem)
		if err != nil {
			return err
		}
		data[secretKeys.CA] = plan.CAPem
		data[secretKeys.ClientCert] = plan.CertPem
		data[secretKeys.ClientKey] = key
	}
	if data[secretKeys.S3Endpoint] == "" || data[secretKeys.S3Bucket] == "" {
		return fmt.Errorf("对象存储配置不完整，请检查数据源与 Bucket")
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: backupNamespace,
			Labels:    backupLabels(recordId),
		},
		Type:       corev1.SecretTypeOpaque,
		StringData: data,
	}
	if _, err := cs.Client.CoreV1().Secrets(backupNamespace).Create(ctx, secret, metav1.CreateOptions{}); err != nil {
		return fmt.Errorf("创建备份凭证 Secret 失败: %v", err)
	}
	return nil
}

func (c *controller) createBackupJob(ctx context.Context, cs client.ClusterSet, name, secretName string, recordId int64, target *jobTarget, image, objectKey string) error {
	// 镜像由备份计划提供（创建页可改），历史计划没有值时用默认镜像，保证旧数据仍能执行。
	image = firstNonEmpty(strings.TrimSpace(image), defaultBackupImage)
	sizeLimit := resource.MustParse(backupWorkSizeLimit)
	backoff := int32(0)
	deadline := int64(backupJobDeadline.Seconds())

	mounts := []corev1.VolumeMount{
		{Name: "work", MountPath: backupWorkDir},
		{Name: "secrets", MountPath: backupSecretDir, ReadOnly: true},
	}
	volumes := []corev1.Volume{
		{Name: "work", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{SizeLimit: &sizeLimit}}},
		{Name: "secrets", VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: secretName}}},
	}
	if target.certsFromNode {
		mounts = append(mounts, corev1.VolumeMount{Name: "pki", MountPath: backupPKIMountPath, ReadOnly: true})
		volumes = append(volumes, corev1.Volume{
			Name:         "pki",
			VolumeSource: corev1.VolumeSource{HostPath: &corev1.HostPathVolumeSource{Path: backupPKIHostPath}},
		})
	}

	labels := backupLabels(recordId)
	// 备份 Pod 不访问 apiserver，关掉 token 注入：少一个挂载点，也避免和凭证目录冲突。
	automount := false
	podSpec := corev1.PodSpec{
		RestartPolicy:                corev1.RestartPolicyNever,
		AutomountServiceAccountToken: &automount,
		Containers: []corev1.Container{{
			Name:            backupContainerName,
			Image:           image,
			ImagePullPolicy: corev1.PullIfNotPresent,
			Command:         []string{"/bin/sh", "-c"},
			Args:            []string{etcdBackupScript(target.certsFromNode)},
			Env:             []corev1.EnvVar{{Name: "OBJECT_KEY", Value: objectKey}},
			Resources: corev1.ResourceRequirements{
				Requests: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse("50m"),
					corev1.ResourceMemory: resource.MustParse("64Mi"),
				},
				Limits: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse("1"),
					corev1.ResourceMemory: resource.MustParse("1Gi"),
				},
			},
			VolumeMounts:             mounts,
			TerminationMessagePolicy: corev1.TerminationMessageReadFile,
		}},
		Volumes: volumes,
	}
	if target.nodeName != "" {
		podSpec.NodeSelector = map[string]string{"kubernetes.io/hostname": target.nodeName}
		podSpec.Tolerations = []corev1.Toleration{
			{Key: "node-role.kubernetes.io/control-plane", Operator: corev1.TolerationOpExists, Effect: corev1.TaintEffectNoSchedule},
			{Key: "node-role.kubernetes.io/master", Operator: corev1.TolerationOpExists, Effect: corev1.TaintEffectNoSchedule},
		}
	}
	if target.hostNetwork {
		podSpec.HostNetwork = true
		podSpec.DNSPolicy = corev1.DNSClusterFirstWithHostNet
	}

	job := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: backupNamespace, Labels: labels},
		Spec: batchv1.JobSpec{
			BackoffLimit:          &backoff,
			ActiveDeadlineSeconds: &deadline,
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels},
				Spec:       podSpec,
			},
		},
	}
	if _, err := cs.Client.BatchV1().Jobs(backupNamespace).Create(ctx, job, metav1.CreateOptions{}); err != nil {
		return fmt.Errorf("创建备份 Job 失败: %v", err)
	}
	return nil
}

// waitBackupPod 轮询到 Pod 终态。
func (c *controller) waitBackupPod(ctx context.Context, cs client.ClusterSet, recordId int64) (*corev1.Pod, error) {
	selector := backupPodSelector(recordId)
	deadline := time.Now().Add(backupJobDeadline + time.Minute)
	for {
		pods, err := cs.Client.CoreV1().Pods(backupNamespace).List(ctx, metav1.ListOptions{LabelSelector: selector})
		if err != nil {
			klog.Warningf("list etcd backup pods failed, record=%d: %v", recordId, err)
		} else {
			for i := range pods.Items {
				pod := pods.Items[i]
				if pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed {
					return &pod, nil
				}
			}
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("备份超时（%d 分钟）", int(backupJobDeadline.Minutes()))
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(backupPollInterval):
		}
	}
}

type backupJobResult struct {
	Size     int64  `json:"size"`
	Revision int64  `json:"revision"`
	Error    string `json:"error"`
}

func backupResultFromPod(pod *corev1.Pod) (*backupJobResult, error) {
	raw, terminated := podTermination(pod)
	result := backupJobResult{}
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &result); err != nil && pod.Status.Phase == corev1.PodSucceeded {
			return nil, fmt.Errorf("备份结果无法解析: %v", err)
		}
	}
	if result.Error != "" {
		return nil, fmt.Errorf("%s", result.Error)
	}
	if pod.Status.Phase != corev1.PodSucceeded {
		reason := firstNonEmpty(terminated, pod.Status.Message, pod.Status.Reason)
		if reason == "" || reason == "Error" {
			reason = "备份执行失败"
		}
		if strings.Contains(reason, "DeadlineExceeded") {
			reason = fmt.Sprintf("备份超时（%d 分钟）", int(backupJobDeadline.Minutes()))
		}
		return nil, fmt.Errorf("%s", reason)
	}
	if result.Size <= 0 {
		return nil, fmt.Errorf("备份结果为空，未拿到快照信息")
	}
	return &result, nil
}

// clipText 按字符截断，避免把整段 runc 报错塞进 error_message。
func clipText(s string, limit int) string {
	if limit <= 0 {
		return s
	}
	runes := []rune(s)
	if len(runes) <= limit {
		return s
	}
	return string(runes[:limit]) + "…"
}

func backupPodSelector(recordId int64) string {
	return labels.Set(backupLabels(recordId)).String()
}

func podTermination(pod *corev1.Pod) (string, string) {
	for _, status := range pod.Status.ContainerStatuses {
		if status.Name != backupContainerName || status.State.Terminated == nil {
			continue
		}
		term := status.State.Terminated
		return strings.TrimSpace(term.Message), term.Reason
	}
	return "", ""
}

// removeBackup 删除 Job（Background 级联删 Pod）与 Secret；失败只记日志。
func (c *controller) removeBackup(ctx context.Context, cs client.ClusterSet, jobName, secretName string) {
	cleanupCtx, cancel := context.WithTimeout(ctx, backupCleanupTimeout)
	defer cancel()
	policy := metav1.DeletePropagationBackground
	if jobName != "" {
		if err := cs.Client.BatchV1().Jobs(backupNamespace).Delete(cleanupCtx, jobName, metav1.DeleteOptions{PropagationPolicy: &policy}); err != nil && !apierrors.IsNotFound(err) {
			klog.Warningf("delete etcd backup job %s failed: %v", jobName, err)
		}
	}
	if err := cs.Client.CoreV1().Secrets(backupNamespace).Delete(cleanupCtx, secretName, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
		klog.Warningf("delete etcd backup secret %s failed: %v", secretName, err)
	}
}

func backupLabels(recordId int64) map[string]string {
	return map[string]string{
		backupManagedLabel:   backupManagedValue,
		backupComponentLabel: backupComponentValue,
		backupKindLabel:      model.BackupKindEtcd,
		backupRecordLabel:    fmt.Sprintf("%d", recordId),
	}
}

func backupResourceNames(recordId int64) (string, string) {
	return backupSecretNameOf(fmt.Sprintf("%d", recordId)), fmt.Sprintf("pixiu-etcd-backup-%d", recordId)
}

func backupSecretNameOf(recordId string) string {
	return "pixiu-backup-" + recordId
}
