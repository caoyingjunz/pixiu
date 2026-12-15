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

// Package rca contains pure helpers to normalize the structured RCA output
// produced by the builtin RCA agent (JSON first, heading-based markdown
// fallback).
package rca

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

const (
	ConfidenceHigh   = "high"
	ConfidenceMedium = "medium"
	ConfidenceLow    = "low"

	maxTextRunes     = 4000
	maxEvidenceRunes = 1200
	maxTimelineRunes = 400
)

// EvidenceItem is one evidence chain entry citing a tool, KB document or event.
type EvidenceItem struct {
	Source string `json:"source"`
	Ref    string `json:"ref,omitempty"`
	Tool   string `json:"tool,omitempty"`
	Detail string `json:"detail"`
}

// ParsedResult is the normalized RCA report content.
type ParsedResult struct {
	Conclusion    string
	RootCause     string
	EvidenceChain []EvidenceItem
	Timeline      []string
	Confidence    string
}

// Parse extracts structured RCA fields from agent output. It first attempts to
// decode a JSON object (English or Chinese keys), then falls back to heading
// or key-value line parsing.
func Parse(text string) ParsedResult {
	raw := strings.TrimSpace(text)
	result := ParsedResult{Confidence: ConfidenceMedium}
	if raw == "" {
		result.Conclusion = "未能得出明确结论"
		result.RootCause = "未能确定根因"
		return result
	}
	if parsed, ok := parseJSON(raw); ok {
		result = parsed
	} else {
		result = parseText(raw)
	}
	finalize(&result, raw)
	return result
}

func parseJSON(raw string) (ParsedResult, bool) {
	start := strings.Index(raw, "{")
	end := strings.LastIndex(raw, "}")
	if start < 0 || end <= start {
		return ParsedResult{}, false
	}
	payload := raw[start : end+1]
	var object map[string]interface{}
	if err := json.Unmarshal([]byte(payload), &object); err != nil {
		return ParsedResult{}, false
	}
	known := false
	for _, key := range []string{
		"conclusion", "结论", "summary",
		"root_cause", "rootCause", "根因",
		"evidence_chain", "evidenceChain", "evidence", "证据链", "证据",
		"timeline", "时间线",
		"confidence", "置信度",
	} {
		if _, ok := object[key]; ok {
			known = true
			break
		}
	}
	if !known {
		return ParsedResult{}, false
	}
	result := ParsedResult{
		Conclusion: firstString(object, "conclusion", "结论", "summary"),
		RootCause:  firstString(object, "root_cause", "rootCause", "根因"),
		Confidence: NormalizeConfidence(firstString(object, "confidence", "置信度")),
	}
	if value, ok := firstValue(object, "evidence_chain", "evidenceChain", "evidence", "证据链", "证据"); ok {
		result.EvidenceChain = parseEvidence(value)
	}
	if value, ok := firstValue(object, "timeline", "时间线"); ok {
		result.Timeline = parseTimeline(value)
	}
	return result, true
}

func parseText(raw string) ParsedResult {
	result := ParsedResult{Confidence: ConfidenceMedium}
	confidenceRaw := ""
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	current := ""
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if key, value, ok := matchFieldLine(trimmed); ok {
			current = key
			switch key {
			case "conclusion":
				result.Conclusion = appendText(result.Conclusion, value)
			case "root_cause":
				result.RootCause = appendText(result.RootCause, value)
			case "confidence":
				if value != "" {
					confidenceRaw = value
				}
			case "evidence", "timeline":
				if value != "" {
					if key == "evidence" {
						result.EvidenceChain = append(result.EvidenceChain, EvidenceItem{Source: "model", Detail: cleanListItem(value)})
					} else {
						result.Timeline = append(result.Timeline, cleanListItem(value))
					}
				}
			}
			continue
		}
		bullet := isListItem(trimmed)
		text := cleanListItem(trimmed)
		if text == "" {
			continue
		}
		switch current {
		case "conclusion":
			result.Conclusion = appendText(result.Conclusion, text)
		case "root_cause":
			result.RootCause = appendText(result.RootCause, text)
		case "evidence":
			result.EvidenceChain = append(result.EvidenceChain, EvidenceItem{Source: "model", Detail: text})
		case "timeline":
			result.Timeline = append(result.Timeline, text)
		case "confidence":
			if confidenceRaw == "" {
				confidenceRaw = text
			}
		default:
			if bullet {
				continue
			}
			if result.Conclusion == "" {
				result.Conclusion = text
			}
		}
	}
	if confidenceRaw != "" {
		result.Confidence = NormalizeConfidence(confidenceRaw)
	}
	return result
}

