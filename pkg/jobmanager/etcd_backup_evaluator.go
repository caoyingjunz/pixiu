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

package jobmanager

import "context"

// EtcdBackupEvaluator 周期扫描启用中的 etcd 备份计划，触发到期任务。
// 以窄接口持有备份能力，避免 jobmanager 与 controller 形成循环依赖。
type EtcdBackupEvaluator struct {
	backup interface {
		EvaluateOnce(ctx context.Context) error
	}
}

func NewEtcdBackupEvaluator(backup interface {
	EvaluateOnce(ctx context.Context) error
}) *EtcdBackupEvaluator {
	return &EtcdBackupEvaluator{backup: backup}
}

func (e *EtcdBackupEvaluator) Name() string {
	return "etcd-backup-evaluator"
}

func (e *EtcdBackupEvaluator) CronSpec() string {
	return "@every 1m"
}

func (e *EtcdBackupEvaluator) LogLevel() AccessLogLevel {
	return AccessLogDebug
}

func (e *EtcdBackupEvaluator) Do(ctx *JobContext) error {
	return e.backup.EvaluateOnce(ctx)
}
