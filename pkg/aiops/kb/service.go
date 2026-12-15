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

// Package kb implements the AIOps knowledge base: document CRUD, rune-based
// chunking, best-effort OpenAI-compatible embeddings and hybrid
// keyword/vector retrieval. When no embedding account/provider is available
// (or the endpoint fails) retrieval degrades to keyword scoring.
package kb

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"k8s.io/klog/v2"

	"github.com/caoyingjunz/pixiu/pkg/db"
	"github.com/caoyingjunz/pixiu/pkg/db/model"
	utilerrors "github.com/caoyingjunz/pixiu/pkg/util/errors"
)

const (
	searchSnippetMaxRunes = 600
	cosineWeight          = 5.0
	cosineMinThreshold    = 0.05
	defaultSearchTopK     = 10
	maxSearchTopK         = 50
)

// ErrDocumentNotFound is returned when a knowledge base document does not exist.
var ErrDocumentNotFound = errors.New("kb document not found")

// DocumentInput carries create/update fields for a knowledge base document.
type DocumentInput struct {
	Title          string
	Category       string
	Tags           string
	Source         string
	Content        string
	Enabled        *bool
	AccountId      int64
	EmbeddingModel string
}

// SearchResult is one retrieved knowledge base chunk with its citation info.
type SearchResult struct {
	DocumentId int64   `json:"document_id"`
	Title      string  `json:"title"`
	Category   string  `json:"category"`
	Tags       string  `json:"tags"`
	Source     string  `json:"source"`
	Seq        int     `json:"seq"`
	Content    string  `json:"content"`
	Score      float64 `json:"score"`
}

// Service provides knowledge base persistence and retrieval operations.
type Service struct {
	factory db.ShareDaoFactory
	client  *http.Client
}

// New creates a KB service bound to the given DAO factory.
func New(factory db.ShareDaoFactory) *Service {
	return &Service{
		factory: factory,
		client:  &http.Client{Timeout: 30 * time.Second},
	}
}

// CreateDocument chunks/embeds the content and persists the document + chunks.
func (s *Service) CreateDocument(ctx context.Context, input *DocumentInput, userId int64) (*model.AiopsKbDocument, error) {
	if input == nil {
		return nil, fmt.Errorf("document input is required")
	}
	title := strings.TrimSpace(input.Title)
	if title == "" {
		return nil, fmt.Errorf("title is required")
	}
	content := strings.TrimSpace(input.Content)
	enabled := true
	if input.Enabled != nil {
		enabled = *input.Enabled
	}

	texts := ChunkContent(content, DefaultChunkSize, DefaultChunkOverlap)
	chunks := s.buildChunks(ctx, input, texts)

	document := &model.AiopsKbDocument{
		Title:      title,
		Category:   strings.TrimSpace(input.Category),
		Tags:       strings.TrimSpace(input.Tags),
		Source:     strings.TrimSpace(input.Source),
		Content:    content,
		Enabled:    enabled,
		ChunkCount: len(chunks),
		Status:     model.KbDocumentStatusReady,
		UserId:     userId,
	}
	created, err := s.factory.Aiops().KbDocument().Create(ctx, document)
	if err != nil {
		return nil, err
	}
	if err = s.factory.Aiops().KbChunk().ReplaceForDocument(ctx, created.Id, chunks); err != nil {
		klog.Errorf("failed to persist kb chunks for document(%d): %v", created.Id, err)
		created.Status = model.KbDocumentStatusError
		if updErr := s.factory.Aiops().KbDocument().Update(ctx, created.Id, created.ResourceVersion, map[string]interface{}{
			"status": model.KbDocumentStatusError,
		}); updErr != nil {
			klog.Warningf("failed to mark kb document(%d) error: %v", created.Id, updErr)
		}
	}
	return created, nil
}