func matchFieldLine(line string) (string, string, bool) {
	normalized := strings.TrimSpace(line)
	normalized = strings.TrimLeft(normalized, "#*- ")
	normalized = strings.TrimSpace(normalized)
	// Strip ordinal prefixes such as "1)" / "1." / "（1）".
	normalized = stripOrdinal(normalized)
	keyPart := normalized
	valuePart := ""
	if idx := strings.IndexAny(normalized, ":："); idx >= 0 {
		keyPart = normalized[:idx]
		valuePart = strings.TrimSpace(normalized[idx+len("："):])
		if strings.Contains(normalized[idx:idx+1], ":") {
			valuePart = strings.TrimSpace(normalized[idx+1:])
		}
	}
	keyPart = strings.ToLower(strings.TrimSpace(keyPart))
	keyPart = strings.Trim(keyPart, "*【】[]()（）")
	switch keyPart {
	case "结论", "总体结论", "conclusion", "summary":
		return "conclusion", valuePart, true
	case "根因", "根本原因", "root cause", "root_cause":
		return "root_cause", valuePart, true
	case "证据链", "证据", "evidence", "evidence chain", "evidence_chain":
		return "evidence", valuePart, true
	case "时间线", "timeline":
		return "timeline", valuePart, true
	case "置信度", "confidence":
		return "confidence", valuePart, true
	}
	if valuePart != "" {
		return "", "", false
	}
	return "", "", false
}

func stripOrdinal(s string) string {
	if s == "" {
		return s
	}
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	if i == 0 || i >= len(s) {
		return s
	}
	rest := ""
	switch s[i] {
	case '.', ')':
		rest = strings.TrimSpace(s[i+1:])
	default:
		if strings.HasPrefix(s[i:], "、") {
			rest = strings.TrimSpace(s[i+len("、"):])
		}
	}
	if rest != "" {
		return rest
	}
	return s
}

func isListItem(line string) bool {
	trimmed := strings.TrimSpace(line)
	if strings.HasPrefix(trimmed, "-") || strings.HasPrefix(trimmed, "*") || strings.HasPrefix(trimmed, "•") {
		return true
	}
	rest := stripOrdinal(trimmed)
	return rest != trimmed
}

func cleanListItem(line string) string {
	s := strings.TrimSpace(line)
	s = strings.TrimLeft(s, "-*• ")
	s = stripOrdinal(strings.TrimSpace(s))
	return strings.Trim(strings.TrimSpace(s), "*")
}

func appendText(existing, add string) string {
	add = strings.TrimSpace(add)
	if add == "" {
		return existing
	}
	if existing == "" {
		return add
	}
	return existing + "\n" + add
}

func firstString(object map[string]interface{}, keys ...string) string {
	value, ok := firstValue(object, keys...)
	if !ok {
		return ""
	}
	switch typed := value.(type) {
	case string:
		return strings.TrimSpace(typed)
	case json.Number:
		return typed.String()
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64)
	default:
		return fmt.Sprintf("%v", typed)
	}
}

func firstValue(object map[string]interface{}, keys ...string) (interface{}, bool) {
	for _, key := range keys {
		if value, ok := object[key]; ok && value != nil {
			return value, true
		}
	}
	return nil, false
}

func parseEvidence(value interface{}) []EvidenceItem {
	items := make([]EvidenceItem, 0)
	switch typed := value.(type) {
	case string:
		for _, line := range strings.Split(typed, "\n") {
			line = cleanListItem(line)
			if line != "" {
				items = append(items, EvidenceItem{Source: "model", Detail: line})
			}
		}
	case []interface{}:
		for _, entry := range typed {
			if item, ok := parseEvidenceEntry(entry); ok {
				items = append(items, item)
			}
		}
	case map[string]interface{}:
		if item, ok := parseEvidenceEntry(typed); ok {
			items = append(items, item)
		}
	}
	return items
}

func parseEvidenceEntry(entry interface{}) (EvidenceItem, bool) {
	switch typed := entry.(type) {
	case string:
		text := strings.TrimSpace(typed)
		if text == "" {
			return EvidenceItem{}, false
		}
		return EvidenceItem{Source: "model", Detail: text}, true
	case map[string]interface{}:
		item := EvidenceItem{
			Source: firstString(typed, "source", "来源"),
			Ref:    firstString(typed, "ref", "reference", "引用", "document", "citation"),
			Tool:   firstString(typed, "tool", "工具"),
			Detail: firstString(typed, "detail", "description", "evidence", "content", "text", "描述", "内容"),
		}
		if item.Source == "" {
			if item.Tool != "" {
				item.Source = "tool"
			} else {
				item.Source = "model"
			}
		}
		if item.Detail == "" {
			keys := make([]string, 0, len(typed))
			for key := range typed {
				keys = append(keys, key)
			}
			sort.Strings(keys)
			parts := make([]string, 0, len(keys))
			for _, key := range keys {
				if value, ok := typed[key].(string); ok && strings.TrimSpace(value) != "" {
					parts = append(parts, strings.TrimSpace(value))
				}
			}
			item.Detail = strings.Join(parts, "; ")
		}
		if item.Detail == "" && item.Ref == "" && item.Tool == "" {
			return EvidenceItem{}, false
		}
		return item, true
	default:
		return EvidenceItem{}, false
	}
}

