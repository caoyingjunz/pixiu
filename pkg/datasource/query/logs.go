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

package query

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/caoyingjunz/pixiu/pkg/db/model"
)

// LogEntry is one normalized log line from a log datasource.
type LogEntry struct {
	Timestamp int64             `json:"timestamp"` // Unix milliseconds
	Message   string            `json:"message"`
	Labels    map[string]string `json:"labels"`
}

// LogQuery describes a log search against a log datasource.
type LogQuery struct {
	Namespace string
	Pod       string
	Container string
	Keyword   string
	Level     string // Optional normalized log level filter: debug/info/warn/error/fatal (comma separated)
	Index     string // Optional Elasticsearch index pattern
	Start     int64  // Unix seconds
	End       int64  // Unix seconds
	Limit     int
}

// QueryLogs queries logs from a configured Pixiu log datasource.
// Currently Loki is supported; ES / VictoriaLogs return an explicit error.
func (c *Client) QueryLogs(ctx context.Context, ds *model.Datasource, q LogQuery) ([]LogEntry, error) {
	if ds == nil {
		return nil, fmt.Errorf("datasource is nil")
	}
	if q.Limit <= 0 {
		q.Limit = 100
	}
	if q.Limit > 500 {
		q.Limit = 500
	}
	now := time.Now()
	if q.End <= 0 {
		q.End = now.Unix()
	}
	if q.Start <= 0 {
		q.Start = q.End - int64(time.Hour/time.Second)
	}
	if q.Start >= q.End {
		return nil, fmt.Errorf("invalid log time range: start must be before end")
	}
	switch ds.SubType {
	case model.DatasourceSubTypeLoki:
		return c.lokiQueryLogs(ctx, ds, q)
	case model.DatasourceSubTypeES:
		return c.esQueryLogs(ctx, ds, q)
	case model.DatasourceSubTypeVictoriaLogs:
		return c.victoriaLogsQueryLogs(ctx, ds, q)
	default:
		return nil, fmt.Errorf("unsupported datasource sub_type %q", ds.SubType)
	}
}

func NormalizeLogLevels(raw string) ([]string, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	seen := map[string]bool{}
	levels := make([]string, 0)
	for _, part := range strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == ' ' || r == '/' }) {
		value := strings.ToLower(strings.TrimSpace(part))
		if value == "" {
			continue
		}
		var level string
		switch value {
		case "debug", "trace":
			level = "debug"
		case "info", "information":
			level = "info"
		case "warn", "warning":
			level = "warn"
		case "error", "err":
			level = "error"
		case "fatal", "panic", "critical", "crit":
			level = "fatal"
		default:
			return nil, fmt.Errorf("unsupported log level %q (supported: debug, info, warn, error, fatal)", part)
		}
		if !seen[level] {
			seen[level] = true
			levels = append(levels, level)
		}
	}
	return levels, nil
}

func buildLokiLevelFilter(levels []string) string {
	if len(levels) == 0 {
		return ""
	}
	alternatives := make([]string, 0, len(levels))
	for _, level := range levels {
		alternatives = append(alternatives, level)
		if level == "error" {
			alternatives = append(alternatives, "err")
		}
	}
	regex := `(?i)(?:"?(?:level|severity|lvl)"?\s*[:=]\s*"?(` + strings.Join(alternatives, "|") + `)"?|(` + strings.Join(alternatives, "|") + `))`
	return ` |~ "` + escapeLogQLString(regex) + `"`
}

