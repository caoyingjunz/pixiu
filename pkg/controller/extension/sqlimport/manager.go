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

package sqlimport

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"k8s.io/klog/v2"

	apierrors "github.com/caoyingjunz/pixiu/api/server/errors"
	"github.com/caoyingjunz/pixiu/api/server/httputils"
	"github.com/caoyingjunz/pixiu/cmd/app/config"
	"github.com/caoyingjunz/pixiu/pkg/db/model"
	"github.com/caoyingjunz/pixiu/pkg/types"
)

type Runner func(context.Context, *Script, ProgressFunc) (*types.SQLImportResult, error)
type CompleteFunc func(context.Context, types.SQLImportTask)

type task struct {
	types.SQLImportTask
	OwnerID  int64 `json:"ownerId"`
	TenantID int64 `json:"tenantId"`
	ctx      context.Context
	cancel   context.CancelFunc
	run      Runner
	complete CompleteFunc
	savedAt  time.Time
	lastSeen time.Time
}

type Manager struct {
	options   config.SQLImportOptions
	once      sync.Once
	initErr   error
	mu        sync.Mutex
	tasks     map[string]*task
	bytes     int64
	stopping  bool
	stop      chan struct{}
	closeOnce sync.Once
	wg        sync.WaitGroup
}

func NewManager(options config.SQLImportOptions) *Manager {
	return &Manager{options: options.WithDefaults(), tasks: make(map[string]*task), stop: make(chan struct{})}
}

func (m *Manager) Options() config.SQLImportOptions { return m.options }

func Terminal(state string) bool {
	switch state {
	case "succeeded", "failed", "cancelled", "interrupted":
		return true
	default:
		return false
	}
}

func (m *Manager) init() error {
	m.once.Do(func() {
		m.initErr = m.initialize()
		if m.initErr == nil {
			go func() {
				ticker := time.NewTicker(time.Minute)
				defer ticker.Stop()
				for {
					select {
					case <-m.stop:
						return
					case <-ticker.C:
						m.mu.Lock()
						m.cleanupLocked()
						m.mu.Unlock()
					}
				}
			}()
		}
	})
	return m.initErr
}

