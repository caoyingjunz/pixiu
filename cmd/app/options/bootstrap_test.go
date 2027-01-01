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

package options

import "testing"

func TestDefaultAiopsProviderCatalog(t *testing.T) {
	names := make(map[string]struct{}, len(defaultAiopsProviderCatalog))
	for _, p := range defaultAiopsProviderCatalog {
		if _, ok := names[p.Name]; ok {
			t.Errorf("duplicate provider name %q", p.Name)
		}
		names[p.Name] = struct{}{}

		if p.BaseURL == "" || p.Protocol == "" || p.MaxTokens <= 0 || !p.Builtin {
			t.Errorf("provider %q has invalid fields: %+v", p.Name, p)
		}
	}

	for _, p := range defaultAiopsProviderCatalog {
		if p.Name != "Atlas Cloud" {
			continue
		}
		if p.BaseURL != "https://api.atlascloud.ai/v1" || p.Protocol != "openai_chat" {
			t.Errorf("unexpected Atlas Cloud provider: %+v", p)
		}
		return
	}
	t.Error("Atlas Cloud provider not found in catalog")
}