func (c *Client) lokiQueryLogs(ctx context.Context, ds *model.Datasource, q LogQuery) ([]LogEntry, error) {
	levels, err := NormalizeLogLevels(q.Level)
	if err != nil {
		return nil, err
	}
	selector := buildLokiLogSelector(q.Namespace, q.Pod, q.Container)
	keyword := strings.TrimSpace(q.Keyword)
	if keyword != "" {
		selector = selector + ` |= "` + escapeLogQLString(keyword) + `"`
	}
	selector += buildLokiLevelFilter(levels)
	params := url.Values{}
	params.Set("query", selector)
	params.Set("limit", strconv.Itoa(q.Limit))
	params.Set("direction", "backward")
	params.Set("start", strconv.FormatInt(q.Start*int64(time.Second), 10))
	params.Set("end", strconv.FormatInt(q.End*int64(time.Second), 10))
	body, status, err := c.Do(ctx, ds, Request{
		Method:  http.MethodGet,
		APIPath: "/loki/api/v1/query_range",
		Query:   params,
	})
	if err != nil {
		return nil, err
	}
	if status < http.StatusOK || status >= http.StatusMultipleChoices {
		return nil, fmt.Errorf("loki query_range status %d: %s", status, truncateForError(string(body)))
	}
	entries, err := ParseLokiQueryRangeResponse(body)
	if err != nil {
		return nil, err
	}
	if len(entries) > q.Limit {
		entries = entries[:q.Limit]
	}
	return entries, nil
}

