package webui

// Web-адаптер общего слоя действий и in-memory job store (/P1).
//
// Web-действия не публикуют ничего наружу: результаты складываются в job и
// отдаются UI. Telegram остаётся каналом для ответов самих сессий (hooks) и
// уведомлений listener'а; зеркалировать каждый /pwd или /backend в топик не
// нужно.

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/MaximShalankin/godpack/internal/actions"
	tconfig "github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/eventlog"
	"github.com/MaximShalankin/godpack/internal/paths"
	"github.com/MaximShalankin/godpack/internal/telegram"
)

type webJob struct {
	ID        string    `json:"id"`
	Session   string    `json:"session"`
	Action    string    `json:"action"`
	StartedAt time.Time `json:"started_at"`
	UpdatedAt time.Time `json:"updated_at"`
	Status    string    `json:"status,omitempty"` // running | done | error | interrupted
	Running   bool      `json:"running"`
	Done      bool      `json:"done"`
	Messages  []string  `json:"messages,omitempty"`
	Error     string    `json:"error,omitempty"`
	AudioURL  string    `json:"audio_url,omitempty"`
}

type webJobStore struct {
	mu   sync.Mutex
	next int64
	jobs map[string]*webJob
	dir  string // пусто — in-memory (тесты); иначе persist в <dir>/<id>.json
}

func newWebJobStore() *webJobStore {
	return &webJobStore{jobs: map[string]*webJob{}}
}

func newPersistentWebJobStore(dir string) *webJobStore {
	s := &webJobStore{jobs: map[string]*webJob{}, dir: dir}
	s.loadLocked()
	return s
}

func (s *webJobStore) create(session, action string) *webJob {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.next++
	id := fmt.Sprintf("job-%d-%d", time.Now().UnixNano(), s.next)
	j := &webJob{ID: id, Session: session, Action: action, StartedAt: time.Now(), UpdatedAt: time.Now(), Status: "running"}
	s.jobs[id] = j
	s.cleanupLocked()
	cleanupAudioFiles(time.Now().Add(-24 * time.Hour))
	s.persistLocked(j)
	return j
}

func (s *webJobStore) addMessage(id, text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if j := s.jobs[id]; j != nil {
		j.Messages = append(j.Messages, text)
		j.UpdatedAt = time.Now()
		s.persistLocked(j)
	}
}

func (s *webJobStore) markRunning(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if j := s.jobs[id]; j != nil {
		j.Running = true
		j.Status = "running"
		j.UpdatedAt = time.Now()
		s.persistLocked(j)
	}
}

func (s *webJobStore) setAudio(id, url string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if j := s.jobs[id]; j != nil {
		j.AudioURL = url
		j.UpdatedAt = time.Now()
		s.persistLocked(j)
	}
}

func (s *webJobStore) setError(id, errMsg string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if j := s.jobs[id]; j != nil {
		j.Error = errMsg
		j.Status = "error"
		j.UpdatedAt = time.Now()
		s.persistLocked(j)
	}
}

func (s *webJobStore) finish(id, errMsg string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if j := s.jobs[id]; j != nil {
		j.Running = false
		j.Done = true
		if errMsg != "" {
			j.Error = errMsg
			j.Status = "error"
		} else if j.Status != "error" {
			j.Status = "done"
		}
		j.UpdatedAt = time.Now()
		s.persistLocked(j)
	}
}

func (s *webJobStore) remove(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.jobs, id)
	if s.dir != "" {
		os.Remove(filepath.Join(s.dir, id+".json"))
	}
}

func (s *webJobStore) persistLocked(j *webJob) {
	if s.dir == "" || j == nil {
		return
	}
	if err := os.MkdirAll(s.dir, 0700); err != nil {
		return
	}
	data, err := json.Marshal(j)
	if err != nil {
		return
	}
	path := filepath.Join(s.dir, j.ID+".json")
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return
	}
	_ = os.Rename(tmp, path)
}

// loadLocked поднимает job'ы после рестарта listener'а. Незавершённые
// помечаются interrupted: их in-memory работа потеряна вместе с процессом.
func (s *webJobStore) loadLocked() {
	if s.dir == "" {
		return
	}
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-24 * time.Hour)
	loaded := 0
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".json") || strings.HasSuffix(name, ".tmp") || loaded >= 200 {
			continue
		}
		info, err := e.Info()
		if err != nil || info.ModTime().Before(cutoff) {
			os.Remove(filepath.Join(s.dir, name))
			continue
		}
		data, err := os.ReadFile(filepath.Join(s.dir, name))
		if err != nil {
			continue
		}
		var j webJob
		if err := json.Unmarshal(data, &j); err != nil || j.ID == "" {
			continue
		}
		if j.Running && !j.Done {
			j.Running = false
			j.Done = true
			j.Status = "interrupted"
			j.Error = "listener был перезапущен, job прерван"
			j.UpdatedAt = time.Now()
		}
		s.jobs[j.ID] = &j
		loaded++
	}
}

func (s *webJobStore) snapshot(id string) (webJob, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j := s.jobs[id]
	if j == nil {
		return webJob{}, false
	}
	cp := *j
	cp.Messages = append([]string(nil), j.Messages...)
	return cp, true
}

func (s *webJobStore) cleanupLocked() {
	cutoff := time.Now().Add(-time.Hour)
	for id, j := range s.jobs {
		if j.Done && j.StartedAt.Before(cutoff) {
			delete(s.jobs, id)
			if s.dir != "" {
				os.Remove(filepath.Join(s.dir, id+".json"))
			}
		}
	}
}

