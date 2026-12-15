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

package kb

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"regexp"
	"sort"
	"strings"

	"github.com/caoyingjunz/pixiu/pkg/db"
	"github.com/caoyingjunz/pixiu/pkg/db/model"
)

const (
	embeddingBatchSize   = 64
	embeddingMaxBodySize = 20 << 20 // 20 MiB
)

var versionSuffixPattern = regexp.MustCompile(`/v[0-9]+$`)

// embeddingEndpoint resolves an OpenAI-compatible embeddings endpoint from a
// provider base_url, matching the version-suffix convention used elsewhere.
func embeddingEndpoint(baseURL string) (string, error) {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		return "", fmt.Errorf("ai provider base_url is empty")
	}
	if versionSuffixPattern.MatchString(base) {
		return base + "/embeddings", nil
	}
	return base + "/v1/embeddings", nil
}

type embeddingRequest struct {
	Model string   `json:"model"`
	Input []string `json:"input"`
}

type embeddingResponse struct {
	Data []struct {
		Embedding []float64 `json:"embedding"`
		Index     int       `json:"index"`
	} `json:"data"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

func (s *Service) resolveEmbeddingAccount(ctx context.Context, accountId int64) (*model.AiopsAccount, *model.AiopsProvider, error) {
	var account *model.AiopsAccount
	if accountId > 0 {
		object, err := s.factory.Aiops().Account().Get(ctx, accountId)
		if err != nil {
			return nil, nil, err
		}
		if object == nil {
			return nil, nil, fmt.Errorf("ai account %d not found", accountId)
		}
		account = object
	} else {
		if root, err := s.factory.User().GetRoot(ctx); err == nil && root != nil {
			accounts, listErr := s.factory.Aiops().Account().List(ctx, db.WithUser(root.Id))
			if listErr != nil {
				return nil, nil, listErr
			}
			if len(accounts) > 0 {
				account = &accounts[0]
			}
		}
		if account == nil {
			accounts, err := s.factory.Aiops().Account().List(ctx)
			if err != nil {
				return nil, nil, err
			}
			if len(accounts) == 0 {
				return nil, nil, fmt.Errorf("no ai account configured for embeddings")
			}
			account = &accounts[0]
		}
	}

	provider, err := s.factory.Aiops().Provider().Get(ctx, account.ProviderId)
	if err != nil {
		return nil, nil, err
	}
	if provider == nil {
		return nil, nil, fmt.Errorf("ai provider %d not found", account.ProviderId)
	}
	return account, provider, nil
}

// embedTexts computes embeddings best-effort. Callers treat errors as a signal
// to fall back to keyword retrieval.
func (s *Service) embedTexts(
	ctx context.Context,
	accountId int64,
	modelOverride string,
	texts []string,
) ([][]float64, string, error) {
	if len(texts) == 0 {
		return nil, "", nil
	}
	account, provider, err := s.resolveEmbeddingAccount(ctx, accountId)
	if err != nil {
		return nil, "", err
	}
	modelName := strings.TrimSpace(modelOverride)
	if modelName == "" {
		modelName = strings.TrimSpace(account.ModelName)
	}
	if modelName == "" {
		return nil, "", fmt.Errorf("embedding model is empty")
	}
	endpoint, err := embeddingEndpoint(provider.BaseURL)
	if err != nil {
		return nil, "", err
	}

	vectors := make([][]float64, 0, len(texts))
	for start := 0; start < len(texts); start += embeddingBatchSize {
		end := start + embeddingBatchSize
		if end > len(texts) {
			end = len(texts)
		}
		batch, err := s.embedBatch(ctx, endpoint, account.APIKey, modelName, texts[start:end])
		if err != nil {
			return nil, "", err
		}
		vectors = append(vectors, batch...)
	}
	if len(vectors) != len(texts) {
		return nil, "", fmt.Errorf("embedding count mismatch: got %d want %d", len(vectors), len(texts))
	}
	return vectors, modelName, nil
}

func (s *Service) embedBatch(
	ctx context.Context,
	endpoint, apiKey, modelName string,
	texts []string,
) ([][]float64, error) {
	payload, err := json.Marshal(embeddingRequest{Model: modelName, Input: texts})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if strings.TrimSpace(apiKey) != "" {
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(apiKey))
	}

	resp, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, embeddingMaxBodySize))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("embedding request failed with status %d: %s", resp.StatusCode, truncateRunes(strings.TrimSpace(string(body)), 300))
	}

	var parsed embeddingResponse
	if err = json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("decode embedding response: %w", err)
	}
	if parsed.Error != nil && parsed.Error.Message != "" {
		return nil, fmt.Errorf("embedding provider error: %s", parsed.Error.Message)
	}
	if len(parsed.Data) != len(texts) {
		return nil, fmt.Errorf("embedding provider returned %d vectors for %d inputs", len(parsed.Data), len(texts))
	}

	ordered := make([][]float64, len(texts))
	seen := make([]bool, len(texts))
	for _, item := range parsed.Data {
		if item.Index < 0 || item.Index >= len(texts) || seen[item.Index] {
			return nil, fmt.Errorf("embedding provider returned invalid index %d", item.Index)
		}
		seen[item.Index] = true
		ordered[item.Index] = item.Embedding
	}
	for i := range ordered {
		if len(ordered[i]) == 0 {
			return nil, fmt.Errorf("embedding provider returned empty vector for input %d", i)
		}
	}
	return ordered, nil
}

func encodeEmbedding(vector []float64) string {
	if len(vector) == 0 {
		return ""
	}
	data, err := json.Marshal(vector)
	if err != nil {
		return ""
	}
	return string(data)
}

func decodeEmbedding(raw string) ([]float64, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, fmt.Errorf("empty embedding")
	}
	var vector []float64
	if err := json.Unmarshal([]byte(raw), &vector); err != nil {
		return nil, err
	}
	return vector, nil
}

func cosineSimilarity(a, b []float64) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return 0
	}
	var dot, normA, normB float64
	for i := range a {
		dot += a[i] * b[i]
		normA += a[i] * a[i]
		normB += b[i] * b[i]
	}
	if normA == 0 || normB == 0 {
		return 0
	}
	return dot / (math.Sqrt(normA) * math.Sqrt(normB))
}

// mostCommonEmbeddingModel picks the embedding model used by the majority of
// chunks so query embeddings share the same vector space.
func mostCommonEmbeddingModel(chunks []model.AiopsKbChunk) string {
	counts := make(map[string]int)
	for i := range chunks {
		if strings.TrimSpace(chunks[i].Embedding) == "" {
			continue
		}
		name := strings.TrimSpace(chunks[i].EmbeddingModel)
		if name == "" {
			continue
		}
		counts[name]++
	}
	if len(counts) == 0 {
		return ""
	}
	names := make([]string, 0, len(counts))
	for name := range counts {
		names = append(names, name)
	}
	sort.Strings(names)
	best := names[0]
	for _, name := range names[1:] {
		if counts[name] > counts[best] || (counts[name] == counts[best] && name < best) {
			best = name
		}
	}
	return best
}