func escapeLogQLString(value string) string {
	value = strings.ReplaceAll(value, `\`, `\\`)
	return strings.ReplaceAll(value, `"`, `\"`)
}

func buildLokiLogSelector(namespace, pod, container string) string {
	parts := make([]string, 0, 3)
	if ns := strings.TrimSpace(namespace); ns != "" {
		parts = append(parts, `namespace="`+escapeLogQLString(ns)+`"`)
	}
	if p := strings.TrimSpace(pod); p != "" {
		parts = append(parts, `pod="`+escapeLogQLString(p)+`"`)
	}
	if c := strings.TrimSpace(container); c != "" {
		parts = append(parts, `container="`+escapeLogQLString(c)+`"`)
	}
	if len(parts) == 0 {
		// Loki requires at least one non-empty stream selector.
		parts = append(parts, `namespace=~".+"`)
	}
	return "{" + strings.Join(parts, ", ") + "}"
}

func escapeLuceneValue(value string) string {
	replacer := strings.NewReplacer(`\`, `\\`, `"`, `\"`)
	return replacer.Replace(value)
}

func buildESQuery(namespace, pod, container, keyword string, levels []string, start, end int64) string {
	parts := make([]string, 0, 5)
	if namespace != "" {
		v := escapeLuceneValue(namespace)
		parts = append(parts, fmt.Sprintf(`(kubernetes.namespace:"%s" OR namespace:"%s" OR kubernetes.namespace_name:"%s")`, v, v, v))
	}
	if pod != "" {
		v := escapeLuceneValue(pod)
		parts = append(parts, fmt.Sprintf(`(kubernetes.pod.name:"%s" OR pod:"%s" OR pod_name:"%s")`, v, v, v))
	}
	if container != "" {
		v := escapeLuceneValue(container)
		parts = append(parts, fmt.Sprintf(`(kubernetes.container.name:"%s" OR container:"%s" OR container_name:"%s")`, v, v, v))
	}
	if keyword != "" {
		parts = append(parts, fmt.Sprintf(`"*%s*"`, escapeLuceneValue(keyword)))
	}
	if len(levels) > 0 {
		levelAlternatives := make([]string, 0, len(levels)*3)
		for _, level := range levels {
			v := escapeLuceneValue(level)
			levelAlternatives = append(levelAlternatives,
				fmt.Sprintf(`level:"%s"`, v),
				fmt.Sprintf(`log.level:"%s"`, v),
				fmt.Sprintf(`severity:"%s"`, v),
			)
		}
		parts = append(parts, "("+strings.Join(levelAlternatives, " OR ")+")")
	}
	if start > 0 && end > start {
		startText := time.Unix(start, 0).UTC().Format(time.RFC3339)
		endText := time.Unix(end, 0).UTC().Format(time.RFC3339)
		timeAlternatives := []string{
			fmt.Sprintf(`@timestamp:["%s" TO "%s"]`, startText, endText),
			fmt.Sprintf(`time:["%s" TO "%s"]`, startText, endText),
			fmt.Sprintf(`timestamp:["%s" TO "%s"]`, startText, endText),
		}
		parts = append(parts, "("+strings.Join(timeAlternatives, " OR ")+")")
	}
	return strings.Join(parts, " AND ")
}

func (c *Client) esQueryLogs(ctx context.Context, ds *model.Datasource, q LogQuery) ([]LogEntry, error) {
	index := strings.TrimSpace(q.Index)
	if index != "" && strings.ContainsAny(index, `/\?#`) {
		return nil, fmt.Errorf("invalid elasticsearch index pattern %q", index)
	}
	apiPath := "/_search"
	if index != "" {
		apiPath = "/" + index + "/_search"
	}
	levels, err := NormalizeLogLevels(q.Level)
	if err != nil {
		return nil, err
	}
	params := url.Values{}
	params.Set("size", strconv.Itoa(q.Limit))
	if queryString := buildESQuery(q.Namespace, q.Pod, q.Container, q.Keyword, levels, q.Start, q.End); queryString != "" {
		params.Set("q", queryString)
	}
	params.Set("sort", "@timestamp:desc")
	body, status, err := c.Do(ctx, ds, Request{Method: http.MethodGet, APIPath: apiPath, Query: params})
	if err != nil {
		return nil, err
	}
	if status == http.StatusBadRequest {
		// Index may not map @timestamp; retry without sort and sort locally.
		params.Del("sort")
		body, status, err = c.Do(ctx, ds, Request{Method: http.MethodGet, APIPath: apiPath, Query: params})
		if err != nil {
			return nil, err
		}
	}
	if status < http.StatusOK || status >= http.StatusMultipleChoices {
		return nil, fmt.Errorf("elasticsearch search status %d: %s", status, truncateForError(string(body)))
	}
	entries, err := ParseElasticsearchLogResponse(body)
	if err != nil {
		return nil, err
	}
	if len(entries) > q.Limit {
		entries = entries[:q.Limit]
	}
	return entries, nil
}

type esSearchResponse struct {
	Hits struct {
		Hits []struct {
			Index  string                 `json:"_index"`
			Source map[string]interface{} `json:"_source"`
		} `json:"hits"`
	} `json:"hits"`
	Error interface{} `json:"error"`
}

// ParseElasticsearchLogResponse parses Elasticsearch /_search hits into log entries.
func ParseElasticsearchLogResponse(body []byte) ([]LogEntry, error) {
	var resp esSearchResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("invalid elasticsearch response: %w", err)
	}
	if resp.Error != nil {
		data, _ := json.Marshal(resp.Error)
		return nil, fmt.Errorf("elasticsearch error: %s", truncateForError(string(data)))
	}
	entries := make([]LogEntry, 0, len(resp.Hits.Hits))
	for _, hit := range resp.Hits.Hits {
		source := hit.Source
		if len(source) == 0 {
			continue
		}
		ts := esTimestampMs(source)
		message := esMessage(source)
		if message == "" {
			continue
		}
		labels := map[string]string{}
		if hit.Index != "" {
			labels["_index"] = hit.Index
		}
		labels["namespace"] = esNestedString(source, "kubernetes", "namespace")
		if labels["namespace"] == "" {
			labels["namespace"] = stringValue(source["namespace"])
		}
		labels["pod"] = esNestedString(source, "kubernetes", "pod", "name")
		if labels["pod"] == "" {
			labels["pod"] = stringValue(source["pod"])
		}
		if labels["pod"] == "" {
			labels["pod"] = stringValue(source["pod_name"])
		}
		labels["container"] = esNestedString(source, "kubernetes", "container", "name")
		if labels["container"] == "" {
			labels["container"] = stringValue(source["container"])
		}
		entries = append(entries, LogEntry{Timestamp: ts, Message: message, Labels: labels})
	}
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].Timestamp > entries[j].Timestamp })
	return entries, nil
}

func esTimestampMs(source map[string]interface{}) int64 {
	for _, key := range []string{"@timestamp", "timestamp", "time"} {
		if ts, ok := parseESTime(source[key]); ok {
			return ts
		}
	}
	return 0
}

