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

package httputils

import (
	"encoding/json"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/caoyingjunz/pixiu/pkg/types"
)

// WantsEventStream reports whether the client asked for an SSE response via
// the Accept header or the stream query parameter.
func WantsEventStream(c *gin.Context) bool {
	accept := strings.ToLower(c.GetHeader("Accept"))
	if strings.Contains(accept, "text/event-stream") {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(c.Query("stream"))) {
	case "true", "1", "yes":
		return true
	}
	return false
}

// WriteSSEHeaders writes the standard headers for a text/event-stream response.
func WriteSSEHeaders(c *gin.Context) {
	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("Connection", "keep-alive")
	c.Header("X-Accel-Buffering", "no")
}

// SSEEmitter returns a function that writes AiopsStreamEvent payloads to the
// current HTTP response as SSE data frames.
func SSEEmitter(c *gin.Context) func(*types.AiopsStreamEvent) error {
	return func(event *types.AiopsStreamEvent) error {
		if event == nil {
			return nil
		}
		payload, err := json.Marshal(event)
		if err != nil {
			return err
		}
		if _, err = c.Writer.WriteString("data: " + string(payload) + "\n\n"); err != nil {
			return err
		}
		c.Writer.Flush()
		return nil
	}
}
