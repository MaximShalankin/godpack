package main

// instance_lifecycle.go — finish/delete/reconcile экземпляров (
//). Finish не мержит ветку: он завершает уже влитый
// экземпляр (archive tag, stop tmux, remove worktree, registry/claim
// merged). Delete — то же без требования merge.

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/MaximShalankin/godpack/internal/container"
	"github.com/MaximShalankin/godpack/internal/instances"
	"github.com/MaximShalankin/godpack/internal/paths"
)

func finishInstance(ctx *ActionContext, rawID, finalStatus string, force bool) error {
	return finishInstanceWithImport(ctx, rawID, finalStatus, force, false, "")
}

func finishInstanceWithOptions(ctx *ActionContext, rawID, finalStatus string, force, skipQA bool) error {
	return finishInstanceWithImport(ctx, rawID, finalStatus, force, skipQA, "")
}

// finishInstanceWithImport — finish с опциональным импортом knowledge
// : импорт выполняется ДО удаления worktree, поэтому отдельная
// команда harvest после finish уже невозможна.
func finishInstanceWithImport(ctx *ActionContext, rawID, finalStatus string, force, skipQA bool, importSpec string) error {
	if ctx.Session == "" || strings.Contains(ctx.Session, "--") {
		return ctx.Errorf("❌ finish/delete доступны только из mother-сессии.")
	}
	base, root, err := instanceProjectBase(ctx)
	if err != nil {
		return err
	}
	id := strings.TrimPrefix(rawID, base+"--")
	if !instanceNameRE.MatchString(id) || strings.Contains(id, "--") {
		return ctx.Errorf("❌ недопустимый id %q", rawID)
	}
	instance := base + "--" + id
	// Topic ребёнка нужен для финальной квитанции после удаления session-
	// конфига: parent-agent закрывает child через CLI, и без сохранённого
	// topic сообщение уходило только в parent (follow-up).
	childTopic := int64(0)
	//: контейнерный профиль запоминаем ДО удаления сессии из
	// конфига — после config-delete по конфигу контейнер уже не найти.
	childContainer := false
	if childInfo := ctx.Config.Sessions[instance]; childInfo != nil {
		childTopic = childInfo.TopicID
		childContainer = childInfo.ContainerEnabled()
	}

	// finish — явное утверждение «изменения влиты»; проверка ancestor здесь
	// не работает для change-unit promote (ветка может быть не merged как
	// целое). Политика merge —; здесь только lifecycle.

	claimStore := instances.NewClaimStore(root)
	claim, hasClaim, _ := claimStore.Get(instance)
	svc := instances.NewService(paths.Home())
	reg, found, _ := svc.Get(base, id)

	dest := ""
	if hasClaim {
		dest = claim.Worktree
	}
	if dest == "" && found {
		dest = reg.Path
	}
	if dest == "" {
		dest = filepath.Join(filepath.Dir(root), "instances", instance)
	}

	var harvestRes harvestResult
	_, destErr := os.Stat(dest)
	if destErr == nil {
		if ctx.Config.InstanceMode() == "open" {
			// Local-state не должен блокировать finish: он не мержится, а
			// harvest-архивируется. Для старых экземпляров чиним assume-
			// unchanged перед проверкой dirty.
			if err := ensureOpenInstanceLocalState(dest); err != nil {
				logDebug("instance finish: local-state isolation %s: %v", dest, err)
			}
		}
		if !force {
			if st, _ := gitOutput(dest, "status", "--porcelain"); strings.TrimSpace(st) != "" {
				return ctx.Errorf("❌ worktree %s dirty; commit/release или --force", dest)
			}
		}
		// v2: тесты/QA — интеграционный арбитр; при провале worktree не
		// удаляется (кроме явного --force). Для merged экземпляра QA идёт
		// в parent: это точка интеграции, а не изолированный child.
		if !skipQA {
			if err := qaGateForFinish(ctx, rawID, finalStatus, force); err != nil {
				return err
			}
		}
		// v2: local-state не удаляется вместе с worktree — сначала harvest
		// (отчёт + архив). Импорт knowledge — только по явному --import
		//: после удаления worktree он уже невозможен.
		res, herr := harvestInstanceDetailed(ctx, rawID, importSpec)
		if herr != nil {
			return ctx.Errorf("❌ harvest перед завершением: %v", herr)
		}
		harvestRes = res
		if _, err := gitOutput(root, "rev-parse", "--verify", "--quiet", "refs/heads/inst/"+id); err == nil {
			if _, err := gitOutput(root, "rev-parse", "--verify", "--quiet", "refs/tags/archive/inst/"+id); err != nil {
				if _, err := gitOutput(root, "tag", "archive/inst/"+id, "inst/"+id); err != nil {
					return ctx.Errorf("❌ archive tag: %v", err)
				}
			}
		}
	}

	//: закрытие окна автостарта ДО гашения. Прежний
	// порядок (stop → worktree → config-delete последним) оставлял окно,
	// в котором deliver-автостарт listener'а (inbox/automation) пересоздавал
	// контейнер через EnsureRunning → docker run. Теперь: маркер
	// «удаляется» → config-delete → tombstone в registry → гашение.
	if err := markSessionDeleting(instance); err != nil {
		logDebug("instance finish: deleting marker %s: %v", instance, err)
	}
	if err := withConfigUpdate(func(c *Config) error {
		delete(c.Sessions, instance)
		return nil
	}); err != nil {
		clearSessionDeleting(instance)
		return ctx.Errorf("❌ config: %v", err)
	}
	// Tombstone ДО stop: containerStartGuard отказывает по registry
	// deleted/merged даже при stale-конфиге listener'а.
	if hasClaim {
		_ = claimStore.SetStatus(instance, finalStatus)
	}
	if found {
		if finalStatus == instances.ClaimMerged {
			mc, _ := gitOutput(root, "rev-parse", "--short", "HEAD")
			_ = svc.RecordMerged(base, id, mc)
			emitInstanceEvent(base, id, "merged", "")
		} else {
			_ = svc.RecordDeleted(base, id)
			emitInstanceEvent(base, id, "finished", "")
		}
	}

	tm := sessionName(instance)
	if tmuxSessionExists(tm) {
		if err := killTmuxSessionAndWait(tm, 30*time.Second); err != nil {
			logDebug("instance finish: kill %s: %v", tm, err)
		}
	}
	//: контейнер гасим БЕЗУСЛОВНО, а не только когда tmux жив:
	// «tmux мёртв, контейнер жив» — второй вектор orphan из.
	if childContainer {
		if err := containerStopFn(container.SafeName(instance)); err != nil {
			log.Printf("[godpack] ERROR: instance finish: container stop %s: %v", instance, err)
		}
	}

	if destErr == nil {
		args := []string{"worktree", "remove"}
		if force {
			args = append(args, "--force")
		}
		args = append(args, dest)
		if _, err := gitOutput(root, args...); err != nil {
			return ctx.Errorf("❌ worktree remove: %v", err)
		}
	}

	return sendFinalDeletionConfirmation(ctx, base, id, instance, dest, root, finalStatus, childTopic,
		knowledgeReceiptLine(harvestRes))
}