func parseESTime(v interface{}) (int64, bool) {
	switch value := v.(type) {
	case string:
		text := strings.TrimSpace(value)
		if text == "" {
			return 0, false
		}
		if t, err := time.Parse(time.RFC3339Nano, text); err == nil {
			return t.UnixMilli(), true
		}
		if f, err := strconv.ParseFloat(text, 64); err == nil {
			return normalizeEpochMs(f), true
		}
	case float64:
		return normalizeEpochMs(value), true
	case json.Number:
		f, err := value.Float64()
		if err != nil {
			return 0, false
		}
		return normalizeEpochMs(f), true
	}
	return 0, false
}

func normalizeEpochMs(v float64) int64 {
	if v > 1e14 {
		return int64(v / 1e6)
	}
	if v > 1e11 {
		return int64(v)
	}
	return int64(v * 1000)
}

func esMessage(source map[string]interface{}) string {
	for _, key := range []string{"message", "log", "msg", "content"} {
		if msg := stringValue(source[key]); strings.TrimSpace(msg) != "" {
			return strings.TrimSpace(msg)
		}
	}
	if nested, ok := source["kubernetes"].(map[string]interface{}); ok {
		_ = nested
	}
	// Fallback to compact original source for unknown schemas.
	data, err := json.Marshal(source)
	if err != nil {
		return ""
	}
	return string(data)
}

func esNestedString(source map[string]interface{}, keys ...string) string {
	var current interface{} = source
	for _, key := range keys {
		m, ok := current.(map[string]interface{})
		if !ok {
			return ""
		}
		current = m[key]
	}
	return stringValue(current)
}

func stringValue(v interface{}) string {
	s, _ := v.(string)
	return s
}

func escapeLogsQLValue(value string) string {
	replacer := strings.NewReplacer(`\`, `\\`, `"`, `\"`)
	return replacer.Replace(value)
}

func buildVictoriaLogsQuery(namespace, pod, container, keyword string, levels []string) string {
	parts := make([]string, 0, 5)
	if namespace != "" {
		parts = append(parts, `namespace:"`+escapeLogsQLValue(namespace)+`"`)
	}
	if pod != "" {
		parts = append(parts, `pod:"`+escapeLogsQLValue(pod)+`"`)
	}
	if container != "" {
		parts = append(parts, `container:"`+escapeLogsQLValue(container)+`"`)
	}
	if keyword != "" {
		parts = append(parts, `_msg:~"`+escapeLogsQLValue(keyword)+`"`)
	}
	if len(levels) > 0 {
		levelAlternatives := make([]string, 0, len(levels)*2)
		for _, level := range levels {
			v := escapeLogsQLValue(level)
			levelAlternatives = append(levelAlternatives,
				`level:"`+v+`"`,
				`severity:"`+v+`"`,
			)
		}
		parts = append(parts, "("+strings.Join(levelAlternatives, " OR ")+")")
	}
	if len(parts) == 0 {
		return "*"
	}
	return strings.Join(parts, " ")
}

func (c *Client) victoriaLogsQueryLogs(ctx context.Context, ds *model.Datasource, q LogQuery) ([]LogEntry, error) {
	levels, err := NormalizeLogLevels(q.Level)
	if err != nil {
		return nil, err
	}
	params := url.Values{}
	params.Set("query", buildVictoriaLogsQuery(q.Namespace, q.Pod, q.Container, q.Keyword, levels))
	params.Set("limit", strconv.Itoa(q.Limit))
	params.Set("start", time.Unix(q.Start, 0).UTC().Format(time.RFC3339))
	params.Set("end", time.Unix(q.End, 0).UTC().Format(time.RFC3339))
	body, status, err := c.Do(ctx, ds, Request{
		Method:  http.MethodGet,
		APIPath: "/select/logsql/query",
		Query:   params,
	})
	if err != nil {
		return nil, err
	}
	if status < http.StatusOK || status >= http.StatusMultipleChoices {
		return nil, fmt.Errorf("victorialogs query status %d: %s", status, truncateForError(string(body)))
	}
	entries, err := ParseVictoriaLogsResponse(body)
	if err != nil {
		return nil, err
	}
	if len(entries) > q.Limit {
		entries = entries[:q.Limit]
	}
	return entries, nil
}

// ParseVictoriaLogsResponse parses VictoriaLogs NDJSON /select/logsql/query output.
func ParseVictoriaLogsResponse(body []byte) ([]LogEntry, error) {
	entries := make([]LogEntry, 0)
	for _, rawLine := range strings.Split(string(body), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		var record map[string]interface{}
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			continue
		}
		message := ""
		for _, key := range []string{"_msg", "message", "msg", "content"} {
			if msg := stringValue(record[key]); strings.TrimSpace(msg) != "" {
				message = strings.TrimSpace(msg)
				break
			}
		}
		if message == "" {
			continue
		}
		ts := int64(0)
		for _, key := range []string{"_time", "time", "timestamp"} {
			if parsed, ok := parseESTime(record[key]); ok {
				ts = parsed
				break
			}
		}
		labels := map[string]string{}
		for _, key := range []string{"namespace", "pod", "container"} {
			if value := stringValue(record[key]); value != "" {
				labels[key] = value
			}
		}
		if labels["namespace"] == "" {
			labels["namespace"] = stringValue(record["kubernetes.namespace"])
		}
		if labels["pod"] == "" {
			labels["pod"] = stringValue(record["kubernetes.pod.name"])
		}
		if labels["container"] == "" {
			labels["container"] = stringValue(record["kubernetes.container.name"])
		}
		entries = append(entries, LogEntry{Timestamp: ts, Message: message, Labels: labels})
		if len(entries) >= 5000 {
			break
		}
	}
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].Timestamp > entries[j].Timestamp })
	return entries, nil
}