// UpdateDocument replaces the document fields and rebuilds its chunks.
func (s *Service) UpdateDocument(ctx context.Context, id int64, input *DocumentInput) (*model.AiopsKbDocument, error) {
	if input == nil {
		return nil, fmt.Errorf("document input is required")
	}
	existing, err := s.factory.Aiops().KbDocument().Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if existing == nil {
		return nil, ErrDocumentNotFound
	}
	title := strings.TrimSpace(input.Title)
	if title == "" {
		return nil, fmt.Errorf("title is required")
	}
	content := strings.TrimSpace(input.Content)
	enabled := existing.Enabled
	if input.Enabled != nil {
		enabled = *input.Enabled
	}

	texts := ChunkContent(content, DefaultChunkSize, DefaultChunkOverlap)
	chunks := s.buildChunks(ctx, input, texts)

	updates := map[string]interface{}{
		"title":       title,
		"category":    strings.TrimSpace(input.Category),
		"tags":        strings.TrimSpace(input.Tags),
		"source":      strings.TrimSpace(input.Source),
		"content":     content,
		"enabled":     enabled,
		"chunk_count": len(chunks),
		"status":      model.KbDocumentStatusReady,
	}
	if err = s.factory.Aiops().KbDocument().Update(ctx, id, existing.ResourceVersion, updates); err != nil {
		if errors.Is(err, utilerrors.ErrRecordNotFound) {
			return nil, ErrDocumentNotFound
		}
		return nil, err
	}
	if err = s.factory.Aiops().KbChunk().ReplaceForDocument(ctx, id, chunks); err != nil {
		klog.Errorf("failed to rebuild kb chunks for document(%d): %v", id, err)
		if updErr := s.factory.Aiops().KbDocument().Update(ctx, id, existing.ResourceVersion+1, map[string]interface{}{
			"status": model.KbDocumentStatusError,
		}); updErr != nil {
			klog.Warningf("failed to mark kb document(%d) error: %v", id, updErr)
		}
		return nil, err
	}
	return s.factory.Aiops().KbDocument().Get(ctx, id)
}

// DeleteDocument removes a document and all its chunks.
func (s *Service) DeleteDocument(ctx context.Context, id int64) error {
	existing, err := s.factory.Aiops().KbDocument().Get(ctx, id)
	if err != nil {
		return err
	}
	if existing == nil {
		return ErrDocumentNotFound
	}
	if err = s.factory.Aiops().KbChunk().DeleteByDocumentId(ctx, id); err != nil {
		return err
	}
	if err = s.factory.Aiops().KbDocument().Delete(ctx, id); err != nil {
		if errors.Is(err, utilerrors.ErrRecordNotFound) {
			return ErrDocumentNotFound
		}
		return err
	}
	return nil
}

// GetDocument loads one document by id (nil when absent).
func (s *Service) GetDocument(ctx context.Context, id int64) (*model.AiopsKbDocument, error) {
	return s.factory.Aiops().KbDocument().Get(ctx, id)
}

// ListDocuments lists documents with the caller supplied DAO options.
func (s *Service) ListDocuments(ctx context.Context, opts ...db.Options) ([]model.AiopsKbDocument, error) {
	return s.factory.Aiops().KbDocument().List(ctx, opts...)
}

func (s *Service) buildChunks(
	ctx context.Context,
	input *DocumentInput,
	texts []string,
) []model.AiopsKbChunk {
	if len(texts) == 0 {
		return nil
	}
	embeddings, embeddingModel, embedErr := s.embedTexts(ctx, input.AccountId, input.EmbeddingModel, texts)
	if embedErr != nil {
		klog.V(2).Infof("kb embedding unavailable, falling back to keyword retrieval: %v", embedErr)
		embeddings = nil
		embeddingModel = ""
	}
	chunks := make([]model.AiopsKbChunk, 0, len(texts))
	for i, text := range texts {
		chunk := model.AiopsKbChunk{
			Seq:        i,
			Content:    text,
			TokenCount: estimateTokenCount(text),
		}
		if i < len(embeddings) && len(embeddings[i]) > 0 {
			chunk.Embedding = encodeEmbedding(embeddings[i])
			chunk.EmbeddingModel = embeddingModel
		}
		chunks = append(chunks, chunk)
	}
	return chunks
}

