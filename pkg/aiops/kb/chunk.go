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
	"strings"
	"unicode/utf8"
)

const (
	// DefaultChunkSize is the target chunk length measured in runes.
	DefaultChunkSize = 800
	// DefaultChunkOverlap keeps adjacent chunks contextually linked.
	DefaultChunkOverlap = 100
)

// ChunkContent splits text into overlapping rune windows. It prefers to break
// on newlines near the end of each window so paragraphs stay coherent.
func ChunkContent(content string, size, overlap int) []string {
	content = strings.ReplaceAll(content, "\r\n", "\n")
	content = strings.TrimSpace(content)
	if content == "" {
		return nil
	}
	if size <= 0 {
		size = DefaultChunkSize
	}
	if overlap < 0 || overlap >= size {
		overlap = DefaultChunkOverlap
	}
	if overlap >= size {
		overlap = size / 4
	}

	runes := []rune(content)
	if len(runes) <= size {
		return []string{content}
	}

	chunks := make([]string, 0, len(runes)/size+1)
	start := 0
	for start < len(runes) {
		end := start + size
		if end >= len(runes) {
			chunk := strings.TrimSpace(string(runes[start:]))
			if chunk != "" {
				chunks = append(chunks, chunk)
			}
			break
		}

		breakPoint := end
		if searchFrom := start + size*3/4; searchFrom < end {
			for i := end - 1; i >= searchFrom; i-- {
				if runes[i] == '\n' {
					breakPoint = i + 1
					break
				}
			}
		}

		chunk := strings.TrimSpace(string(runes[start:breakPoint]))
		if chunk != "" {
			chunks = append(chunks, chunk)
		}
		next := breakPoint - overlap
		if next <= start {
			next = breakPoint
		}
		start = next
	}
	return chunks
}

// estimateTokenCount is a cheap language-agnostic token approximation.
func estimateTokenCount(text string) int {
	count := utf8.RuneCountInString(strings.TrimSpace(text))
	if count <= 0 {
		return 0
	}
	tokens := (count + 3) / 4
	if tokens < 1 {
		tokens = 1
	}
	return tokens
}

func truncateRunes(text string, max int) string {
	if max <= 0 {
		return ""
	}
	runes := []rune(text)
	if len(runes) <= max {
		return text
	}
	return string(runes[:max]) + "..."
}