type lokiQueryRangeResponse struct {
	Status string `json:"status"`
	Error  string `json:"error"`
	Data   struct {
		ResultType string             `json:"resultType"`
		Result     []lokiStreamResult `json:"result"`
	} `json:"data"`
}

type lokiStreamResult struct {
	Stream map[string]string `json:"stream"`
	Values [][]interface{}   `json:"values"`
}

// ParseLokiQueryRangeResponse parses Loki /loki/api/v1/query_range JSON into
// normalized log entries sorted newest first.
func ParseLokiQueryRangeResponse(body []byte) ([]LogEntry, error) {
	var resp lokiQueryRangeResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("invalid loki response: %w", err)
	}
	if !strings.EqualFold(resp.Status, "success") {
		msg := strings.TrimSpace(resp.Error)
		if msg == "" {
			msg = "unknown loki error"
		}
		return nil, fmt.Errorf("loki status=%s error=%s", resp.Status, msg)
	}
	entries := make([]LogEntry, 0)
	for _, item := range resp.Data.Result {
		for _, pair := range item.Values {
			if len(pair) < 2 {
				continue
			}
			ts, ok := lokiTimestampMs(pair[0])
			if !ok {
				continue
			}
			raw, ok := pair[1].(string)
			if !ok {
				continue
			}
			message := strings.TrimSpace(raw)
			if message == "" {
				continue
			}
			entries = append(entries, LogEntry{
				Timestamp: ts,
				Message:   normalizeLokiMessage(message),
				Labels:    cloneStringMap(item.Stream),
			})
			if len(entries) >= 5000 {
				break
			}
		}
	}
	sort.SliceStable(entries, func(i, j int) bool {
		return entries[i].Timestamp > entries[j].Timestamp
	})
	return entries, nil
}

func lokiTimestampMs(v interface{}) (int64, bool) {
	switch value := v.(type) {
	case string:
		ns, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
		if err != nil {
			return 0, false
		}
		return ns / int64(time.Millisecond), true
	case float64:
		return int64(value) / int64(time.Millisecond), true
	case json.Number:
		ns, err := value.Int64()
		if err != nil {
			return 0, false
		}
		return ns / int64(time.Millisecond), true
	default:
		return 0, false
	}
}

func normalizeLokiMessage(raw string) string {
	text := strings.TrimSpace(raw)
	if text == "" {
		return ""
	}
	var parsed map[string]interface{}
	if err := json.Unmarshal([]byte(text), &parsed); err == nil {
		for _, field := range []string{"log", "message", "msg", "content"} {
			if value, ok := parsed[field].(string); ok && strings.TrimSpace(value) != "" {
				return strings.TrimSpace(value)
			}
		}
	}
	return text
}