// knowledgeReceiptLine — строка о knowledge в финальной квитанции:
// импортировано / не импортировано (осталось только в архиве).
func knowledgeReceiptLine(res harvestResult) string {
	switch {
	case res.Imported > 0:
		return fmt.Sprintf("\n- knowledge: импортировано %d файл(ов), inherited %d не импортируется",
			res.Imported, res.Stats.Inherited)
	case !res.Baseline && res.Stats.Inherited > 0:
		return "\n- knowledge: baseline недоступен — импорт пропущен, файлы только в архиве"
	case res.Stats.importable() > 0:
		return fmt.Sprintf("\n- knowledge: %d new / %d modified НЕ импортированы — только архив harvest/",
			res.Stats.New, res.Stats.Modified)
	default:
		return ""
	}
}

// sendFinalDeletionConfirmation — последнее сообщение после finish/delete:
// проверяет, что worktree/tmux/session действительно исчезли, и показывает
// registry/archive. Полная квитанция уходит в topic ребёнка (сохранённый до
// удаления session-конфига) и в текущий topic; parent topic при CLI-finish
// получает полную квитанцию, в остальных случаях — краткое уведомление.
func sendFinalDeletionConfirmation(ctx *ActionContext, base, id, instance, dest, root, finalStatus string, childTopic int64, knowledgeLine string) error {
	worktree := "removed"
	if _, err := os.Stat(dest); err == nil {
		worktree = "STILL EXISTS: " + dest
	}
	tmux := "stopped"
	if tmuxSessionExists(sessionName(instance)) {
		tmux = "STILL ALIVE"
	}
	session := "removed"
	if cfg, err := loadConfig(); err == nil && cfg.Sessions[instance] != nil {
		session = "STILL IN CONFIG"
	}
	regStatus, mergeCommit := finalStatus, ""
	if reg, found, _ := instances.NewService(paths.Home()).Get(base, id); found {
		if reg.Status != "" {
			regStatus = reg.Status
		}
		mergeCommit = reg.MergeCommit
	}
	archive := filepath.Join(root, "harvest", instance)
	archiveState := "empty"
	if entries, err := os.ReadDir(archive); err == nil && len(entries) > 0 {
		archiveState = archive
	}
	mergeLine := ""
	if mergeCommit != "" {
		mergeLine = "\n- merge commit: " + mergeCommit
	}
	msg := fmt.Sprintf("✅ FINAL: %s — процесс и worktree удалены\n- worktree: %s\n- tmux: %s\n- session config: %s\n- registry: %s%s\n- archive tag: archive/inst/%s\n- local-state: %s (архив, не потерян)%s",
		instance, worktree, tmux, session, regStatus, mergeLine, id, archiveState, knowledgeLine)

	if ctx.Config != nil {
		parent := ctx.Config.Sessions[base]
		// Topic ребёнка получает полную квитанцию, даже если finish вызван
		// из CLI (parent-agent) и child-сессия уже удалена из config.
		if childTopic != 0 && childTopic != ctx.ThreadID &&
			(parent == nil || childTopic != parent.TopicID) {
			ctx.InfoToTopicf(childTopic, "%s", msg)
		}
		if parent != nil && parent.TopicID != 0 && ctx.ThreadID != parent.TopicID {
			if ctx.ThreadID == 0 {
				// CLI (parent-agent finish): полная квитанция также в
				// parent topic, а не только в stderr.
				ctx.InfoToTopicf(parent.TopicID, "%s", msg)
			} else {
				ctx.InfoToTopicf(parent.TopicID, "%s",
					fmt.Sprintf("✅ %s удалён: worktree/tmux/session removed, registry %s", instance, regStatus))
			}
		}
	}
	ctx.Infof("%s", msg)
	return nil
}

