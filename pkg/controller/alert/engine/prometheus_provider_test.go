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

package engine

import (
	"strings"
	"testing"
)

func TestInferResourceNoSeriesCollision(t *testing.T) {
	aType, aName := inferResource(map[string]string{
		"__name__": "upstream_channel_balance",
		"channel":  "provider-a",
		"site":     "api.provider-a.example.com",
		"account":  "ops-a@example.com",
		"instance": "channel-balance-exporter.monitoring.svc.cluster.local:9105",
		"job":      "channel-balance-exporter",
	})
	bType, bName := inferResource(map[string]string{
		"__name__": "upstream_channel_balance",
		"channel":  "provider-b",
		"site":     "api.provider-b.example.com",
		"account":  "ops-b@example.com",
		"instance": "channel-balance-exporter.monitoring.svc.cluster.local:9105",
		"job":      "channel-balance-exporter",
	})

	if aType != "channel" || bType != "channel" {
		t.Fatalf("expected channel resource type, got a=%q b=%q", aType, bType)
	}
	if aName == bName {
		t.Fatalf("channel series collided on resourceName=%q", aName)
	}
	if aName != "provider-a(ops-a@example.com)" {
		t.Errorf("unexpected provider-a resourceName=%q", aName)
	}
	if bName != "provider-b(ops-b@example.com)" {
		t.Errorf("unexpected provider-b resourceName=%q", bName)
	}

	// Verify mountpoints on the same node/instance also do not collide.
	_, diskRoot := inferResource(map[string]string{
		"instance":   "10.0.0.10",
		"node":       "worker-node-1",
		"mountpoint": "/",
	})
	_, diskData := inferResource(map[string]string{
		"instance":   "10.0.0.10",
		"node":       "worker-node-1",
		"mountpoint": "/data",
	})
	if diskRoot == diskData {
		t.Fatalf("mountpoints collided on resourceName=%q", diskRoot)
	}
	if diskRoot != "worker-node-1:mountpoint=/" || diskData != "worker-node-1:mountpoint=/data" {
		t.Errorf("unexpected disk names: root=%q data=%q", diskRoot, diskData)
	}

	// Verify pod includes namespace and container, and deployment includes namespace.
	podType, podName := inferResource(map[string]string{
		"namespace": "prod",
		"pod":       "api-0",
		"container": "app",
	})
	if podType != "pod" || podName != "prod/api-0/app" {
		t.Errorf("unexpected pod resource: type=%q name=%q", podType, podName)
	}

	depType, depName := inferResource(map[string]string{
		"namespace":  "prod",
		"deployment": "web",
	})
	if depType != "deployment" || depName != "prod/web" {
		t.Errorf("unexpected deployment resource: type=%q name=%q", depType, depName)
	}

	// Verify very long names are truncated to fit varchar(256).
	_, longName := inferResource(map[string]string{
		"pod": strings.Repeat("a", 300),
	})
	if len(longName) != 250 {
		t.Errorf("expected truncated length 250, got %d", len(longName))
	}
}
