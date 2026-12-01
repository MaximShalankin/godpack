package main

// instance_worker.go — outbox-воркер экземпляров (/§12).
// Hook/CLI/web пишут instance.requested; воркер claim'ит заявку и создаёт
// worktree/topic/tmux идемпотентно. Telegram-действия идут через тот же
// createInstance, что и /instance new.

import (
	"fmt"
	"time"

	"github.com/MaximShalankin/godpack/internal/eventlog"
	"github.com/MaximShalankin/godpack/internal/instances"
	"github.com/MaximShalankin/godpack/internal/paths"
	"github.com/MaximShalankin/godpack/internal/pins"
)

func startInstanceWorker() {
	go instanceWorkerLoop()
	go instanceGCLoop()
}

func instanceWorkerLoop() {
	// Дать listener'у подняться/конфигу стабилизироваться.
	time.Sleep(2 * time.Second)
	processPendingInstances()
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for range ticker.C {
		processPendingInstances()
	}
}

func processPendingInstances() {
	cfg := currentConfig()
	if cfg == nil {
		return
	}
	svc := instances.NewService(paths.Home())
	pending, err := svc.Pending(10 * time.Minute)
	if err != nil {
		logDebug("instance-worker: pending: %v", err)
		return
	}
	for _, p := range pending {
		processPendingInstance(svc, cfg, p)
	}
}

func processPendingInstance(svc *instances.Service, cfg *Config, p instances.Pending) {
	parentSession := p.Instance.ParentSession
	if parentSession == "" && p.Instance.ParentPath != "" {
		if s, _, ok := findSessionByCwd(cfg, p.Instance.ParentPath); ok {
			parentSession = s
		}
	}
	if parentSession == "" {
		_ = svc.RecordFailed(p.Project, p.Instance.ID, "parent session not found")
		emitInstanceEvent(p.Project, p.Instance.ID, "failed", "parent session not found")
		return
	}
	parent := cfg.Sessions[parentSession]
	if parent == nil {
		_ = svc.RecordFailed(p.Project, p.Instance.ID, "parent session info not found")
		emitInstanceEvent(p.Project, p.Instance.ID, "failed", "parent session info not found")
		return
	}
	//: повторная проверка runtime-gate (заявка могла быть
	// подложена на диск в обход instances.Service.Request).:
	// путь проекта — из заявки (ProjectPath), фолбэки — ParentPath/имя.
	if err := checkInstanceFeatureEnabled(cfg, featureProjectPath(instances.Request{
		Project: p.Project, ProjectPath: p.Instance.ProjectPath, ParentPath: p.Instance.ParentPath,
	})); err != nil {
		_ = svc.RecordFailed(p.Project, p.Instance.ID, err.Error())
		emitInstanceEvent(p.Project, p.Instance.ID, "failed", err.Error())
		return
	}
	ok, err := svc.Claim(p.Project, p.Instance.ID, 10*time.Minute)
	if err != nil {
		logDebug("instance-worker: claim %s/%s: %v", p.Project, p.Instance.ID, err)
		return
	}
	if !ok {
		return
	}

	ctx := &ActionContext{
		Config:  cfg,
		Session: parentSession,
		Source:  eventlog.Source("worker"),
		IO:      &instanceWorkerIO{cfg: cfg},
	}
	ref := p.Instance.BaseRef
	if ref == "" {
		ref = "HEAD"
	}
	zones := p.Instance.Zones
	if p.Instance.CrossSession != "" {
		zones.CrossSession = p.Instance.CrossSession
	}
	//: повторная проверка лимита (заявка могла обогнать);
	// саму заявку из подсчёта исключаем.
	if err := checkInstanceCapacityExcluding(cfg, svc, p.Project, p.Instance.ID); err != nil {
		_ = svc.RecordFailed(p.Project, p.Instance.ID, err.Error())
		emitInstanceEvent(p.Project, p.Instance.ID, "failed", err.Error())
		return
	}
	//: ручки ребёнка из заявки (backend/harness/max-tokens).
	in, createErr := createInstanceWithOptions(ctx, p.Instance.ID, ref, p.Instance.Reason, zones,
		instanceCreateOptions{
			CreateTopic: true,
			Backend:     p.Instance.Backend,
			Harness:     p.Instance.Harness,
			MaxTokens:   p.Instance.MaxTokens,
		})
	if createErr != nil {
		_ = svc.RecordFailed(p.Project, p.Instance.ID, createErr.Error())
		emitInstanceEvent(p.Project, p.Instance.ID, "failed", createErr.Error())
		if parent.TopicID != 0 {
			sendNotify(cfg, cfg.GroupID, parent.TopicID,
				fmt.Sprintf("❌ Sub-harness %s: %v", p.Instance.ID, createErr))
		}
		return
	}
	in.Actor = p.Instance.Actor
	in.Reason = p.Instance.Reason
	in.RequestID = p.Instance.RequestID
	in.ParentSession = parentSession
	in.ParentPath = p.Instance.ParentPath
	if err := svc.RecordCreated(p.Project, in); err != nil {
		logDebug("instance-worker: record created %s/%s: %v", p.Project, p.Instance.ID, err)
	}
	emitInstanceEvent(p.Project, p.Instance.ID, "created", "")
	if parent.TopicID != 0 {
		sendNotify(cfg, cfg.GroupID, parent.TopicID,
			fmt.Sprintf("✅ Sub-harness %s создан.\npath: %s\ntopic: %d",
				in.Child, in.Path, in.TopicID))
	}
}

// emitInstanceEvent публикует in.instance.event.
func emitInstanceEvent(project, id, kind, reason string) {
	emitPin(pins.Event{Pin: "in.instance.event", Source: "instances",
		Payload: map[string]any{
			"project":  project,
			"instance": id,
			"kind":     kind,
			"reason":   pinText(reason, 200),
		}})
}

type instanceWorkerIO struct {
	cfg *Config
}

func (w *instanceWorkerIO) Info(text string) { logDebug("instance-worker: %s", text) }
func (w *instanceWorkerIO) InfoToTopic(topicID int64, text string) {
	if w.cfg != nil && topicID != 0 {
		sendNotify(w.cfg, w.cfg.GroupID, topicID, text)
	}
}
func (w *instanceWorkerIO) Error(text string) { logDebug("instance-worker: %s", text) }
func (w *instanceWorkerIO) StartProgress(text string) string {
	logDebug("instance-worker: %s", text)
	return ""
}
func (w *instanceWorkerIO) UpdateProgress(_, _ string, _ bool) {}
func (w *instanceWorkerIO) Attachment(_, _, _ string) error {
	return fmt.Errorf("attachments not supported")
}
