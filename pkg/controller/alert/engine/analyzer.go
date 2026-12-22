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
	"context"
	"sync"
	"time"

	"k8s.io/klog/v2"

	"github.com/caoyingjunz/pixiu/pkg/db"
	"github.com/caoyingjunz/pixiu/pkg/db/model"
)

const eventAnalyzerTimeout = 2 * time.Minute

// EventAnalyzer enriches a newly fired alert event (e.g. AI summary).
// Implementations must be safe for concurrent use. The engine invokes them
// asynchronously so alert triggering never blocks on analysis.
type EventAnalyzer interface {
	AnalyzeEvent(ctx context.Context, event *model.AlertEvent) error
}

var (
	eventAnalyzerMu sync.RWMutex
	eventAnalyzers  []EventAnalyzer
)

// RegisterEventAnalyzer registers an analyzer invoked after a new alert event
// is created. Called once during startup wiring.
func RegisterEventAnalyzer(analyzer EventAnalyzer) {
	if analyzer == nil {
		return
	}
	eventAnalyzerMu.Lock()
	eventAnalyzers = append(eventAnalyzers, analyzer)
	eventAnalyzerMu.Unlock()
}

func notifyEventAnalyzers(event *model.AlertEvent) {
	if event == nil {
		return
	}
	eventAnalyzerMu.RLock()
	if len(eventAnalyzers) == 0 {
		eventAnalyzerMu.RUnlock()
		return
	}
	analyzers := make([]EventAnalyzer, len(eventAnalyzers))
	copy(analyzers, eventAnalyzers)
	eventAnalyzerMu.RUnlock()

	for _, analyzer := range analyzers {
		analyzer := analyzer
		eventCopy := *event
		go func() {
			defer func() {
				if r := recover(); r != nil {
					klog.Errorf("alert event analyzer panicked for event(%d): %v", eventCopy.Id, r)
				}
			}()
			ctx, cancel := context.WithTimeout(db.WithDBContext(context.Background()), eventAnalyzerTimeout)
			defer cancel()
			if err := analyzer.AnalyzeEvent(ctx, &eventCopy); err != nil {
				klog.Errorf("alert event analyzer failed for event(%d): %v", eventCopy.Id, err)
			}
		}()
	}
}