func parseTimeline(value interface{}) []string {
	items := make([]string, 0)
	switch typed := value.(type) {
	case string:
		for _, line := range strings.Split(typed, "\n") {
			line = cleanListItem(line)
			if line != "" {
				items = append(items, line)
			}
		}
	case []interface{}:
		for _, entry := range typed {
			switch item := entry.(type) {
			case string:
				if text := strings.TrimSpace(item); text != "" {
					items = append(items, text)
				}
			case map[string]interface{}:
				timePart := firstString(item, "time", "timestamp", "at", "时间")
				eventPart := firstString(item, "event", "description", "detail", "text", "事件", "描述")
				if timePart != "" && eventPart != "" {
					items = append(items, timePart+" "+eventPart)
				} else if eventPart != "" {
					items = append(items, eventPart)
				} else if timePart != "" {
					items = append(items, timePart)
				}
			}
		}
	}
	return items
}

// NormalizeConfidence maps raw confidence values (English, Chinese or numeric)
// to high/medium/low. Unrecognized values default to medium.
func NormalizeConfidence(raw string) string {
	value := strings.TrimSpace(strings.ToLower(raw))
	value = strings.Trim(value, "'\"`。.!！[]()（）")
	switch value {
	case "high", "高", "较高", "很高", "非常确定":
		return ConfidenceHigh
	case "medium", "mid", "moderate", "中", "中等", "一般", "较中":
		return ConfidenceMedium
	case "low", "低", "较低", "moyenne":
		return ConfidenceLow
	}
	value = strings.TrimSuffix(value, "%")
	if number, err := strconv.ParseFloat(strings.TrimSpace(value), 64); err == nil {
		if number > 1 {
			number = number / 100
		}
		switch {
		case number >= 0.75:
			return ConfidenceHigh
		case number >= 0.4:
			return ConfidenceMedium
		default:
			return ConfidenceLow
		}
	}
	return ConfidenceMedium
}

func finalize(result *ParsedResult, raw string) {
	result.Conclusion = truncateRunes(strings.TrimSpace(result.Conclusion), maxTextRunes)
	result.RootCause = truncateRunes(strings.TrimSpace(result.RootCause), maxTextRunes)
	if result.Conclusion == "" {
		result.Conclusion = truncateRunes(firstNonEmptyLine(raw), maxTextRunes)
	}
	if result.Conclusion == "" {
		result.Conclusion = "未能得出明确结论"
	}
	if result.RootCause == "" {
		result.RootCause = result.Conclusion
	}
	if result.Confidence == "" {
		result.Confidence = ConfidenceMedium
	} else {
		result.Confidence = NormalizeConfidence(result.Confidence)
	}
	cleanedEvidence := make([]EvidenceItem, 0, len(result.EvidenceChain))
	for _, item := range result.EvidenceChain {
		item.Detail = truncateRunes(strings.TrimSpace(item.Detail), maxEvidenceRunes)
		if item.Source == "" {
			if item.Tool != "" {
				item.Source = "tool"
			} else {
				item.Source = "model"
			}
		}
		if item.Detail == "" && item.Ref == "" && item.Tool == "" {
			continue
		}
		cleanedEvidence = append(cleanedEvidence, item)
	}
	result.EvidenceChain = cleanedEvidence
	cleanedTimeline := make([]string, 0, len(result.Timeline))
	for _, line := range result.Timeline {
		line = truncateRunes(strings.TrimSpace(line), maxTimelineRunes)
		if line != "" {
			cleanedTimeline = append(cleanedTimeline, line)
		}
	}
	result.Timeline = cleanedTimeline
}

func firstNonEmptyLine(raw string) string {
	for _, line := range strings.Split(raw, "\n") {
		line = cleanListItem(strings.TrimSpace(line))
		if line != "" {
			return line
		}
	}
	return ""
}

func truncateRunes(text string, max int) string {
	if max <= 0 {
		return ""
	}
	runes := []rune(text)
	if len(runes) <= max {
		return text
	}
	return string(runes[:max])
}