func (m *Manager) initialize() error {
	if err := os.MkdirAll(m.options.DataDir, 0700); err != nil {
		return err
	}
	entries, err := os.ReadDir(m.options.DataDir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		id, ext, _ := strings.Cut(name, ".")
		if !validID(id) {
			continue
		}
		path := filepath.Join(m.options.DataDir, name)
		if ext == "sql" || ext == "json.tmp" {
			if err := os.Remove(path); err != nil {
				return err
			}
			continue
		}
		if ext != "json" {
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		var t task
		if err := json.Unmarshal(data, &t); err != nil || t.ID != id {
			return fmt.Errorf("invalid SQL import task record: %s", name)
		}
		if !Terminal(t.State) {
			now := time.Now()
			t.State, t.Error = "interrupted", "Service restarted; import was interrupted and has not been retried"
			t.UpdatedAt, t.FinishedAt = now, &now
			if err := m.saveLocked(&t); err != nil {
				return err
			}
		}
		m.tasks[id] = &t
	}
	m.cleanupLocked()
	return nil
}

func (m *Manager) Create(user *model.User, request types.SQLImportRequest, run Runner, complete CompleteFunc) (types.SQLImportTask, error) {
	if err := m.init(); err != nil {
		return types.SQLImportTask{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.cleanupLocked()
	if m.stopping {
		return types.SQLImportTask{}, fmt.Errorf("SQL import service is stopping")
	}
	if request.SizeBytes < 0 {
		return types.SQLImportTask{}, apierrors.NewError(fmt.Errorf("SQL file size must not be negative"), http.StatusBadRequest)
	}
	if m.options.MaxFileBytes > 0 && request.SizeBytes > 0 && request.SizeBytes > m.options.MaxFileBytes {
		return types.SQLImportTask{}, apierrors.NewError(fmt.Errorf("SQL file exceeds the configured limit of %g MiB", float64(m.options.MaxFileBytes)/(1<<20)), http.StatusRequestEntityTooLarge)
	}
	active, sameSource := 0, 0
	for _, t := range m.tasks {
		if !Terminal(t.State) {
			active++
			if t.DatasourceID == request.DatasourceID {
				sameSource++
			}
		}
	}
	if active >= m.options.MaxConcurrent || sameSource >= m.options.MaxConcurrentDatasource {
		return types.SQLImportTask{}, apierrors.NewError(fmt.Errorf("SQL import concurrency limit reached; retry after another import finishes"), http.StatusTooManyRequests)
	}
	if err := m.checkTempQuotaLocked(request.SizeBytes); err != nil {
		return types.SQLImportTask{}, err
	}
	idBytes := make([]byte, 16)
	if _, err := rand.Read(idBytes); err != nil {
		return types.SQLImportTask{}, err
	}
	ctx := httputils.WithUserContext(context.Background(), user)
	var cancel context.CancelFunc
	if m.options.TotalTimeoutSeconds > 0 {
		ctx, cancel = context.WithTimeout(ctx, time.Duration(m.options.TotalTimeoutSeconds)*time.Second)
	} else {
		ctx, cancel = context.WithCancel(ctx)
	}
	now := time.Now()
	t := &task{
		SQLImportTask: types.SQLImportTask{ID: hex.EncodeToString(idBytes), SQLImportRequest: request,
			State: "awaiting_upload", CreatedAt: now, UpdatedAt: now},
		OwnerID: user.Id, TenantID: user.TenantId, ctx: ctx, cancel: cancel, run: run, complete: complete,
		lastSeen: now,
	}
	if err := m.saveLocked(t); err != nil {
		cancel()
		return types.SQLImportTask{}, err
	}
	m.tasks[t.ID] = t
	return t.SQLImportTask, nil
}

func (m *Manager) Get(user *model.User, id string) (types.SQLImportTask, error) {
	if err := m.init(); err != nil {
		return types.SQLImportTask{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	t, err := m.ownedLocked(user, id)
	if err != nil {
		return types.SQLImportTask{}, err
	}
	if t.State == "awaiting_upload" {
		t.lastSeen = time.Now()
	}
	return t.SQLImportTask, nil
}

func (m *Manager) Latest(user *model.User, engine string, datasourceID int64, database string) (*types.SQLImportTask, error) {
	if err := m.init(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var latest *task
	for _, t := range m.tasks {
		if t.OwnerID == user.Id && t.TenantID == user.TenantId && t.Engine == engine &&
			t.DatasourceID == datasourceID && t.Database == database && (latest == nil || latest.CreatedAt.Before(t.CreatedAt)) {
			latest = t
		}
	}
	if latest == nil {
		return nil, nil
	}
	snapshot := latest.SQLImportTask
	return &snapshot, nil
}

func (m *Manager) Cancel(user *model.User, id string) (types.SQLImportTask, error) {
	if err := m.init(); err != nil {
		return types.SQLImportTask{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	t, err := m.ownedLocked(user, id)
	if err != nil {
		return types.SQLImportTask{}, err
	}
	if !Terminal(t.State) {
		t.cancel()
		if t.State == "awaiting_upload" {
			m.finishLocked(t, nil, context.Canceled)
		} else {
			t.State, t.UpdatedAt = "cancelling", time.Now()
			if err := m.saveLocked(t); err != nil {
				return types.SQLImportTask{}, err
			}
		}
	}
	return t.SQLImportTask, nil
}

func (m *Manager) Upload(user *model.User, id string, body io.ReadCloser) (snapshot types.SQLImportTask, err error) {
	if err := m.init(); err != nil {
		return snapshot, err
	}
	m.mu.Lock()
	t, err := m.ownedLocked(user, id)
	if err != nil {
		m.mu.Unlock()
		return snapshot, err
	}
	if t.State != "awaiting_upload" {
		m.mu.Unlock()
		return snapshot, apierrors.NewError(fmt.Errorf("SQL import upload has already started or finished"), http.StatusConflict)
	}
	if m.stopping || t.ctx.Err() != nil {
		m.mu.Unlock()
		return snapshot, fmt.Errorf("SQL import task is no longer accepting uploads")
	}
	m.wg.Add(1)
	defer m.wg.Done()
	t.State, t.UpdatedAt = "uploading", time.Now()
	err = m.saveLocked(t)
	m.mu.Unlock()
	if err != nil {
		m.finish(t, nil, err)
		return snapshot, err
	}
	launched := false
	defer func() {
		if !launched {
			m.finish(t, nil, err)
		}
	}()
	stop := context.AfterFunc(t.ctx, func() { _ = body.Close() })
	defer stop()
	file, err := os.OpenFile(m.path(t.ID, ".sql"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return snapshot, err
	}
	defer file.Close()
	writer := &uploadWriter{manager: m, task: t, file: file}
	dialect := MySQL
	if t.Engine == "postgres" {
		dialect = Postgres
	}
	scanner := NewScanner(io.TeeReader(body, writer), dialect, m.options.MaxStatementBytes)
	count := 0
	for {
		if err = t.ctx.Err(); err != nil {
			return snapshot, err
		}
		_, err = scanner.Next(t.ctx)
		if errors.Is(err, io.EOF) {
			err = nil
			break
		}
		if err != nil {
			return snapshot, err
		}
		count++
	}
	if t.SizeBytes > 0 && writer.written != t.SizeBytes {
		return snapshot, fmt.Errorf("SQL upload size mismatch: received %d bytes, expected %d", writer.written, t.SizeBytes)
	}
	if count == 0 {
		return snapshot, fmt.Errorf("no executable statement found")
	}
	if err = file.Close(); err != nil {
		return snapshot, err
	}
	m.mu.Lock()
	if err = t.ctx.Err(); err != nil {
		m.mu.Unlock()
		return snapshot, err
	}
	if t.SizeBytes == 0 {
		t.SizeBytes = writer.written
	}
	t.Total, t.UploadedBytes, t.State, t.UpdatedAt = count, writer.written, "running", time.Now()
	err = m.saveLocked(t)
	snapshot = t.SQLImportTask
	m.mu.Unlock()
	if err != nil {
		return snapshot, err
	}
	script := &Script{Total: count, Dialect: dialect, MaxStatementBytes: m.options.MaxStatementBytes,
		Open: func() (io.ReadCloser, error) { return os.Open(m.path(t.ID, ".sql")) }}
	launched = true
	m.wg.Add(1)
	go m.execute(t, script)
	return snapshot, nil
}

func (m *Manager) execute(t *task, script *Script) {
	defer m.wg.Done()
	var result *types.SQLImportResult
	var err error
	defer func() {
		if recovered := recover(); recovered != nil {
			klog.ErrorS(fmt.Errorf("%v", recovered), "SQL import panic", "task", t.ID)
			err = fmt.Errorf("SQL import failed unexpectedly")
		}
		m.finish(t, result, err)
	}()
	result, err = t.run(t.ctx, script, func(progress types.SQLImportProgress) {
		m.mu.Lock()
		defer m.mu.Unlock()
		t.Executed, t.ExecutedBytes, t.UpdatedAt = progress.Executed, progress.ExecutedBytes, time.Now()
		if time.Since(t.savedAt) >= time.Second {
			if saveErr := m.saveLocked(t); saveErr != nil {
				t.Error = truncate(saveErr.Error())
				t.cancel()
			}
		}
	})
}

func (m *Manager) finish(t *task, result *types.SQLImportResult, err error) {
	m.mu.Lock()
	m.finishLocked(t, result, err)
	snapshot, complete := t.SQLImportTask, t.complete
	t.run, t.complete = nil, nil
	m.mu.Unlock()
	if complete != nil {
		complete(context.WithoutCancel(t.ctx), snapshot)
	}
}

func (m *Manager) finishLocked(t *task, result *types.SQLImportResult, err error) {
	if Terminal(t.State) {
		return
	}
	if err == nil {
		err = t.ctx.Err()
	}
	if result != nil {
		t.Result, t.Executed = result, result.Executed
	}
	t.State = "succeeded"
	switch {
	case m.stopping:
		t.State, t.Error = "interrupted", "Service stopped; import was interrupted and has not been retried"
	case t.Error != "":
		t.State = "failed"
	case errors.Is(err, context.Canceled):
		t.State, t.Error = "cancelled", "Import cancelled; already committed changes are not rolled back"
	case err != nil:
		t.State, t.Error = "failed", truncate(err.Error())
	case result != nil && result.StoppedAt > 0:
		t.State, t.Error = "failed", stoppedMessage(result)
	}
	if t.State == "succeeded" {
		t.ExecutedBytes = t.SizeBytes
	}
	now := time.Now()
	t.UpdatedAt, t.FinishedAt = now, &now
	t.cancel()
	if err := os.Remove(m.path(t.ID, ".sql")); err != nil && !errors.Is(err, os.ErrNotExist) {
		klog.ErrorS(err, "Could not remove SQL import file", "task", t.ID)
	} else {
		m.bytes -= t.UploadedBytes
	}
	if err := m.saveLocked(t); err != nil {
		klog.ErrorS(err, "Could not persist SQL import result", "task", t.ID)
		t.State, t.Error = "failed", "Could not persist import result; check server storage"
	}
}

// stoppedMessage 在停止位置附带失败语句的行号与原始错误，便于定位导入失败原因。
func stoppedMessage(result *types.SQLImportResult) string {
	message := fmt.Sprintf("Import stopped at statement %d", result.StoppedAt)
	for _, item := range result.Items {
		if item.Index == result.StoppedAt && item.Error != "" {
			if item.StartLine > 0 {
				return fmt.Sprintf("%s (line %d): %s", message, item.StartLine, item.Error)
			}
			return fmt.Sprintf("%s: %s", message, item.Error)
		}
	}
	return message
}

func (m *Manager) ownedLocked(user *model.User, id string) (*task, error) {
	t := m.tasks[id]
	if t == nil || t.OwnerID != user.Id || t.TenantID != user.TenantId {
		return nil, apierrors.NewError(fmt.Errorf("SQL import task not found"), http.StatusNotFound)
	}
	return t, nil
}

func (m *Manager) path(id, extension string) string {
	return filepath.Join(m.options.DataDir, id+extension)
}

func (m *Manager) saveLocked(t *task) error {
	data, err := json.Marshal(t)
	if err != nil {
		return err
	}
	temp := m.path(t.ID, ".json.tmp")
	if err := os.WriteFile(temp, data, 0600); err != nil {
		return err
	}
	if err := os.Rename(temp, m.path(t.ID, ".json")); err != nil {
		return err
	}
	t.savedAt = time.Now()
	return nil
}

func (m *Manager) cleanupLocked() {
	now := time.Now()
	for id, t := range m.tasks {
		// A proxy may buffer a long upload while the page keeps listening for progress.
		if t.State == "awaiting_upload" && (now.Sub(t.lastSeen) > 10*time.Minute || t.ctx.Err() != nil) {
			m.finishLocked(t, nil, context.DeadlineExceeded)
		}
		if Terminal(t.State) {
			if _, err := os.Stat(m.path(id, ".sql")); err == nil {
				if err := os.Remove(m.path(id, ".sql")); err == nil {
					m.bytes = max(0, m.bytes-t.UploadedBytes)
				}
			}
		}
		if Terminal(t.State) && t.FinishedAt != nil &&
			now.Sub(*t.FinishedAt) > time.Duration(m.options.RetentionHours)*time.Hour {
			if err := os.Remove(m.path(id, ".json")); err != nil && !errors.Is(err, os.ErrNotExist) {
				klog.ErrorS(err, "Could not remove SQL import record", "task", id)
				continue
			}
			delete(m.tasks, id)
		}
	}
	// Keep record memory bounded even on installations with many small imports.
	for len(m.tasks) >= 128 {
		var oldest *task
		for _, t := range m.tasks {
			if Terminal(t.State) && (oldest == nil || t.UpdatedAt.Before(oldest.UpdatedAt)) {
				oldest = t
			}
		}
		if oldest == nil {
			break
		}
		if err := os.Remove(m.path(oldest.ID, ".json")); err != nil && !errors.Is(err, os.ErrNotExist) {
			break
		}
		delete(m.tasks, oldest.ID)
	}
}

func (m *Manager) checkTempQuotaLocked(additional int64) error {
	if m.options.MaxTempBytes > 0 && additional > m.options.MaxTempBytes-m.bytes {
		return apierrors.NewError(fmt.Errorf("SQL import temporary storage quota exceeded"), http.StatusInsufficientStorage)
	}
	return nil
}

type uploadWriter struct {
	manager *Manager
	task    *task
	file    *os.File
	written int64
}

func (w *uploadWriter) Write(p []byte) (int, error) {
	m, t := w.manager, w.task
	if err := t.ctx.Err(); err != nil {
		return 0, err
	}
	limit := t.SizeBytes
	if m.options.MaxFileBytes > 0 && (limit == 0 || m.options.MaxFileBytes < limit) {
		limit = m.options.MaxFileBytes
	}
	if limit > 0 && int64(len(p)) > limit-w.written {
		return 0, apierrors.NewError(fmt.Errorf("SQL upload exceeds the declared or configured size limit"), http.StatusRequestEntityTooLarge)
	}
	m.mu.Lock()
	if err := m.checkTempQuotaLocked(int64(len(p))); err != nil {
		m.mu.Unlock()
		return 0, err
	}
	m.bytes += int64(len(p))
	m.mu.Unlock()
	n, err := w.file.Write(p)
	w.written += int64(n)
	m.mu.Lock()
	m.bytes -= int64(len(p) - n)
	t.UploadedBytes, t.UpdatedAt = w.written, time.Now()
	if err == nil && time.Since(t.savedAt) >= time.Second {
		err = m.saveLocked(t)
	}
	m.mu.Unlock()
	return n, err
}

func validID(id string) bool {
	if len(id) != 32 {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil && strings.ToLower(id) == id
}

func (m *Manager) Close(ctx context.Context) error {
	if err := m.init(); err != nil {
		return err
	}
	m.closeOnce.Do(func() {
		m.mu.Lock()
		m.stopping = true
		close(m.stop)
		for _, t := range m.tasks {
			if !Terminal(t.State) {
				t.cancel()
				if t.State == "awaiting_upload" {
					m.finishLocked(t, nil, context.Canceled)
				}
			}
		}
		m.mu.Unlock()
	})
	done := make(chan struct{})
	go func() {
		m.wg.Wait()
		close(done)
	}()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-done:
		return nil
	}
}