// Search retrieves the most relevant chunks for a query. It always performs
// keyword scoring over enabled documents and adds cosine similarity boosts
// when embeddings are available for both the query and the chunks.
func (s *Service) Search(ctx context.Context, query string, topK int) ([]SearchResult, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return []SearchResult{}, nil
	}
	if topK <= 0 {
		topK = defaultSearchTopK
	}
	if topK > maxSearchTopK {
		topK = maxSearchTopK
	}

	documents, err := s.factory.Aiops().KbDocument().List(ctx, db.WithKbDocumentEnabled(true))
	if err != nil {
		return nil, err
	}
	if len(documents) == 0 {
		return []SearchResult{}, nil
	}
	docMap := make(map[int64]*model.AiopsKbDocument, len(documents))
	ids := make([]int64, 0, len(documents))
	for i := range documents {
		doc := &documents[i]
		docMap[doc.Id] = doc
		ids = append(ids, doc.Id)
	}

	chunks, err := s.factory.Aiops().KbChunk().List(ctx, db.WithKbDocumentIds(ids))
	if err != nil {
		return nil, err
	}
	if len(chunks) == 0 {
		return []SearchResult{}, nil
	}

	queryEmbedding := s.queryEmbedding(ctx, query, chunks)
	tokens := tokenizeQuery(query)

	results := make([]SearchResult, 0)
	for i := range chunks {
		chunk := &chunks[i]
		doc, ok := docMap[chunk.DocumentId]
		if !ok {
			continue
		}
		keyword := keywordScore(tokens, chunk, doc)
		cosine := 0.0
		if len(queryEmbedding) > 0 && strings.TrimSpace(chunk.Embedding) != "" {
			if vector, decodeErr := decodeEmbedding(chunk.Embedding); decodeErr == nil {
				cosine = cosineSimilarity(queryEmbedding, vector)
			}
		}
		if keyword <= 0 && cosine <= cosineMinThreshold {
			continue
		}
		score := keyword
		if cosine > cosineMinThreshold {
			score += cosineWeight * cosine
		}
		results = append(results, SearchResult{
			DocumentId: doc.Id,
			Title:      doc.Title,
			Category:   doc.Category,
			Tags:       doc.Tags,
			Source:     doc.Source,
			Seq:        chunk.Seq,
			Content:    truncateRunes(strings.TrimSpace(chunk.Content), searchSnippetMaxRunes),
			Score:      score,
		})
	}

	sort.SliceStable(results, func(i, j int) bool {
		if results[i].Score != results[j].Score {
			return results[i].Score > results[j].Score
		}
		if results[i].DocumentId != results[j].DocumentId {
			return results[i].DocumentId < results[j].DocumentId
		}
		return results[i].Seq < results[j].Seq
	})
	if len(results) > topK {
		results = results[:topK]
	}
	return results, nil
}

func (s *Service) queryEmbedding(ctx context.Context, query string, chunks []model.AiopsKbChunk) []float64 {
	modelName := mostCommonEmbeddingModel(chunks)
	if modelName == "" {
		return nil
	}
	vectors, _, err := s.embedTexts(ctx, 0, modelName, []string{query})
	if err != nil || len(vectors) != 1 {
		return nil
	}
	return vectors[0]
}

func tokenizeQuery(query string) []string {
	tokens := make([]string, 0)
	seen := make(map[string]struct{})
	add := func(token string) {
		if token == "" {
			return
		}
		if _, ok := seen[token]; ok {
			return
		}
		seen[token] = struct{}{}
		tokens = append(tokens, token)
	}

	var ascii []rune
	var cjk []rune
	flushASCII := func() {
		if len(ascii) >= 2 {
			add(string(ascii))
		}
		ascii = ascii[:0]
	}
	flushCJK := func() {
		if len(cjk) == 0 {
			return
		}
		if len(cjk) == 1 {
			add(string(cjk))
			cjk = cjk[:0]
			return
		}
		for i := 0; i+1 < len(cjk); i++ {
			add(string(cjk[i : i+2]))
		}
		cjk = cjk[:0]
	}

	for _, r := range strings.ToLower(strings.TrimSpace(query)) {
		switch {
		case unicode.Is(unicode.Han, r):
			flushASCII()
			cjk = append(cjk, r)
		case isASCIIAlnum(r):
			flushCJK()
			ascii = append(ascii, r)
		default:
			flushASCII()
			flushCJK()
		}
	}
	flushASCII()
	flushCJK()
	return tokens
}

func isASCIIAlnum(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_'
}

func keywordScore(tokens []string, chunk *model.AiopsKbChunk, doc *model.AiopsKbDocument) float64 {
	if len(tokens) == 0 || chunk == nil || doc == nil {
		return 0
	}
	lowerContent := strings.ToLower(chunk.Content)
	lowerTitle := strings.ToLower(doc.Title)
	lowerCategory := strings.ToLower(doc.Category)
	lowerTags := strings.ToLower(doc.Tags)

	var score float64
	for _, token := range tokens {
		weight := float64(utf8.RuneCountInString(token))
		if weight <= 0 {
			weight = 1
		}
		count := strings.Count(lowerContent, token)
		if count > 5 {
			count = 5
		}
		score += float64(count) * weight
		if strings.Contains(lowerTitle, token) {
			score += 2 * weight
		}
		if lowerCategory != "" && strings.Contains(lowerCategory, token) {
			score += 1.5 * weight
		}
		if lowerTags != "" && strings.Contains(lowerTags, token) {
			score += 1.5 * weight
		}
	}
	return score
}
