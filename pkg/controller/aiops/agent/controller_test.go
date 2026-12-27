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

package agent

import (
	"net/http"
	"testing"

	apierrors "github.com/caoyingjunz/pixiu/api/server/errors"
	"github.com/caoyingjunz/pixiu/pkg/db/model"
)

func testUser(id int64, role model.UserLevel) *model.User {
	u := &model.User{Role: role}
	u.Id = id
	return u
}

func errorCode(t *testing.T, err error) int {
	t.Helper()
	apiErr, ok := err.(apierrors.Error)
	if !ok {
		t.Fatalf("expected apierrors.Error, got %T: %v", err, err)
	}
	return apiErr.Code
}

func TestEnsureAgentUpdatable(t *testing.T) {
	builtin := &model.AiopsAgent{Name: BuiltinAgentInspection, Builtin: true, UserId: 0}
	custom := &model.AiopsAgent{Name: "my-agent", Builtin: false, UserId: 7}

	tests := []struct {
		name    string
		user    *model.User
		agent   *model.AiopsAgent
		wantErr bool
		status  int
	}{
		{"root can update builtin", testUser(1, model.RoleRoot), builtin, false, 0},
		{"admin can update builtin", testUser(2, model.RoleAdmin), builtin, false, 0},
		{"normal user cannot update builtin", testUser(3, model.RoleUser), builtin, true, http.StatusForbidden},
		{"owner can update custom", testUser(7, model.RoleUser), custom, false, 0},
		{"root can update custom", testUser(1, model.RoleRoot), custom, false, 0},
		{"other user cannot update custom", testUser(8, model.RoleUser), custom, true, http.StatusNotFound},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ensureAgentUpdatable(tt.user, tt.agent)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("expected error, got nil")
				}
				if tt.status != 0 && errorCode(t, err) != tt.status {
					t.Fatalf("expected status %d, got %d", tt.status, errorCode(t, err))
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestEnsureAgentDeletable(t *testing.T) {
	if err := ensureAgentDeletable(testUser(1, model.RoleRoot), &model.AiopsAgent{Builtin: true}); err == nil {
		t.Fatal("builtin agent should not be deletable")
	} else if code := errorCode(t, err); code != http.StatusForbidden {
		t.Fatalf("expected status %d, got %d", http.StatusForbidden, code)
	}
	custom := &model.AiopsAgent{Builtin: false, UserId: 7}
	if err := ensureAgentDeletable(testUser(7, model.RoleUser), custom); err != nil {
		t.Fatalf("owner should be able to delete custom agent: %v", err)
	}
}

func TestValidateAgentFieldsMaxIterations(t *testing.T) {
	_, _, maxIterations, _, err := validateAgentFields("inspection", model.AgentScenarioInspection, model.ApprovalPolicyNever, 0, 0, 300)
	if err != nil {
		t.Fatalf("max_iterations=0 should be allowed: %v", err)
	}
	if maxIterations != 0 {
		t.Fatalf("expected max_iterations=0 (unlimited), got %d", maxIterations)
	}

	_, _, maxIterations, _, err = validateAgentFields("inspection", model.AgentScenarioInspection, model.ApprovalPolicyNever, 50, 0, 300)
	if err != nil || maxIterations != 50 {
		t.Fatalf("max_iterations=50 should be allowed, got %d, err=%v", maxIterations, err)
	}

	for _, invalid := range []int{-1, maxIterationsLimit + 1} {
		_, _, _, _, err = validateAgentFields("inspection", model.AgentScenarioInspection, model.ApprovalPolicyNever, invalid, 0, 300)
		if err == nil {
			t.Fatalf("max_iterations=%d should be rejected", invalid)
		}
		if code := errorCode(t, err); code != http.StatusBadRequest {
			t.Fatalf("expected status %d for max_iterations=%d, got %d", http.StatusBadRequest, invalid, code)
		}
	}
}