func wholeBranchMergeLines(root string) []string {
	out, err := gitOutput(root, "log", "--merges", "--format=%H %P", "HEAD")
	if err != nil || strings.TrimSpace(out) == "" {
		return nil
	}
	var lines []string
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		f := strings.Fields(line)
		if len(f) < 3 {
			continue
		}
		commit := f[0]
		for _, parent := range f[2:] { // first parent = mother, остальные — влитые
			br, err := gitOutput(root, "branch", "--contains", parent, "--list", "inst/*", "--format=%(refname:short)")
			if err == nil && strings.TrimSpace(br) != "" {
				short := commit
				if len(short) > 7 {
					short = short[:7]
				}
				lines = append(lines, fmt.Sprintf("whole-branch merge %s from %s (нужен change-unit promote)", short, strings.TrimSpace(br)))
				break
			}
		}
	}
	return lines
}

func reconcileInstances(ctx *ActionContext, apply bool) ([]string, error) {
	base, root, err := instanceProjectBase(ctx)
	if err != nil {
		return nil, err
	}
	svc := instances.NewService(paths.Home())
	st, err := svc.List(base)
	if err != nil {
		return nil, err
	}
	store := instances.NewClaimStore(root)
	var lines []string
	for id, in := range st.Instances {
		if in == nil || (in.Status != instances.StatusActive && in.Status != instances.StatusCreating) {
			continue
		}
		instance := base + "--" + id
		claim, hasClaim, _ := store.Get(instance)
		dest := in.Path
		if hasClaim && claim.Worktree != "" {
			dest = claim.Worktree
		}
		_, statErr := os.Stat(dest)
		_, hasSession := ctx.Config.Sessions[instance]
		tmAlive := false
		if hasSession {
			tmAlive = tmuxSessionExists(sessionName(instance))
		}
		var probs []string
		if !hasClaim {
			probs = append(probs, "claim missing")
		} else if claim.Status != instances.ClaimActive && claim.Status != instances.ClaimFinishing {
			probs = append(probs, "claim "+claim.Status)
		}
		if statErr != nil {
			probs = append(probs, "worktree missing")
		}
		if !hasSession {
			probs = append(probs, "session missing")
		} else if !tmAlive {
			probs = append(probs, "tmux not alive")
		}
		if len(probs) == 0 {
			continue
		}
		lines = append(lines, fmt.Sprintf("%s: %s", instance, strings.Join(probs, "; ")))
		if apply {
			if (!hasClaim || claim.Status == instances.ClaimDeleted) && statErr != nil {
				_ = svc.RecordDeleted(base, id)
			} else {
				_ = svc.RecordLeaked(base, id, strings.Join(probs, "; "))
			}
		}
	}
	if ctx.Config.InstanceMode() != "open" {
		lines = append(lines, wholeBranchMergeLines(root)...)
	}
	return lines, nil
}