type webActionIO struct {
	store   *webJobStore
	id      string
	cfg     *tconfig.Config
	topicID int64
}

func (w *webActionIO) Info(text string) { w.store.addMessage(w.id, text) }

// InfoToTopic нужен /new: новую тему надо поприветствовать в Telegram.
func (w *webActionIO) InfoToTopic(topicID int64, text string) {
	w.store.addMessage(w.id, text)
	if w.cfg != nil && w.cfg.Enabled && w.cfg.GroupID != 0 && topicID != 0 {
		telegram.SendMessage(w.cfg, w.cfg.GroupID, topicID, text)
	}
}

func (w *webActionIO) Error(text string) {
	w.store.addMessage(w.id, text)
	w.store.setError(w.id, text)
}

func (w *webActionIO) StartProgress(text string) string {
	w.store.addMessage(w.id, text)
	w.store.markRunning(w.id)
	return w.id
}

func (w *webActionIO) UpdateProgress(_, text string, done bool) {
	w.store.addMessage(w.id, text)
	if done {
		w.store.finish(w.id, "")
	}
}

func (w *webActionIO) Attachment(kind, path, caption string) error {
	msg := fmt.Sprintf("%s: %s", kind, path)
	if caption != "" {
		msg += " — " + caption
	}
	w.store.addMessage(w.id, msg)
	if kind == "voice" {
		if dest, err := copyJobAudio(w.id, path); err == nil {
			w.store.setAudio(w.id, "/api/jobs/"+w.id+"/audio")
			msg += " → " + dest
		}
	}
	if w.cfg != nil && w.cfg.Enabled && w.cfg.GroupID != 0 && w.topicID != 0 {
		switch kind {
		case "photo":
			return telegram.SendPhoto(w.cfg, w.cfg.GroupID, w.topicID, path, caption)
		case "voice":
			return telegram.SendVoice(w.cfg, w.cfg.GroupID, w.topicID, path, caption)
		default:
			return telegram.SendFile(w.cfg, w.cfg.GroupID, w.topicID, path, caption)
		}
	}
	return nil
}

func cleanupAudioFiles(cutoff time.Time) {
	dir := audioJobDir()
	if dir == "" {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".ogg") {
			continue
		}
		info, err := e.Info()
		if err == nil && info.ModTime().Before(cutoff) {
			os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}

func audioJobDir() string {
	return paths.LogsJoin("audio") // Р3.2
}

func webJobsDir() string {
	return paths.LogsJoin("jobs") // Р3.2
}

func audioJobPath(id string) string {
	dir := audioJobDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, id+".ogg")
}

func copyJobAudio(id, src string) (string, error) {
	dest := audioJobPath(id)
	if dest == "" {
		return "", fmt.Errorf("no home dir")
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
		return "", err
	}
	in, err := os.Open(src)
	if err != nil {
		return "", err
	}
	defer in.Close()
	out, err := os.OpenFile(dest, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return "", err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(dest)
		return "", err
	}
	if err := out.Close(); err != nil {
		os.Remove(dest)
		return "", err
	}
	return dest, nil
}

// executeWebAction — единый executor для session/global action API.
// actor — субъект запроса, уходит в audit-строку.
func (s *webUIServer) executeWebAction(cfg *tconfig.Config, session string, info *tconfig.SessionInfo, actionName, args, actor string) (webActionResponse, bool) {
	job := s.jobs.create(session, actionName)
	threadID := int64(0)
	if info != nil {
		threadID = info.TopicID
	}
	ctx := &actions.Context{
		Config:   cfg,
		Session:  session,
		Source:   eventlog.SourceUI,
		ChatID:   cfg.GroupID,
		ThreadID: threadID,
		IO:       &webActionIO{store: s.jobs, id: job.ID, cfg: cfg, topicID: threadID},
		Actor:    actor,
	}
	emitWebPin(actionName, session, map[string]any{"args": args})
	started := time.Now()
	handled, actErr := actions.DispatchName(ctx, actionName, args)
	if !handled {
		s.jobs.remove(job.ID)
		return webActionResponse{}, false
	}
	actions.LogActionActor(actor, eventlog.SourceUI, session, actionName, started, actErr)
	if actErr != nil {
		if j, ok := s.jobs.snapshot(job.ID); ok && j.Error == "" {
			s.jobs.addMessage(job.ID, actErr.Error())
			s.jobs.setError(job.ID, actErr.Error())
		}
		s.jobs.finish(job.ID, "")
	}
	snap, _ := s.jobs.snapshot(job.ID)
	if !snap.Done && !snap.Running {
		s.jobs.finish(job.ID, "")
		snap, _ = s.jobs.snapshot(job.ID)
	}
	return webActionResponse{
		OK:       actErr == nil,
		JobID:    snap.ID,
		Done:     snap.Done,
		Running:  snap.Running,
		Status:   snap.Status,
		Messages: snap.Messages,
		Error:    snap.Error,
		AudioURL: snap.AudioURL,
	}, true
}

type webJobStats struct {
	Total   int `json:"total"`
	Running int `json:"running"`
	Done    int `json:"done"`
}

func (s *webJobStore) stats() webJobStats {
	s.mu.Lock()
	defer s.mu.Unlock()
	var st webJobStats
	for _, j := range s.jobs {
		st.Total++
		if j.Running {
			st.Running++
		}
		if j.Done {
			st.Done++
		}
	}
	return st
}
